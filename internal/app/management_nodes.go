package app

import (
	"context"
	"strings"

	"github.com/jackgan90/Asterhand/internal/desktop"
	"github.com/jackgan90/Asterhand/internal/i18n"
	ipc "github.com/jackgan90/Asterhand/internal/managementipc"
)

func (a *App) managementNodes(ctx context.Context, m ipc.Message) (any, error) {
	locale := a.requestLocale(nil)
	switch m.Op {
	case "node.info":
		return a.infoFor(locale), nil
	case "node.stop":
		if err := decodeManagement(m.Payload, &struct{}{}); err != nil {
			return nil, err
		}
		if !a.RequestStop(true) {
			return nil, i18n.Err("err.app.node_stopping")
		}
		return map[string]bool{"stopping": true}, nil
	case "peers.list":
		var in struct {
			Cached bool `json:"cached"`
		}
		if err := decodeManagement(m.Payload, &in); err != nil {
			return nil, err
		}
		return a.peersSnapshot(ctx, in.Cached, locale)
	case "peers.update_access":
		var in peerAccessInput
		if err := decodeManagement(m.Payload, &in); err != nil {
			return nil, err
		}
		result, _, err := a.updatePeerAccess(in)
		return result, err
	case "network.switch":
		var in struct {
			Enabled *bool `json:"enabled"`
		}
		if err := decodeManagement(m.Payload, &in); err != nil || in.Enabled == nil {
			return nil, i18n.Err("err.management.protocol")
		}
		result, _, err := a.switchNetwork(ctx, *in.Enabled, locale)
		return result, err
	case "group.get":
		return a.Peers.View()
	case "shell.open_dir":
		var in struct {
			Directory string `json:"directory"`
		}
		if err := decodeManagement(m.Payload, &in); err != nil {
			return nil, err
		}
		dir, err := managementDirectory(a.Config.Home, in.Directory)
		if err != nil {
			return nil, err
		}
		if err = desktop.Open(dir); err != nil {
			return nil, i18n.Err("err.management.open_dir")
		}
		return map[string]bool{"opened": true}, nil
	}
	result, _, err := a.changeGroup(ctx, strings.TrimPrefix(m.Op, "group."), func(in *groupChange) error {
		return decodeManagement(m.Payload, in)
	})
	return result, err
}

func managementDirectory(home, kind string) (string, error) {
	switch kind {
	case "data", "logs":
		// startup.log, error.log and launcher.log live directly in the node home.
		return home, nil
	default:
		return "", i18n.Err("err.management.protocol")
	}
}
