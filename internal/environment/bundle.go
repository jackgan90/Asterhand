package environment

import (
	"context"
	"crypto/sha256"
	"os"
	"path/filepath"
	"runtime"

	"github.com/jackgan90/Asterhand/internal/buildinfo"
	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/executor"
	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/llm"
	"github.com/jackgan90/Asterhand/internal/platform/bundleverify"
	"github.com/jackgan90/Asterhand/packaging"
)

// CheckBundle is read-only and needs neither a node home nor credentials/network.
func CheckBundle(ctx context.Context, base string) error {
	b, err := os.ReadFile(filepath.Join(base, "packaging", "dependencies.json"))
	if err != nil {
		return err
	}
	if sha256.Sum256(b) != packaging.Digest() {
		return i18n.Err("err.env.manifest_mismatch")
	}
	if runtime.GOOS == "windows" {
		host, err := bundleverify.VerifyInputHost(base, buildinfo.Version, buildinfo.SourceDigest)
		if err != nil {
			return err
		}
		host.Close()
		recorder, err := bundleverify.VerifyRecorder(base, buildinfo.Version, buildinfo.SourceDigest)
		if err != nil {
			return err
		}
		recorder.Close()
		decoder, err := bundleverify.VerifyMediaDecoder(base, buildinfo.Version, buildinfo.SourceDigest)
		if err != nil {
			return err
		}
		decoder.Close()
	}
	return checkBundleTargets(ctx, base, packaging.Dependencies(), func(id string) (executor.Runtime, error) {
		return executor.RuntimeFor(id, nil)
	})
}

func checkBundleTargets(ctx context.Context, base string, catalog packaging.Catalog, resolve func(string) (executor.Runtime, error)) error {
	if err := catalog.Validate(); err != nil {
		return err
	}
	for _, target := range catalog.Bundle.Targets {
		c := config.Config{AgentRuntime: target.Runtime, LLM: llm.Selection{Provider: target.Provider, Model: target.Model, CredentialRef: target.CredentialRef, Endpoint: target.Endpoint}}
		adapter, err := resolve(target.Runtime)
		if err != nil {
			return i18n.Wrap("err.env.bundle_target", map[string]string{"id": target.ID}, err)
		}
		c = adapter.Discover(c, base)
		if err = adapter.Validate(c); err == nil {
			_, err = adapter.Check(ctx, c)
		}
		if err != nil {
			return i18n.Wrap("err.env.bundle_target", map[string]string{"id": target.ID}, err)
		}
	}
	return nil
}
