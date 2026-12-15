package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"
)

// hostCommand runs one of the host's own programs. Inside a container it changes root to
// the mounted host filesystem, so systemctl and journalctl always match the host's systemd.
func (c config) hostCommand(ctx context.Context, timeout time.Duration, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if !strings.HasPrefix(name, "/") {
		name = "/usr/bin/" + name
	}
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LC_ALL=C.UTF-8", "SYSTEMD_COLORS=0", "SYSTEMD_PAGER="}
	cmd.Dir = "/"
	if c.hostRoot != "" {
		cmd.SysProcAttr = &syscall.SysProcAttr{Chroot: c.hostRoot}
		// systemctl refuses to act in a chroot unless told that this one is the real host
		cmd.Env = append(cmd.Env, "SYSTEMD_IGNORE_CHROOT=1")
	}
	var out, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &stderr
	if err := cmd.Run(); err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return out.String(), errors.New(msg)
		}
		return out.String(), fmt.Errorf("%s: %w", name, err)
	}
	return out.String(), nil
}

type unit struct {
	Name        string `json:"name"`
	Load        string `json:"load"`
	Active      string `json:"active"`
	Sub         string `json:"sub"`
	Description string `json:"description"`
	Enabled     string `json:"enabled"`
	Mem         uint64 `json:"mem"`
}

var unitName = regexp.MustCompile(`^[A-Za-z0-9@_.:\\][A-Za-z0-9@_.:\\-]{0,250}\.(service|timer)$`)

func (c config) units(ctx context.Context) ([]unit, error) {
	out, err := c.hostCommand(ctx, 10*time.Second, "systemctl", "list-units", "--all", "--type=service,timer", "--output=json")
	if err != nil {
		return nil, err
	}
	var rows []struct{ Unit, Load, Active, Sub, Description string }
	if err := json.Unmarshal([]byte(out), &rows); err != nil {
		return nil, err
	}
	enabled := map[string]string{}
	if out, err := c.hostCommand(ctx, 10*time.Second, "systemctl", "list-unit-files", "--type=service,timer", "--output=json"); err == nil {
		var files []struct {
			UnitFile string `json:"unit_file"`
			State    string
		}
		_ = json.Unmarshal([]byte(out), &files)
		for _, f := range files {
			enabled[f.UnitFile] = f.State
		}
	}
	units := make([]unit, 0, len(rows))
	for _, r := range rows {
		if r.Load == "not-found" {
			continue // only mentioned by other units
		}
		u := unit{Name: r.Unit, Load: r.Load, Active: r.Active, Sub: r.Sub, Description: r.Description, Enabled: enabled[r.Unit]}
		dir := c.hostRoot + "/sys/fs/cgroup/system.slice/" + r.Unit
		if _, err := os.Stat(dir); err == nil {
			_, u.Mem = cgroupUsage(dir)
		}
		units = append(units, u)
	}
	rank := func(active string) int { // trouble first
		switch active {
		case "failed":
			return 0
		case "active":
			return 2
		case "inactive":
			return 3
		}
		return 1 // starting, stopping
	}
	sort.SliceStable(units, func(i, j int) bool { return rank(units[i].Active) < rank(units[j].Active) })
	return units, nil
}

func (c config) unitAction(ctx context.Context, name, action string) error {
	switch action {
	case "start", "stop", "restart":
	default:
		return errors.New("unknown action")
	}
	if !unitName.MatchString(name) {
		return errors.New("bad unit name")
	}
	_, err := c.hostCommand(ctx, time.Minute, "systemctl", "--no-ask-password", action, "--", name)
	return err
}

// journal returns recent log lines of one unit, or of the whole box.
func (c config) journal(ctx context.Context, name string) (string, error) {
	args := []string{"--no-pager", "--quiet", "--lines=400", "--output=short-iso"}
	if name != "" {
		if !unitName.MatchString(name) {
			return "", errors.New("bad unit name")
		}
		args = append(args, "--unit="+name)
	}
	return c.hostCommand(ctx, 15*time.Second, "journalctl", args...)
}

func (c config) power(ctx context.Context, action string) error {
	if action != "reboot" && action != "poweroff" {
		return errors.New("unknown action")
	}
	_, err := c.hostCommand(ctx, 20*time.Second, "systemctl", "--no-ask-password", action)
	return err
}
