package main

// A small MQTT 3.1.1 client, enough for a home broker: it subscribes (QoS 0) to the topics
// the modules map to series, and publishes for actions of type "mqtt". Topics are only what
// the config declares; the browser never sends one.

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math/rand/v2"
	"net"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	mqttAlive  = 30 * time.Second
	mqttPacket = 256 << 10 // a larger message is skipped
)

type broker struct {
	URL          string `json:"url"` // mqtt://127.0.0.1:1883
	User         string `json:"user,omitempty"`
	PasswordFile string `json:"passwordFile,omitempty"` // a file with only the password
}

func (b *broker) address() (string, error) {
	u, err := url.Parse(expandEnv(b.URL))
	if err != nil || u.Scheme != "mqtt" || u.Hostname() == "" || u.User != nil || strings.Trim(u.Path, "/") != "" {
		return "", errors.New("url: mqtt://host:port (user and passwordFile go in their own keys)")
	}
	return net.JoinHostPort(u.Hostname(), cmpOr(u.Port(), "1883")), nil
}

// ---------------------------------------------------------------- packets

func mqttString(b []byte, s string) []byte {
	return append(binary.BigEndian.AppendUint16(b, uint16(len(s))), s...)
}

func mqttFrame(head byte, body []byte) []byte {
	out := []byte{head}
	n := len(body)
	for {
		c := byte(n & 127)
		if n >>= 7; n > 0 {
			c |= 128
		}
		out = append(out, c)
		if n == 0 {
			return append(out, body...)
		}
	}
}

// readFrame returns a nil body for a packet that is too large, after skipping it.
func readFrame(r *bufio.Reader) (head byte, body []byte, err error) {
	if head, err = r.ReadByte(); err != nil {
		return
	}
	n := 0
	for shift := 0; ; shift += 7 {
		c, err := r.ReadByte()
		if err != nil {
			return 0, nil, err
		}
		n |= int(c&127) << shift
		if c&128 == 0 {
			break
		}
		if shift == 21 {
			return 0, nil, errors.New("malformed packet")
		}
	}
	if n > mqttPacket {
		_, err = io.CopyN(io.Discard, r, int64(n))
		return head, nil, err
	}
	body = make([]byte, n)
	_, err = io.ReadFull(r, body)
	return head, body, err
}

func (b *broker) connectPacket(id string) ([]byte, error) {
	flags, tail := byte(2), []byte{} // clean session
	if b.User != "" {
		flags |= 0x80
		tail = mqttString(tail, expandEnv(b.User))
		if b.PasswordFile != "" {
			pw, err := readLimited(b.PasswordFile, 4<<10)
			if err != nil {
				return nil, fmt.Errorf("passwordFile: %w", err)
			}
			flags |= 0x40
			tail = mqttString(tail, strings.TrimRight(string(pw), "\r\n"))
		}
	}
	body := mqttString(nil, "MQTT")
	body = append(body, 4, flags)
	body = binary.BigEndian.AppendUint16(body, uint16(mqttAlive/time.Second))
	return mqttFrame(0x10, append(mqttString(body, id), tail...)), nil
}

// ---------------------------------------------------------------- one connection

type mqttMessage struct {
	topic    string
	payload  []byte
	retained bool
}

type mqttClient struct {
	name   string
	b      *broker
	topics []string
	on     func(mqttMessage)

	mu    sync.Mutex
	conn  net.Conn
	state string // "" = connected, else why not
}

var mqttRefusals = map[byte]string{1: "protocol version", 2: "client id", 3: "broker unavailable", 4: "wrong user or password", 5: "not authorized"}

func (c *mqttClient) status(s string) {
	c.mu.Lock()
	changed := c.state != s
	c.state = s
	c.mu.Unlock()
	if changed {
		log.Printf("mqtt %s: %s", c.name, cmpOr(s, "connected"))
	}
}

// run keeps the connection open until ctx ends, waiting longer after each failure.
func (c *mqttClient) run(ctx context.Context) {
	wait := time.Second
	for ctx.Err() == nil {
		start := time.Now()
		err := c.session(ctx)
		if ctx.Err() != nil {
			return
		}
		c.status(err.Error())
		if time.Since(start) > time.Minute {
			wait = time.Second
		}
		select {
		case <-ctx.Done():
		case <-time.After(wait):
		}
		wait = min(2*wait, time.Minute)
	}
}

