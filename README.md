# control-pane

A small local Grafana for one Linux box: a btop-style dashboard and control panel where
**everything is data**. Tabs, widgets, where their data comes from, what buttons do, the
theme, the metrics kept as history and the other services the box serves are all JSON files.
Adding a tab means dropping one JSON file in a folder. The page picks it up within two seconds,
with no build and no restart.

It is one Go binary (standard library only) with a page that has no build step. It samples
`/proc`, `/sys` and cgroups every 2 s, streams them over SSE, keeps a week of history in one
small file, talks to Docker through its socket and to systemd through the host's own
`systemctl`/`journalctl`.

Built-in tabs: **live** (CPU, memory, disks, network, processes with signals and renice),
**containers**, **services** (systemd), **history**. Other layers add their own, like the home
lab's [labctl](https://github.com/githiago-f/labctl) (devices, tasks, settings) and a DNS tab
fed by AdGuard's API.

## Config layers

The config is read from layers: the defaults built into the binary ([config/](config/)), then
each directory of `CONFIG_DIRS` (`:`-separated) in order. A later layer's file replaces the
earlier one with the same path. `panel.json`, `theme.json` and `routes.json` are merged key by
key instead, so a layer can add one source without repeating the rest.

```
panel.json       title, header links and buttons, sources, actions, history series
theme.json       CSS variables, gradients, chart palette
routes.json      other services Caddy serves
tabs/<id>.json   one tab each: layout, widgets, and its own sources and actions
modules/<id>.json  one device each: what it measures, what it can do, its cards (merged key by key)
widgets/*.js     extra widget types (listed in panel.json "scripts")
assets/*         extra CSS (panel.json "styles"), images
```

A tab file of `{"enabled": false}` hides a tab from an earlier layer. Mistakes (an unknown key,
a widget naming a source that does not exist, an unset `${VAR}`) are shown at the top of the
page and the rest keeps working. `control-pane check` validates the files and exits.

## Sources and actions

A **source** is where data comes from. An **action** is the same thing with side effects (POST
by default). Both are declared in `panel.json` or in a tab file, and the page calls them by
name only. The browser never sends a URL or a command, only parameter values, and each value
must match its declared `pattern` or `enum`.

```jsonc
"sources": {
  "adguard-stats": {"type": "http", "url": "${ADGUARD_URL}/control/stats", "every": "30s", "cache": "10s"},
  "tasks":         {"type": "http", "url": "${LABCTL_URL}/api/tasks", "session": true},
  "uptime":        {"type": "exec", "command": ["uptime", "-p"], "parse": "text"},
  "release":       {"type": "file", "path": "/etc/os-release", "parse": "lines"},
  "units":         {"type": "builtin", "builtin": "units", "every": "5s"}
},
"actions": {
  "wireguard-remove": {"type": "http", "url": "${LABCTL_URL}/api/wireguard/remove", "session": true,
    "body": {"name": "{name}"}, "params": {"name": {"pattern": "^[A-Za-z0-9_-]{1,32}$"}},
    "label": "remove {name}", "confirm": "{name} can no longer connect.", "danger": true,
    "done": "{name} removed", "refresh": ["wireguard"]}
}
```

