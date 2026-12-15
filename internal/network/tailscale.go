package network

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/jackgan90/Asterhand/internal/i18n"
)

type Status struct {
	Installed   bool              `json:"installed"`
	State       string            `json:"state"`
	Version     string            `json:"version,omitempty"`
	IPv4        string            `json:"ipv4,omitempty"`
	Endpoint    string            `json:"endpoint,omitempty"`
	Listen      string            `json:"listen,omitempty"`
	Detail      string            `json:"detail"`
	MessageKey  string            `json:"message_key,omitempty"`
	MessageArgs map[string]string `json:"message_args,omitempty"`
}

func (s Status) Localize(locale string) Status {
	s.MessageArgs = i18n.CloneArgs(s.MessageArgs)
	s.Detail = i18n.LocalizeMessage(locale, s.MessageKey, s.MessageArgs, s.Detail)
	return s
}

func statusWithKey(s Status, key string) Status {
	s.MessageKey = key
	s.Detail = i18n.T(i18n.Effective(), key)
	return s
}

func Executable() string {
	if runtime.GOOS == "windows" {
		p := filepath.Join(os.Getenv("ProgramFiles"), "Tailscale", "tailscale.exe")
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	p, _ := exec.LookPath("tailscale")
	return p
}
func Inspect(ctx context.Context, port string) Status {
	s := sharedStatus.read(ctx).status
	if s.MessageKey == "status.tailscale.connected" {
		s.Listen = net.JoinHostPort(s.IPv4, strings.TrimPrefix(port, ":"))
		s.Endpoint = "https://" + s.Listen
	}
	return s
}

type snapshot struct {
	status  Status
	devices []Device
	allowed map[string]bool
}

type statusCache struct {
	mu      sync.Mutex
	data    snapshot
	until   time.Time
	loading chan struct{}
	load    func() snapshot
}

var sharedStatus = statusCache{load: loadStatus}

func (c *statusCache) read(ctx context.Context) snapshot {
	c.mu.Lock()
	if time.Now().Before(c.until) {
		defer c.mu.Unlock()
		return c.data
	}
	done := c.loading
	if done == nil {
		done = make(chan struct{})
		c.loading = done
		// A browser refresh can be cancelled while another caller is waiting
		// on the same read. Only the command's own deadline ends the shared read.
		go func() {
			data := c.load()
			c.mu.Lock()
			defer c.mu.Unlock()
			c.data, c.until = data, time.Now().Add(2*time.Second)
			c.loading = nil
			close(done)
		}()
	}
	c.mu.Unlock()
	select {
	case <-ctx.Done():
		return snapshot{status: statusWithKey(Status{State: "error"}, "status.tailscale.service_unavailable")}
	case <-done:
		c.mu.Lock()
		defer c.mu.Unlock()
		return c.data
	}
}

const maxStatusBytes = 2 << 20

type statusOutput struct {
	buf       bytes.Buffer
	oversized bool
}

func (w *statusOutput) Write(p []byte) (int, error) {
	if len(p) > maxStatusBytes-w.buf.Len() {
		w.oversized = true
		return 0, io.ErrShortWrite
	}
	return w.buf.Write(p)
}

func loadStatus() snapshot {
	path := Executable()
	if path == "" {
		return snapshot{status: statusWithKey(Status{State: "not_installed"}, "status.tailscale.not_installed")}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "status", "--json")
	hideWindow(cmd)
	var output statusOutput
	cmd.Stdout = &output
	cmd.WaitDelay = time.Second
	err := cmd.Run()
	if output.oversized {
		return snapshot{status: statusWithKey(Status{Installed: true, State: "error"}, "status.tailscale.output_oversized")}
	}
	var raw tailStatus
	if json.Unmarshal(output.buf.Bytes(), &raw) != nil {
		return snapshot{status: statusWithKey(Status{Installed: true, State: "error"}, "status.tailscale.service_unavailable")}
	}
	s := Status{Installed: true, Version: raw.Version, State: raw.BackendState}
	ips := raw.TailscaleIPs
	if raw.Self != nil {
		ips = append(ips, raw.Self.TailscaleIPs...)
	}
	for _, value := range ips {
		ip, parseErr := netip.ParseAddr(value)
		if parseErr == nil && tailnet.Contains(ip) {
			s.IPv4 = ip.String()
			break
		}
	}
	if err != nil || raw.BackendState != "Running" {
		return snapshot{status: statusWithKey(s, "status.tailscale.login_required")}
	}
	if s.IPv4 == "" {
		return snapshot{status: statusWithKey(s, "status.tailscale.no_address")}
	}
	devices := raw.devices()
	allowed := make(map[string]bool, len(devices))
	for _, device := range devices {
		allowed[device.Endpoint] = true
	}
	return snapshot{status: statusWithKey(s, "status.tailscale.connected"), devices: devices, allowed: allowed}
}