func (c *mqttClient) session(ctx context.Context) error {
	addr, err := c.b.address()
	if err != nil {
		return err
	}
	hello, err := c.b.connectPacket(fmt.Sprintf("control-pane-%08x", rand.Uint32()))
	if err != nil {
		return err
	}
	conn, err := (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, "tcp", addr)
	if err != nil {
		return errors.New("the broker is not answering")
	}
	defer conn.Close()
	defer context.AfterFunc(ctx, func() { conn.Close() })()
	r := bufio.NewReader(conn)
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	if _, err := conn.Write(hello); err != nil {
		return err
	}
	head, body, err := readFrame(r)
	if err != nil || head != 0x20 || len(body) != 2 {
		return errors.New("not an MQTT 3.1.1 broker, or it closed the connection")
	}
	if body[1] != 0 {
		return errors.New("refused: " + cmpOr(mqttRefusals[body[1]], "unknown reason"))
	}
	if len(c.topics) > 0 {
		sub := []byte{0, 1}
		for _, t := range c.topics {
			sub = append(mqttString(sub, t), 0)
		}
		if _, err := conn.Write(mqttFrame(0x82, sub)); err != nil {
			return err
		}
	}
	_ = conn.SetDeadline(time.Time{})
	c.mu.Lock()
	c.conn = conn
	c.mu.Unlock()
	defer func() { c.mu.Lock(); c.conn = nil; c.mu.Unlock() }()
	c.status("")

	stop := make(chan struct{})
	defer close(stop)
	go func() {
		t := time.NewTicker(mqttAlive / 2)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				_ = c.write([]byte{0xC0, 0})
			}
		}
	}()
	for {
		_ = conn.SetReadDeadline(time.Now().Add(mqttAlive + mqttAlive/2)) // our pings are answered
		head, body, err := readFrame(r)
		if err != nil {
			return errors.New("connection lost")
		}
		switch {
		case body == nil:
		case head>>4 == 9:
			for i, code := range body[min(2, len(body)):] {
				if code == 0x80 && i < len(c.topics) {
					log.Printf("mqtt %s: the broker refused the topic %s", c.name, c.topics[i])
				}
			}
		case head>>4 == 3:
			if m, ok := parsePublish(head, body); ok {
				c.on(m)
			}
		}
	}
}

func parsePublish(head byte, body []byte) (mqttMessage, bool) {
	if len(body) < 2 {
		return mqttMessage{}, false
	}
	n := int(binary.BigEndian.Uint16(body))
	at := 2 + n
	if head&6 != 0 { // a packet id comes with QoS 1 and 2, which we never ask for
		at += 2
	}
	if len(body) < at {
		return mqttMessage{}, false
	}
	return mqttMessage{string(body[2 : 2+n]), body[at:], head&1 != 0}, true
}

func (c *mqttClient) write(b []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.conn == nil {
		return errors.New("the MQTT broker " + c.name + " is not connected")
	}
	_ = c.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_, err := c.conn.Write(b)
	if err != nil {
		c.conn.Close()
	}
	return err
}

func (c *mqttClient) publish(topic string, payload []byte, retain bool) error {
	if len(payload) > 64<<10 {
		return errors.New("the message is too long")
	}
	head := byte(0x30)
	if retain {
		head |= 1
	}
	return c.write(mqttFrame(head, append(mqttString(nil, topic), payload...)))
}

// ---------------------------------------------------------------- topics

// topicPattern is "home/{room}/temp": {x} matches one level and names it, + matches one
// level, # (last) the rest.
type topicPattern struct {
	filter string // as the broker takes it
	re     *regexp.Regexp
	names  []string
}

func parseTopic(t string) (*topicPattern, error) {
	if t == "" || len(t) > 200 || strings.ContainsAny(t, "\x00\r\n") {
		return nil, errors.New("topic: 1 to 200 characters")
	}
	p := &topicPattern{}
	levels := strings.Split(t, "/")
	re := make([]string, len(levels))
	for i, l := range levels {
		switch {
		case l == "#" && i == len(levels)-1:
			re[i] = ".*"
		case l == "+":
			re[i] = "[^/]*"
		case len(l) > 2 && paramRef.FindString(l) == l:
			p.names = append(p.names, l[1:len(l)-1])
			levels[i], re[i] = "+", "([^/]+)"
		case strings.ContainsAny(l, "+#{}"):
			return nil, fmt.Errorf("topic level %q: a name, +, {name}, or # at the end", l)
		default:
			re[i] = regexp.QuoteMeta(l)
		}
	}
	p.filter = strings.Join(levels, "/")
	p.re = regexp.MustCompile("^" + strings.Join(re, "/") + "$")
	return p, nil
}

func (p *topicPattern) match(topic string) (map[string]any, bool) {
	m := p.re.FindStringSubmatch(topic)
	if m == nil {
		return nil, false
	}
	out := map[string]any{}
	for i, n := range p.names {
		out[n] = strings.ToLower(m[i+1]) // series names are lower case
	}
	return out, true
}

// ---------------------------------------------------------------- the engine's side

type mqttHub struct {
	mu      sync.Mutex
	clients map[string]*mqttClient
	stop    context.CancelFunc
	sig     string
}

