package automation

import (
	"encoding/json"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestPanelHotEnableFromOffAdvertisesResourcesOnUIConnectionsOnly(t *testing.T) {
	stub := &stubPanelCaller{}
	defs := []Definition{{Name: "workers_list", Role: "read", Toolset: ToolsetCollab}}
	html := func(callerID string) string { return "<!doctype html><p>" + callerID + "</p>" }

	for _, tc := range []struct {
		callerID string
		uri      string
		wantRev  bool
	}{
		{callerID: "antigravity", uri: antigravityPanelResourceURI, wantRev: false},
		{callerID: "codex", uri: codexPanelResourceURI, wantRev: true},
	} {
		t.Run(tc.callerID+"_hot_enable", func(t *testing.T) {
			// Start with panel toggle OFF.
			host := NewMCPHostWithCLIPath(stub, testPanelPrincipal(tc.callerID, false), defs, "")
			host.enablePanelNegotiation(html)
			client := connectInMemoryPanel(t, host, true, true)

			initRes := client.InitializeResult()
			if initRes == nil || initRes.Capabilities == nil || initRes.Capabilities.Resources == nil || !initRes.Capabilities.Resources.ListChanged {
				t.Fatalf("%s UI connection must advertise resources.listChanged even when toggle starts OFF: %+v", tc.callerID, initRes)
			}
			// While toggle is OFF, resources/list is empty and panel resource cannot be read.
			resList, err := client.ListResources(t.Context(), nil)
			if err != nil {
				t.Fatal(err)
			}
			if len(resList.Resources) != 0 {
				t.Fatalf("%s toggle OFF exposed resources: %+v", tc.callerID, resList.Resources)
			}
			if _, err := client.ReadResource(t.Context(), &mcp.ReadResourceParams{URI: tc.uri}); err == nil {
				t.Fatalf("%s toggle OFF unexpectedly allowed ReadResource(%s)", tc.callerID, tc.uri)
			}

			// Hot-enable toggle ON on the EXACT SAME live connection (no reconnect/restart).
			host.SyncPrincipal(testPanelPrincipal(tc.callerID, true))
			listed, err := client.ListTools(t.Context(), nil)
			if err != nil {
				t.Fatal(err)
			}
			names := map[string]bool{}
			for _, tool := range listed.Tools {
				names[tool.Name] = true
			}
			if !names["panel_open"] || !names["panel_read"] || !names["panel_action"] || names["panel_review"] != tc.wantRev {
				t.Fatalf("%s hot-enabled tools mismatch: %+v", tc.callerID, names)
			}
			resAfter, err := client.ListResources(t.Context(), nil)
			if err != nil || len(resAfter.Resources) != 1 || resAfter.Resources[0].URI != tc.uri {
				t.Fatalf("%s hot-enabled resources mismatch: %+v err=%v", tc.callerID, resAfter, err)
			}
			readRes, err := client.ReadResource(t.Context(), &mcp.ReadResourceParams{URI: tc.uri})
			if err != nil || len(readRes.Contents) != 1 || readRes.Contents[0].Text != "<!doctype html><p>"+tc.callerID+"</p>" {
				t.Fatalf("%s hot-enabled ReadResource failed: %+v err=%v", tc.callerID, readRes, err)
			}
		})
	}

	// Headless CLI without io.modelcontextprotocol/ui must NOT advertise resources capability when toggle is OFF.
	cliHost := NewMCPHostWithCLIPath(stub, testPanelPrincipal("antigravity", false), defs, "")
	cliHost.enablePanelNegotiation(html)
	cliClient := connectInMemoryPanel(t, cliHost, false, false)
	if caps := cliClient.InitializeResult().Capabilities; caps != nil && caps.Resources != nil {
		t.Fatalf("headless CLI without UI extension unexpectedly advertised resources capability: %+v", caps.Resources)
	}

	// Stateless server/discover WITH io.modelcontextprotocol/ui while toggle is OFF also advertises resources.listChanged.
	discHost := NewMCPHostWithCLIPath(stub, testPanelPrincipal("antigravity", false), defs, "")
	discHost.enablePanelNegotiation(html)
	srvTr, cliTr := mcp.NewInMemoryTransports()
	ss, err := discHost.Server.Connect(t.Context(), srvTr, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ss.Close() }()
	rawConn, err := cliTr.Connect(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rawConn.Close() }()
	discID, _ := jsonrpc.MakeID("ag-disc-off-ui")
	discParams, _ := json.Marshal(map[string]any{
		"_meta": map[string]any{
			mcp.MetaKeyProtocolVersion: "2026-07-28",
			mcp.MetaKeyClientInfo:      map[string]any{"name": "antigravity", "version": "1.0"},
			mcp.MetaKeyClientCapabilities: map[string]any{
				"extensions": map[string]any{"io.modelcontextprotocol/ui": map[string]any{}},
			},
		},
	})
	if err := rawConn.Write(t.Context(), &jsonrpc.Request{ID: discID, Method: "server/discover", Params: discParams}); err != nil {
		t.Fatal(err)
	}
	msg, err := rawConn.Read(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	resp, ok := msg.(*jsonrpc.Response)
	if !ok || resp.Error != nil {
		t.Fatalf("discover with UI failed: %#v", msg)
	}
	var discRes mcp.DiscoverResult
	if err := json.Unmarshal(resp.Result, &discRes); err != nil {
		t.Fatal(err)
	}
	if discRes.Capabilities == nil || discRes.Capabilities.Resources == nil || !discRes.Capabilities.Resources.ListChanged {
		t.Fatalf("discover with UI while toggle OFF must advertise resources.listChanged: %+v", discRes.Capabilities)
	}
}
