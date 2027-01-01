package main

import (
	"flag"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/devnodes"
	"github.com/jackgan90/Asterhand/internal/executor"
	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/launch"
	"github.com/jackgan90/Asterhand/internal/platform/winfs"
)

// Private entry point for scripts/dev-nodes.ps1. Using a separate flag set
// prevents a normal --home or listener override from affecting a test run.
func runDevelopmentNode(args []string) error {
	flags := flag.NewFlagSet("dev-node", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	manifest := flags.String("manifest", "", "")
	name := flags.String("instance", "", "")
	headless := flags.Bool("headless", false, "")
	options := flags.String("runtime-options", "", "")
	installedHome := flags.String("installed-home", "", "")
	if flags.Parse(args) != nil || flags.NArg() != 0 || *manifest == "" || *name == "" {
		return i18n.Err("err.devnodes.invalid_group")
	}
	protected := []string{config.DefaultHome(), *installedHome}
	if base, err := os.UserConfigDir(); err == nil {
		protected = append(protected, filepath.Join(base, "Asterhand"))
	}
	instance, err := devnodes.Activate(*manifest, *name, *headless, protected...)
	if err != nil {
		return err
	}
	if err = ensureDevelopmentHome(instance, protected); err != nil {
		return err
	}
	c, unlock, err := config.OpenLocked(instance.Home)
	if err != nil {
		return err
	}
	defer unlock()
	cfg := c.Get()
	if cfg.NameDefault {
		cfg.Name, cfg.NameDefault = "Asterhand Dev "+instance.Name, false
	}
	cfg.WebListen, cfg.PeerListen, cfg.Endpoint = instance.Web, instance.Peer, instance.Endpoint
	if *options != "" {
		raw, err := os.ReadFile(*options)
		if err != nil {
			return err
		}
		cfg.SetRuntimeOptions(cfg.AgentRuntime, raw)
		cfg.MarkRuntimeOptionsExplicit(cfg.AgentRuntime, true)
	}
	if err := executor.ValidateSelection(cfg); err != nil {
		return err
	}
	if err := c.Save(cfg); err != nil {
		return err
	}
	return runNode(c, launch.Silent)
}

// Do not adopt an existing home (including a normal, non-development node).
// The ownership marker is deliberately outside the locked config directory.
func ensureDevelopmentHome(instance devnodes.Instance, protected []string) error {
	instance.Home = winfs.ExpandShortPath(instance.Home)
	parent := filepath.Dir(instance.Home)
	for _, path := range protected {
		if path == "" {
			continue
		}
		abs, err := filepath.Abs(path)
		abs = winfs.ExpandShortPath(abs)
		if err != nil || strings.EqualFold(abs, instance.Home) ||
			strings.HasPrefix(strings.ToLower(instance.Home), strings.ToLower(abs)+string(os.PathSeparator)) {
			return i18n.Err("err.devnodes.invalid_group")
		}
	}
	if err := os.MkdirAll(parent, 0700); err != nil {
		return err
	}
	real, err := filepath.EvalSymlinks(parent)
	if err != nil || !strings.EqualFold(real, parent) {
		return i18n.Err("err.devnodes.invalid_group")
	}
	marker := filepath.Join(parent, ".dev-node")
	if info, err := os.Lstat(instance.Home); err == nil {
		realHome, err := filepath.EvalSymlinks(instance.Home)
		if err != nil || !info.IsDir() || !strings.EqualFold(realHome, instance.Home) {
			return i18n.Err("err.devnodes.invalid_group")
		}
		identity, err := os.ReadFile(marker)
		if err != nil || string(identity) != instance.Name {
			return i18n.Err("err.devnodes.invalid_group")
		}
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	return config.AtomicFile(marker, []byte(instance.Name), 0600)
}