// keepMQTT connects to the brokers in use, again whenever what the config says of them changes.
func (e *engine) keepMQTT(ctx context.Context) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		e.syncMQTT(ctx)
		e.retryHeld()
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (e *engine) syncMQTT(ctx context.Context) {
	p, h := e.config(), &e.mqtt
	b, _ := json.Marshal([]any{p.MQTT, p.topics()})
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.sig == string(b) {
		return
	}
	h.sig = string(b)
	if h.stop != nil {
		h.stop()
	}
	ctx, h.stop = context.WithCancel(ctx)
	h.clients = map[string]*mqttClient{}
	topics := p.topics()
	for name, b := range p.MQTT {
		if ts, used := topics[name]; used {
			c := &mqttClient{name: name, b: b, topics: ts, state: "connecting", on: func(m mqttMessage) { e.onMessage(name, m) }}
			h.clients[name] = c
			go c.run(ctx)
		}
	}
}

// topics lists the subscriptions of each broker that a module or an action uses.
func (p *panelConfig) topics() map[string][]string {
	out := map[string][]string{}
	for _, r := range p.Receive {
		seen := false
		for _, t := range out[r.Broker] {
			seen = seen || t == r.pattern.filter
		}
		if !seen {
			out[r.Broker] = append(out[r.Broker], r.pattern.filter)
		}
	}
	use := func(m map[string]*source) {
		for _, n := range sortedKeys(m) {
			if m[n].Type == "mqtt" && out[m[n].Broker] == nil {
				out[m[n].Broker] = []string{}
			}
		}
	}
	use(p.Actions)
	for _, t := range p.Tabs {
		use(t.Actions)
	}
	return out
}

func (e *engine) onMessage(broker string, m mqttMessage) {
	if len(m.payload) == 0 {
		return
	}
	var v any
	if json.Unmarshal(m.payload, &v) != nil {
		v = strings.TrimSpace(string(m.payload))
	}
	for _, r := range e.config().Receive {
		if r.Broker != broker {
			continue
		}
		caught, ok := r.pattern.match(m.topic)
		if !ok {
			continue
		}
		for _, pm := range r.Series {
			if s, ok := pm.sample(v, caught); ok {
				s.Retained = m.retained
				e.takeMQTT("mqtt:"+broker, s)
			}
		}
	}
}

type heldSample struct {
	source string
	sample
}

// takeMQTT stores a sample. Two messages in the same second are common (a blind that stops,
// a switch pressed twice) and the last one is what is true now: one that comes too soon waits
// for retryHeld, unless a newer one takes its place.
func (e *engine) takeMQTT(source string, s sample) {
	err := e.series.add(source, s)
	key := fmt.Sprint(s.Name, s.Labels)
	e.mu.Lock()
	if errors.Is(err, errTooSoon) && !s.Retained {
		e.held[key] = heldSample{source, s}
	} else {
		delete(e.held, key)
	}
	e.mu.Unlock()
	e.complain(source+" "+s.Name, err)
}

func (e *engine) retryHeld() {
	e.mu.Lock()
	list := make([]heldSample, 0, len(e.held))
	for _, h := range e.held {
		list = append(list, h)
	}
	e.mu.Unlock()
	for _, h := range list {
		e.takeMQTT(h.source, h.sample)
	}
}

// complain logs a problem once, until it changes. Points that come too fast are normal.
func (e *engine) complain(what string, err error) {
	msg := ""
	if err != nil && !errors.Is(err, errTooSoon) {
		msg = err.Error()
	}
	e.mu.Lock()
	changed := e.told[what] != msg
	if changed {
		if len(e.told) > 1000 {
			clear(e.told)
		}
		e.told[what] = msg
	}
	e.mu.Unlock()
	if changed && msg != "" {
		log.Printf("%s: %s", what, msg)
	}
}

func (e *engine) publish(src *source, vals map[string]any) error {
	topic := fill(src.Topic, vals, same)
	if topic == "" || len(topic) > 200 || strings.ContainsAny(topic, "+#\x00\r\n") || strings.Count(topic, "/") != strings.Count(src.Topic, "/") {
		return badRequest{errors.New("a parameter does not fit in the topic")}
	}
	var payload []byte
	if s, ok := src.Payload.(string); ok {
		payload = []byte(fill(s, vals, same))
	} else {
		payload, _ = json.Marshal(fillBody(src.Payload, vals))
	}
	e.mqtt.mu.Lock()
	c := e.mqtt.clients[src.Broker]
	e.mqtt.mu.Unlock()
	if c == nil {
		return errors.New("the MQTT broker " + src.Broker + " is not connected")
	}
	return c.publish(topic, payload, src.Retain)
}

// brokers is what the page shows of the connections; never the address or the user.
func (e *engine) brokers() []map[string]any {
	e.mqtt.mu.Lock()
	defer e.mqtt.mu.Unlock()
	out := []map[string]any{}
	for _, n := range sortedKeys(e.mqtt.clients) {
		c := e.mqtt.clients[n]
		c.mu.Lock()
		out = append(out, map[string]any{"name": n, "ok": c.state == "", "state": c.state})
		c.mu.Unlock()
	}
	return out
}

func expandEnv(s string) string {
	return envRef.ReplaceAllStringFunc(s, func(m string) string { return os.Getenv(m[2 : len(m)-1]) })
}