| key | meaning |
|---|---|
| `type` | `http`, `exec` (the host's program, run in `/host`), `file` (on the host), `builtin`; actions also `mqtt` (`broker`, `topic`, `payload`, `retain`) |
| `login` | http, for a service with a password of its own: `{"url", "body": {"password": "{password}"}, "passwordFile"}`. The panel logs in on a 401 and keeps the cookie in memory |
| `url`, `method`, `query`, `headers`, `body` | `{param}` is replaced by a parameter (escaped for a URL path), `${VAR}` by the environment. A body string that is exactly `"{param}"` becomes the value itself (map, list) |
| `session` | pass the visitor's session cookie and Origin on, so the service applies its own login and CSRF checks |
| `parse` | `json` (http default), `text`, `lines`, `jsonl` |
| `select` | a dotted path into the result: `data.items.0` |
| `every` | how often the page refreshes it; `cache` keeps a result on the server |
| `params` | `{"name": {"pattern": "^…$"}}`, `{"enum": [...]}`, `default`, `optional`, `label`, `secret`; `"type": "map"` (with `keyPattern`) or `"list"` for form data, `"number"` with `min` and `max` |
| actions only | `label`, `confirm`, `typed` (text to type, e.g. `"{$info.hostname}"`), `danger`, `done`, `refresh` (sources to reload), `show` (widgets showing the result) |

Builtins: sources `system`, `procs`, `docker` (streamed every tick), `info`, `units`,
`process` (pid, start), `history` (range, series), `journal` (unit), `container-logs` (id).
Actions `signal` (pid, start, signal), `renice`, `container` (id, action), `unit` (unit,
action), `power` (action, confirm). A process is named by pid and start time, so a reused
pid is never hit.

Every action is written to the log with who did it, without secrets. Values inside maps and
lists are left out.

## History

```jsonc
"history": {"series": [
  {"name": "cpu", "source": "system", "path": "cpu"},
  {"name": "dns_ms", "source": "adguard-stats", "path": "avg_processing_time", "scale": 1000, "every": "1m"},
  {"name": "rx_total", "source": "system", "path": "ifaces.0.totalIn", "rate": true}
]}
```

Streamed sources are sampled every tick, others every `every` (default 1 min). `rate` stores
a counter's change per second. Every sample of the last hour is kept, then one-minute averages
for 7 days (`DATA_DIR/history.jsonl`, about 2 MB). The `history` widget and the `history`
source read them.

## Tabs and widgets

```jsonc
{
  "title": "dns", "order": 70,
  "layout": {"columns": "1fr 1fr", "areas": ["a b", "c c"], "fill": true},
  "widgets": [
    {"type": "box", "title": "adguard", "color": "green", "source": "adguard-status", "area": "a",
     "note": "{version}", "children": [
       {"type": "lines", "items": [{"label": "blocking", "value": "{protection_enabled|yesno:on/off}"}]},
       {"type": "buttons", "items": [{"label": "turn blocking on", "action": "adguard-protection-on", "when": "!protection_enabled"}]}]}
  ]
}
```

`layout` is CSS grid (`columns`, `rows`, `areas`; a widget takes its `area`). With no layout,
widgets flow in columns of at least 460 px. `fill` makes the tab take the window on a desktop,
like btop, where only lists scroll. On a phone every tab is one column.

Every widget accepts `source` (+ `params`, `every`, `select`), `when` (shown only if the
expression is true), `area`, `span`, `height`, `fill`, `class`. Children of `box`/`group`
inherit the source.

| type | what it shows | main keys |
|---|---|---|
| `box` | btop frame, title in the border | `title`, `color`, `note`, `layout` (`column`, `row`, grid), `children` |
| `group` | children without a frame | `layout`, `children` |
| `repeat` | the children once per row | `rows`, `key`, `children` |
| `braille` | btop's dot graph of a live value | `value`, `max` (number, path or `auto`), `min`, `gradient`, `label`, `seed` (`{"source": "history", "series": "cpu"}`) |
| `meters` | ■■■□□ bars | `items` [`label`, `value`, `max`, `text`, `gradient`, `warn`], or `rows` + the same keys |
| `lines` | label … value lines | `items` or `rows`, `label`, `value`, `class`, `title` |
| `stat` | one big number | `label`, `value`, `sub` |
| `bars` | top-N horizontal bars | `rows`, `label`, `value`, `text`, `color`, `limit` |
| `table` | sortable rows | `rows`, `key`, `columns` [`label`, `value`, `sort`, `asc`, `align`, `grow`, `narrow`, `tree`, `class`, `help`], `sort`, `desc`, `filter`, `tree` {`id`, `parent`}, `toggles` [`label`, `hide`], `buttons` (per row), `selected` (for the selected row, with `key`), `open` (Enter / double click), `keys`, `count`, `empty`. On a phone a column with `narrow: false` or `grow` is left out; `narrow: true` keeps it, wrapped |
| `history` | line charts of history series | `source`, `ranges`, `range`, `charts` [`title`, `format`, `max`, `min`, `binary`, `hideEmpty`, `series` [`name`, `label`, `color`]] |
| `log` | text that follows its end | `source`, `params`, `every` |
| `cards` | sticky notes | `rows`, `key`, `title`, `color` {`field`, `map`}, `meta`, `tags`, `body`, `sections`, `footer`, `right`, `filters` |
| `form` | fields saved by one action | `rows`, `fields` {`name`, `value`, `secret`, `set`, `readonly`}, `submit` {`action`, `values`, `clear`} |
| `fields` | a definition list | `items` [`label`, `value`] |
| `text`, `pre`, `image`, `download` | text, preformatted text, an SVG or data: image, a file made from a value | `text` / `value`, `filename` |
| `button`, `buttons` | run an action or open a dialog of widgets | `label`, `action`, `params`, `confirm`, `done`, `danger`, `primary`, `when`, `key`, `open` {`title`, `widgets`}, `close` (the dialog it is in, once the action worked) |

### Templates

Any text takes `{path|format|format:arg}`: `"{mem.used|bytes} of {mem.total|bytes}"`.
Paths are dotted (`load.0`) and can be shaped with pipes: `{ifaces|where:up|pluck:name|join: · }`,
`top_clients|pairs`. `$info.hostname` is the box. `{{` is a literal brace.

- formats: `bytes` `rate` `pct` `pctof:path` `deg` `fixed:n` `round` `num` `div:n` `mul:n` `duration` `datetime` `date` `time` `ago` `clip:n` `upper` `lower` `join:sep` `len` `or:text` `or:@path` `map:a=x;b=y;*=z` `slice:a:b` `prefix:x` `suffix:x` `pad:n` `yesno:a/b` `nz` `json` `first`
- pipes: `pairs` `values` `keys` `len` `sum:path` `max:path` `first` `last` `reverse` `take:n` `where:expr` `sort:path:desc` `pluck:path` `count:path:value` `index`
- expressions (`when`, `class`, `hide`): `cpu >= 80`, `state == running && !self`, `a || b`, `name ~ docker`

### Your own widgets

```js
// widgets/uptime.js, listed in panel.json "scripts": ["uptime.js"]
panel.widget('uptime', (node, cfg, ctx) => {
  const b = ctx.el('b');
  node.append(b);
  return { update: data => ctx.setText(b, ctx.tpl(cfg.text || '{.}', data)) };
});
panel.format('shout', v => String(v).toUpperCase() + '!');
```

`ctx` has `el`, `setText`, `tpl`, `get`, `test`, `num`, `run(action, scope, opts)`,
`fetch(source, params)`, `subscribe`, `openWidgets`, `confirm`, `toast`, `gradient`, `color`,
`build` (child widgets) and `onDestroy`.

## Measurements from devices

Anything on the network can hand in measurements; they become **series**, kept whole for 2 h and as
averages of 1 min (48 h), 15 min (30 days) and 1 h (400 days) in `DATA_DIR/series`. A series
holds numbers or short texts (`"open"`), at most one point a second. Limits: 100 series, 40
per source (about 60 MB of memory with a full year of all of them).

**HTTP.** Create a token for the device (page: *data*; terminal: `control-pane token new
greenhouse`), then:

    curl -H 'Authorization: Bearer <TOKEN>' https://<panel>/api/ingest \
      -d '{"values": {"temp": 21.5, "door": "open"}}'

It is stored as `greenhouse.temp` and `greenhouse.door`: the token's name always comes first, so a
device cannot write another's series. Also accepted: `{"series": "temp", "value": 21.5, "unit":
"°C", "label": "greenhouse", "labels": {"shelf": "2"}, "time": 1767225600}`, a list of those, or
`{"points": [...]}` (500 points and 64 KB a request, 5 requests a second; points of a
series oldest first, up to 30 days old). Tokens are stored hashed, open nothing but this
route, and stop working the moment they are revoked.

**MQTT.** Name the broker in `panel.json`, and map topics in a module:

```jsonc
// panel.json
"mqtt": {"home": {"url": "mqtt://127.0.0.1:1883", "user": "panel", "passwordFile": "/config/local/mqtt.pass"}}
// modules/climate.json
{"title": "Climate", "enabled": true,
 "receive": [{"broker": "home", "topic": "home/{room}/climate", "series": [
   {"name": "climate.temp", "labels": {"room": "{room}"}, "path": "temperature", "unit": "°C", "label": "{room}"}]}]}
