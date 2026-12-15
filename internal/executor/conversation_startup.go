package executor

import (
	"context"
	"os"
	"path/filepath"
	"time"

	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/conversation"
)

const conversationStartupBudget = 180 * time.Second

type chatStartup struct {
	done     chan struct{}
	err      error
	previous *chatProcess
}

type startupIntent uint8

const (
	startOnDemand startupIntent = iota
	startForHistory
	refreshRunning
)

type chatStarter func(context.Context, config.Config, openClawOptions, providerBridge, string, string) (*chatProcess, error)

func startConversationProcess(ctx context.Context, c config.Config, options openClawOptions, provider providerBridge, key, root string) (*chatProcess, error) {
	if err := os.MkdirAll(root, 0700); err != nil {
		return nil, err
	}
	diagnostic := newChatDiagnostics(root)
	if err := checkConversationBundle(ctx, options, provider, c.LLM.Provider); err != nil {
		diagnostic.finish("bundle_invalid")
		return nil, err
	}
	process, err := startChatProcess(ctx, c, options, provider, key, root, diagnostic)
	if err != nil {
		diagnostic.failedIfStarting()
	}
	return process, err
}

// PrepareRead starts or joins the same runtime as ensure but does not block a
// peer HTTP request during cold startup. The caller may only retry the read.
func (r *ConversationRuntime) PrepareRead(ctx context.Context, binding conversation.Binding) (bool, error) {
	process, _, err := r.beginStartupFor(ctx, binding, startForHistory)
	return process != nil, err
}

// Startup belongs to the runtime, not the history request that happened to
// arrive first. Waiting callers can leave without killing recovery in progress.
func (r *ConversationRuntime) ensure(ctx context.Context, binding conversation.Binding) (*chatProcess, error) {
	for {
		process, startup, err := r.beginStartup(ctx, binding)
		if err != nil || process != nil {
			return process, err
		}
		select {
		case <-startup.done:
			if startup.err != nil {
				return nil, startup.err
			}
			// Recheck configuration and ownership after waiting; settings may have
			// changed while a read-only request was starting the previous runtime.
		case <-ctx.Done():
			return nil, conversation.FailKey("unavailable", "err.conv.runtime.starting_draft_kept")
		case <-r.ctx.Done():
			return nil, conversation.FailKey("unavailable", "err.conv.runtime.closed")
		}
	}
}

func (r *ConversationRuntime) beginStartup(ctx context.Context, binding conversation.Binding) (*chatProcess, *chatStartup, error) {
	return r.beginStartupFor(ctx, binding, startOnDemand)
}

func (r *ConversationRuntime) beginStartupFor(ctx context.Context, binding conversation.Binding, intent startupIntent) (*chatProcess, *chatStartup, error) {
	select {
	case r.gate <- struct{}{}:
		defer func() { <-r.gate }()
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	case <-r.ctx.Done():
		return nil, nil, conversation.FailKey("unavailable", "err.conv.runtime.closed")
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if r.ctx.Err() != nil {
		return nil, nil, conversation.FailKey("unavailable", "err.conv.runtime.closed")
	}
	c := r.config.Get()
	options, err := clawOptions(c)
	if err != nil || binding.Runtime != "openclaw" || c.AgentRuntime != "openclaw" || binding.Generation != chatBindingID() {
		return nil, nil, conversation.FailKey("binding_changed", "err.conv.runtime.binding_unavailable")
	}
	provider, err := openClawProvider(c)
	if err != nil {
		return nil, nil, err
	}
	key, _ := r.config.Credential(c.LLM.CredentialRef)
	fingerprint := chatFingerprint(c, options, key)
	if r.startup != nil {
		return nil, r.startup, nil
	}
	live := r.process != nil && r.process.alive()
	if live && r.fingerprint == fingerprint {
		return r.process, nil, nil
	}
	// A status poll can replace an obsolete live process, but never bring up
	// an unopened or dead runtime. Settings admission excludes active turns.
	if intent == refreshRunning && (!live || key == "") {
		return nil, nil, conversation.FailKey("unavailable", "err.conv.runtime.binding_unavailable")
	}
	// A retrying history view must surface a failed startup instead of
	// starting the same broken runtime every time it polls for readiness.
	if intent != startOnDemand && r.failedStartup == fingerprint {
		return nil, nil, conversation.FailKey("unavailable", "err.conv.runtime.startup_failed")
	}
	// Retiring a process can take seconds. Report connecting immediately and
	// let the same shared attempt wait for its workspace to drain.
	startup := &chatStartup{done: make(chan struct{}), previous: r.process}
	r.process = nil
	r.startup = startup
	root := filepath.Join(r.config.Home, "conversations", "runtime-"+binding.Generation)
	go r.runStartup(startup, c, options, provider, key, root, fingerprint)
	return nil, startup, nil
}

func (r *ConversationRuntime) runStartup(attempt *chatStartup, c config.Config, options openClawOptions, provider providerBridge, key, root, fingerprint string) {
	ctx, cancel := context.WithTimeout(r.ctx, conversationStartupBudget)
	defer cancel()
	process := attempt.previous
	var err error
	if process != nil {
		err = process.close()
	}
	if err == nil {
		process, err = r.start(ctx, c, options, provider, key, root)
	}
	r.gate <- struct{}{}
	defer func() { <-r.gate }()
	if r.ctx.Err() != nil && process != nil {
		err = process.close()
		if err == nil {
			process = nil
			err = conversation.FailKey("unavailable", "err.conv.runtime.closed")
		}
	}
	if process != nil {
		r.process, r.fingerprint = process, ""
		if err == nil {
			r.fingerprint = fingerprint
		}
	}
	attempt.err = err
	r.failedStartup = ""
	if err != nil {
		r.failedStartup = fingerprint
	}
	r.startup = nil
	close(attempt.done)
}
