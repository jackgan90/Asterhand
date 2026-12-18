package app

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type realDefsRestartCaller struct {
	instanceID string
	defs       []automation.Definition
}

func (r *realDefsRestartCaller) Call(ctx context.Context, op, id string, args json.RawMessage) (automation.Response, error) {
	return automation.Response{
		Version:  automation.APIVersion,
		Instance: r.instanceID,
		Data: map[string]any{
			"instance_id":     r.instanceID,
			"policy_revision": "rev1",
			"roles":           []string{"read", "edit", "execute"},
			"toolsets":        map[string]bool{automation.ToolsetGeneral: true, automation.ToolsetCollab: true},
		},
	}, nil
}

func (r *realDefsRestartCaller) FetchDefinitions(ctx context.Context) (string, []automation.Definition, error) {
	return r.instanceID, r.defs, nil
}

func TestAllAutomationDefinitionsJSONRoundTripZeroSpuriousListChanged(t *testing.T) {
	liveDefs := AutomationDefinitions()
	raw, err := json.Marshal(liveDefs)
	if err != nil {
		t.Fatal(err)
	}
	var decoded []automation.Definition
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	caller := &realDefsRestartCaller{instanceID: "inst_a", defs: decoded}
	pAll := automation.Principal{
		ID:       "harness:claude-code",
		CallerID: "claude-code",
		Roles:    []string{"read", "edit", "execute"},
		Toolsets: map[string]bool{automation.ToolsetGeneral: true, automation.ToolsetCollab: true},
	}
	host := automation.NewMCPHostWithCLIPath(caller, pAll, liveDefs, "asterhand-cli.exe")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	t1, t2 := mcp.NewInMemoryTransports()
	ss, err := host.Server.Connect(ctx, t1, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	changed := make(chan struct{}, 4)
	client := mcp.NewClient(&mcp.Implementation{Name: "full-defs-check", Version: "1"}, &mcp.ClientOptions{
		ToolListChangedHandler: func(context.Context, *mcp.ToolListChangedRequest) {
			select {
			case changed <- struct{}{}:
			default:
			}
		},
	})
	cs, err := client.Connect(ctx, t2, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()

	caller.instanceID = "inst_b"
	host.SyncFromDaemon(ctx, "claude-code")
	select {
	case <-changed:
		t.Fatal("same-schema daemon restart with full AutomationDefinitions emitted spurious tools/list_changed")
	case <-time.After(60 * time.Millisecond):
	}
}