```

`{room}` matches one level of the topic and can be used in names and labels; `+` and `#` work too.
`path` is dotted (none: the message itself); `scale`, `offset` and `of` (divide by another
path) convert it. MQTT 3.1.1, QoS 0, without TLS.

## Modules

A module is one device in one file, off until a layer says `"enabled": true`. `vars` fill
`${NAME}` in it, so your own layer only needs `{"enabled": true, "vars": {"URL": "http://127.0.0.1:9000"}}`.

| key | |
|---|---|
| `title`, `text`, `enabled`, `vars` | |
| `series` | how the page calls them: `{"lamp.power": {"label", "unit", "names": {"0": "off"}}}` |
| `receive` | MQTT topics to series (above) |
| `poll` | a source read now and then: `[{"source": "lamp", "every": "30s", "series": [{"name": "lamp.power", "path": "w"}]}]` |
| `sources`, `actions` | as anywhere; names start with the module's id |
| `cards` | what it offers to boards: a chart, or `{"id", "title", "type": "widgets", "source", "w", "h", "widgets": [...]}` with any widgets |

A module with a mistake stays out and says why at the top of the page; the others go on.

## Boards

`{"type": "board", "board": "home", "lang": "en"}` in a tab is a page of cards built by clicking: pick
series, type (line, area, bars, number, gauge, timeline), period, aggregation, colours and
size; reorder, duplicate, remove, undo, export and import. `lang` is `en` or `pt`. It is saved in
`DATA_DIR/boards/<board>.json` (the previous version as `.bak`); until then it shows every
card of the modules that are on. Two controls show the state of a series and set it with an action:

