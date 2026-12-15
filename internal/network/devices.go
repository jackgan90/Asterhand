package network

import (
	"context"
	"net"
	"net/netip"
	"slices"
	"sort"
	"strings"

	"github.com/jackgan90/Asterhand/internal/devnodes"
	"github.com/jackgan90/Asterhand/internal/i18n"
)

type Device struct {
	Name     string `json:"name"`
	Endpoint string `json:"endpoint"`
	Online   bool   `json:"online"`
}

var tailnet = netip.MustParsePrefix("100.64.0.0/10")

func Devices(ctx context.Context) ([]Device, error) {
	data := sharedStatus.read(ctx)
	if data.devices == nil {
		return nil, i18n.Err(data.status.MessageKey)
	}
	return slices.Clone(data.devices), nil
}

func Candidates(ctx context.Context, listener string) ([]Device, error) {
	if _, dev := devnodes.Current(); dev {
		rows := []Device{}
		for _, p := range devnodes.Candidates() {
			rows = append(rows, Device{Name: p.Name, Endpoint: p.Endpoint, Online: true})
		}
		return rows, nil
	}
	if listener == "" || LoopbackListener(listener) {
		return []Device{}, nil
	}
	return Devices(ctx)
}

func AllowsCandidate(ctx context.Context, listener, address string) bool {
	if ctx.Err() != nil || listener == "" {
		return false
	}
	if _, dev := devnodes.Current(); dev {
		return slices.ContainsFunc(devnodes.Candidates(), func(d devnodes.Instance) bool { return d.Endpoint == address })
	}
	if LoopbackListener(listener) {
		// Standalone loopback fixtures have ephemeral ports and no development manifest.
		addr, err := netip.ParseAddrPort(strings.TrimPrefix(address, "https://"))
		return err == nil && addr.Addr().IsLoopback() && addr.Port() != 0 && address == "https://"+addr.String()
	}
	return sharedStatus.read(ctx).allowed[address]
}

type tailStatus struct {
	Version      string
	BackendState string
	TailscaleIPs []string
	Self         *struct{ TailscaleIPs []string }
	Peer         map[string]struct {
		HostName, DNSName, OS string
		Online                bool
		TailscaleIPs          []string
	}
}

func (raw *tailStatus) devices() ([]Device, map[string]bool) {
	if raw.BackendState != "Running" {
		return nil, nil
	}
	rows := []Device{}
	allowed := make(map[string]bool, len(raw.Peer))
	for _, p := range raw.Peer {
		for _, ip := range p.TailscaleIPs {
			addr, err := netip.ParseAddr(ip)
			if err != nil || !tailnet.Contains(addr) {
				continue
			}
			endpoint := "https://" + net.JoinHostPort(ip, "17433")
			if allowed[endpoint] {
				continue
			}
			allowed[endpoint] = true
			// OS is a display hint only. Never use it to authorize an address.
			if strings.EqualFold(p.OS, "ios") || strings.EqualFold(p.OS, "android") {
				break
			}
			name := strings.TrimSuffix(p.DNSName, ".")
			if name == "" {
				name = p.HostName
				if name == "" {
					name = ip
				}
			}
			rows = append(rows, Device{Name: name, Endpoint: endpoint, Online: p.Online})
			break
		}
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].Online != rows[j].Online {
			return rows[i].Online
		}
		if rows[i].Name == rows[j].Name {
			return rows[i].Endpoint < rows[j].Endpoint
		}
		return rows[i].Name < rows[j].Name
	})
	return rows, allowed
}
