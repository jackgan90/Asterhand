package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/platform/textcodec"
	"github.com/jackgan90/Asterhand/web/panel"
)

const panelSourceLimit = 4 << 10

// Installation type is fixed at startup. Only Fast installations consult the
// worktree selection, which may change between any two resource reads.
func newPanelHTMLSource(home string, localFastInstall bool) func(string) (automation.PanelHTMLDocument, bool) {
	path := filepath.Join(home, "dev-panel-source.json")
	var mu sync.Mutex
	var lastWarning string
	report := func(message string) {
		message = textcodec.ClampUTF8String(strings.Join(strings.Fields(message), " "), 256)
		mu.Lock()
		defer mu.Unlock()
		if message != "" && message != lastWarning {
			log.Print(message)
		}
		lastWarning = message
	}
	return func(callerID string) (automation.PanelHTMLDocument, bool) {
		if !panel.DesktopPanelSupported(callerID) {
			return automation.PanelHTMLDocument{}, false
		}
		if localFastInstall {
			dir, err := readPanelSource(path)
			switch {
			case err != nil:
				report("desktop panel embedded: " + err.Error())
			case dir == "":
				report("")
			default:
				page, err := panel.BuildDesktopPanelHTMLFromDir(callerID, dir)
				if err == nil {
					report("")
					return automation.PanelHTMLDocument{Source: "live", HTML: page}, true
				}
				report("desktop panel live_error: " + err.Error())
				locale := i18n.Effective()
				page = panel.DesktopPanelDevErrorHTML(
					callerID,
					i18n.T(locale, "desktop.panel.dev_error_title"),
					i18n.T(locale, "desktop.panel.dev_error_hint"),
					err.Error(),
				)
				return automation.PanelHTMLDocument{Source: "live_error", HTML: page}, true
			}
		}
		return automation.PanelHTMLDocument{Source: "embedded", HTML: panel.DesktopPanelHTML(callerID)}, true
	}
}

func readPanelSource(path string) (string, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, panelSourceLimit+1))
	if err != nil {
		return "", err
	}
	if len(b) > panelSourceLimit {
		return "", errors.New("dev-panel-source.json exceeds 4 KiB")
	}
	// Match the exact property names used by panel-live-source.ps1.
	var config map[string]json.RawMessage
	var schema int
	var webDir string
	if !utf8.Valid(b) || json.Unmarshal(textcodec.TrimUTF8BOM(b), &config) != nil ||
		json.Unmarshal(config["schema"], &schema) != nil || schema != 1 ||
		json.Unmarshal(config["web_dir"], &webDir) != nil || !filepath.IsAbs(webDir) {
		return "", errors.New("invalid dev-panel-source.json")
	}
	dir := filepath.Clean(webDir)
	info, err := os.Lstat(dir)
	if err != nil {
		return "", fmt.Errorf("web_dir unavailable: %w", err)
	}
	if info.Mode().Type() != os.ModeDir {
		return "", errors.New("web_dir is not a regular directory")
	}
	return dir, nil
}