```json
{"type": "switch", "label": "lamp", "series": "lamp.state", "action": "lamp-set", "param": "state", "values": ["off", "on"]}
{"type": "slider", "label": "blind", "series": "blind.pos", "action": "blind-set", "param": "pos", "min": 0, "max": 100, "unit": "%"}
```

## Theme

`theme.json` sets CSS variables (`vars`: colours, `--font`, `--radius`), `gradients` (stops
for meters and graphs, by name) and the chart `palette`. Extra CSS goes in `assets/` and
`panel.json` `"styles"`. Box colours name a variable: `"color": "mauve"` → `var(--mauve)`.

## Routes: serving other services

```json
{"domain": "${LAB_DOMAIN}", "caddy": {"service": "caddy"},
 "routes": [{"name": "adguard", "host": "adguard", "upstream": "127.0.0.1:3000", "login": true, "nav": true},
            {"name": "grafana", "path": "/grafana", "upstream": "127.0.0.1:3001", "login": true}]}
```

With `ROUTES_DIR` set, the routes become Caddyfile files (`sites.caddy`: `<host>.<domain>`
sites; `paths.caddy`: paths of the admin site) that the main Caddyfile imports. Caddy is then
reloaded through Docker. A reload Caddy refuses puts the previous files back. `login` puts the
route behind the same login, and `nav` adds a header link. Every value is checked against a
strict pattern, so nothing can be injected into the Caddyfile.

## Security

There is no login of its own. Every request but `POST /api/ingest` (write tokens, above), and every open stream every 20 s, is checked
against `AUTH_URL` with the session cookie, so logging out elsewhere applies here too. POSTs
need an `Origin` equal to the host (CSRF). Sources and actions are only what the config
declares, with checked parameters, and the page never learns their URLs or commands. pid 1,
kernel threads and control-pane itself cannot be signalled. Text from the box is always set as
text, never as HTML. The page's CSP allows only its own scripts.

The config is code: whoever can write a layer can run commands as the container. Keep the
directories owned by you and mounted read-only.

## Develop

    go test ./...
    AUTH_URL=off LISTEN=127.0.0.1:18091 go run .            # http://127.0.0.1:18091/ (AUTH_URL=off: loopback only)
    CONFIG_DIRS=./my-layer go run . check

Environment: `LISTEN` (127.0.0.1:8091), `BASE_PATH` (""), `AUTH_URL`, `CONFIG_DIRS`,
`ROUTES_DIR`, `HOST_ROOT` (empty = running on the host), `DATA_DIR`, `DOCKER_SOCK`,
`INTERVAL` (2s), plus any `${VAR}` the config uses.

## Deploy

It runs as a container with `pid: host`, `network_mode: host`, `/` mounted read-only at
`/host`, the Docker socket, and only the capabilities KILL, SYS_NICE, SYS_PTRACE, SYS_CHROOT
and DAC_READ_SEARCH (`FROM scratch`, read-only root). With the Docker socket it is as
powerful as root on the box, which is the point, so it listens on loopback only and the
reverse proxy lets only private networks in. The home lab's setup (`setup.sh --profile
server` in [dev-environment-setup](https://github.com/githiago-f/dev-environment-setup))
builds and wires it.

## License

Copyright (C) 2026 githiago-f

[GNU Affero General Public License v3.0](LICENSE) (AGPL-3.0-only). You may use, change and
share it, but any program that includes it, or a changed version of it, must be published
under the same license with its source code. That also applies when people only use it over
a network (a web service), not only when it is distributed.
