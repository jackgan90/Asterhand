package workerblock_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"testing"

	"github.com/jackgan90/Asterhand/internal/automation/core"
	"github.com/jackgan90/Asterhand/internal/automation/workerblock"
)

func TestHasHomeFlag(t *testing.T) {
	cases := []struct {
		args []string
		want bool
	}{
		{nil, false},
		{[]string{"--caller", "codex"}, false},
		{[]string{"--home", "/tmp/node"}, true},
		{[]string{"-home", "/tmp/node"}, true},
		{[]string{"--home=/tmp/node"}, true},
		{[]string{"-home=/tmp/node"}, true},
		{[]string{"--", "--home", "/tmp/node"}, false},
		{[]string{"--home", "/tmp/node", "--", "extra"}, true},
	}
	for _, tc := range cases {
		if got := workerblock.HasHomeFlag(tc.args); got != tc.want {
			t.Fatalf("HasHomeFlag(%v) = %v, want %v", tc.args, got, tc.want)
		}
	}
}

func TestCheckWorkerCLIAndServeManagedWorkerMCP(t *testing.T) {
	t.Setenv("ASTERHAND_MANAGED_WORKER", "1")
	t.Setenv("ASTERHAND_MANAGED_HARNESS", "antigravity")

	var out bytes.Buffer
	err := workerblock.CheckWorkerCLI(&out)
	var exit *workerblock.ExitError
	if !errors.As(err, &exit) || exit.Code != 3 {
		t.Fatalf("expected ExitError code 3, got %v", err)
	}
	var payload map[string]any
	if err := json.Unmarshal(out.Bytes(), &payload); err != nil {
		t.Fatalf("invalid JSON output %q: %v", out.String(), err)
	}
	if payload["api_version"] != core.APIVersion {
		t.Fatalf("unexpected api_version: %+v", payload)
	}
	if _, hasNode := payload["node_id"]; !hasNode {
		t.Fatalf("expected node_id key in response envelope: %+v", payload)
	}
	if _, hasInst := payload["instance_id"]; !hasInst {
		t.Fatalf("expected instance_id key in response envelope: %+v", payload)
	}
	errObj, _ := payload["error"].(map[string]any)
	if errObj["code"] != core.CodeForbidden {
		t.Fatalf("unexpected error payload: %+v", payload)
	}

	for _, env := range [][2]string{{"", "antigravity"}, {"1", ""}, {"1", "codex"}} {
		t.Setenv("ASTERHAND_MANAGED_WORKER", env[0])
		t.Setenv("ASTERHAND_MANAGED_HARNESS", env[1])
		out.Reset()
		if err := workerblock.CheckWorkerCLI(&out); err != nil || out.Len() != 0 {
			t.Fatalf("env %v unexpectedly blocked: err=%v out=%q", env, err, out.String())
		}
		if handled, err := workerblock.ServeManagedWorkerMCP(t.Context()); handled || err != nil {
			t.Fatalf("env %v unexpectedly intercepted MCP: handled=%v err=%v", env, handled, err)
		}
	}
}
