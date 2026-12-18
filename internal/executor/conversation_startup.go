package executor

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/conversation"
)

const conversationStartupBudget = 180 * time.Second

type chatStartup struct {
	done     chan struct{}
	err      error
	previous *chatProcess
	epoch    uint64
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

// GatewayEpoch returns the monotonically increasing runtime epoch used to
// reject stale async startups and stale private-bridge calls across restarts.
func (r *ConversationRuntime) GatewayEpoch() uint64 {
	r.gate <- struct{}{}
	defer func() { <-r.gate }()
	return r.gatewayEpoch
}

// BeginStaticConfig enforces the full-path L1 configuring barrier:
//  1. Atomically blocks all Gateway acquire/start paths (ensure, PrepareRead,
//     Connection, and stale runStartup publication) while rejecting if another
//     static config or async startup is already in flight.
//  2. Verifies no workspace currently has in-flight operations.
//  3. Detaches any live Gateway process under r.gate, then stops it and drains
//     the workspace OUTSIDE r.gate, workspaceMu, and config write locks.
//
// Callers MUST defer the returned release() function once err == nil.
func (r *ConversationRuntime) BeginStaticConfig(ctx context.Context) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	select {
	case r.gate <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-r.ctx.Done():
		return nil, conversation.FailKey("unavailable", "err.conv.runtime.closed")
	}
	if r.ctx.Err() != nil {
		<-r.gate
		return nil, conversation.FailKey("unavailable", "err.conv.runtime.closed")
	}
	if r.configuring || r.startup != nil {
		<-r.gate
		return nil, conversation.FailKey("busy", "err.conv.busy_switching")
	}
	if r.anyWorkspaceBusy() {
		<-r.gate
		return nil, conversation.Fail("busy", "err.workspace.busy")
	}
	r.configuring = true
	r.gatewayEpoch++
	prev := r.process
	r.process, r.fingerprint, r.failedStartup = nil, "", ""
	<-r.gate

	// Stop the detached Gateway completely outside r.gate, workspaceMu, and config locks.
	if prev != nil {
		if err := prev.close(); err != nil {
			r.gate <- struct{}{}
			r.configuring = false
			<-r.gate
			return nil, err
		}
	}

	var once sync.Once
	release := func() {
		once.Do(func() {
			r.gate <- struct{}{}
			r.configuring = false
			<-r.gate
		})
	}
	return release, nil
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
	if r.configuring {
		return nil, nil, conversation.FailKey("busy", "err.conv.busy_switching")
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
	r.gatewayEpoch++
	startup := &chatStartup{done: make(chan struct{}), previous: r.process, epoch: r.gatewayEpoch}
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
		startCtx := context.WithValue(ctx, gatewayEpochKey{}, attempt.epoch)
		process, err = r.start(startCtx, c, options, provider, key, root)
	}

	// Verify runtime lifecycle and epoch before publishing. If stale or closed,
	// close the newly started process OUTSIDE r.gate to avoid blocking callers.
	r.gate <- struct{}{}
	stale := r.ctx.Err() != nil || r.configuring || attempt.epoch != r.gatewayEpoch
	if stale {
		<-r.gate
		if process != nil {
			_ = process.close()
			process = nil
		}
		if r.ctx.Err() != nil {
			err = conversation.FailKey("unavailable", "err.conv.runtime.closed")
		} else {
			err = conversation.FailKey("busy", "err.conv.busy_switching")
		}
		r.gate <- struct{}{}
		attempt.err = err
		if r.startup == attempt {
			r.startup = nil
		}
		close(attempt.done)
		<-r.gate
		return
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
	<-r.gate
}
