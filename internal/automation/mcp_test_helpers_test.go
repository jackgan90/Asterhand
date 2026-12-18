package automation_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type fakeMCPCaller struct {
	fn func(context.Context, string, string, json.RawMessage) (automation.Response, error)
}

func (f fakeMCPCaller) Call(ctx context.Context, op, id string, args json.RawMessage) (automation.Response, error) {
	return f.fn(ctx, op, id, args)
}

func connectTestMCPHost(t *testing.T, host *automation.MCPHost, clientName string, timeout time.Duration, listChangedBuf int) (context.Context, *mcp.ClientSession, chan struct{}) {
	t.Helper()
	var ctx context.Context
	var cancel context.CancelFunc
	if timeout > 0 {
		ctx, cancel = context.WithTimeout(context.Background(), timeout)
	} else {
		ctx, cancel = context.WithCancel(context.Background())
	}
	t.Cleanup(cancel)

	t1, t2 := mcp.NewInMemoryTransports()
	serverSession, err := host.Server.Connect(ctx, t1, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = serverSession.Close() })

	var listChangedCh chan struct{}
	var opts *mcp.ClientOptions
	if listChangedBuf > 0 {
		listChangedCh = make(chan struct{}, listChangedBuf)
		opts = &mcp.ClientOptions{
			ToolListChangedHandler: func(ctx context.Context, req *mcp.ToolListChangedRequest) {
				select {
				case listChangedCh <- struct{}{}:
				default:
				}
			},
		}
	}
	client := mcp.NewClient(&mcp.Implementation{Name: clientName, Version: "1.0"}, opts)
	clientSession, err := client.Connect(ctx, t2, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = clientSession.Close() })
	return ctx, clientSession, listChangedCh
}

func listMCPToolNames(t *testing.T, ctx context.Context, clientSession *mcp.ClientSession) map[string]bool {
	t.Helper()
	res, err := clientSession.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]bool{}
	for _, tool := range res.Tools {
		out[tool.Name] = true
	}
	return out
}
