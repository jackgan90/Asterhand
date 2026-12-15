// Package privatedirs lists application and user data roots shared by the
// assistant, workspace chooser and coding Workers. Consumers check both
// the original location and resolved targets before granting access.
package privatedirs

import (
	"os"
	"path/filepath"

	"github.com/jackgan90/Asterhand/internal/devnodes"
)

type Root struct {
	Label, Path string
}

// Harness homes can contain explicitly authorized Git worktrees. Keep them
// identifiable so that only the Worker service can apply that exception.
func HarnessHomes() []string { return []string{".gemini", ".codex", ".claude", ".dsh"} }

func Common(nodeHome string) []Root {
	var roots []Root
	add := func(label, p string) {
		if p != "" {
			roots = append(roots, Root{label, p})
		}
	}
	add("asterhand-home", nodeHome)
	for _, home := range devnodes.ProtectedRoots() {
		add("asterhand-home", home)
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		for _, relative := range []string{
			".ssh", ".aws", ".gnupg", ".kube", ".azure", ".docker", ".npmrc",
			".pypirc", ".netrc", ".git-credentials", ".vault-token", ".claude.json",
			".config/gh", ".config/gcloud", "Library/Keychains", ".local/share/keyrings",
		} {
			add("~/"+relative, filepath.Join(home, relative))
		}
	}
	fromEnv := func(env string, names ...string) {
		if base := os.Getenv(env); base != "" {
			for _, name := range names {
				add("%"+env+"%/"+name, filepath.Join(base, name))
			}
		}
	}
	fromEnv("APPDATA", "Asterhand", "GitHub CLI", "gcloud", "Microsoft/Credentials", "Microsoft/Protect")
	fromEnv("LOCALAPPDATA", "gcloud", "Microsoft/Credentials", "Tailscale")
	fromEnv("ProgramData", "Tailscale")
	return roots
}
