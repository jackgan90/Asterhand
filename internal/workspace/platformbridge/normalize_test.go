package platformbridge

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackgan90/Asterhand/internal/workspace/contract"
)

func TestPlatformNormalizationVectors(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "tests", "platform-normalize-vectors.json"))
	if err != nil {
		t.Fatal(err)
	}
	var vectors []struct {
		Tool                  string
		Args                  json.RawMessage
		Digest, Action, Error string
		LongTimeout           bool
	}
	if err := json.Unmarshal(data, &vectors); err != nil {
		t.Fatal(err)
	}
	for _, v := range vectors {
		t.Run(v.Tool, func(t *testing.T) {
			_, action, digest, longTimeout, err := NormalizeArgs(v.Tool, v.Args)
			if v.Error != "" {
				if contract.Code(err) != v.Error {
					t.Fatalf("error %v, want %s", err, v.Error)
				}
				return
			}
			if err != nil || action != v.Action || digest != v.Digest || longTimeout != v.LongTimeout {
				t.Fatalf("action=%s digest=%s longTimeout=%v err=%v, want %s/%s/%v", action, digest, longTimeout, err, v.Action, v.Digest, v.LongTimeout)
			}
		})
	}
}

func TestPlatformCommandLogCursorByteLimit(t *testing.T) {
	cursor := strings.Repeat("é", 24576/2)
	raw := func(value string) []byte {
		data, err := json.Marshal(map[string]string{
			"action": "logs", "command_id": "fixture", "run_id": "run", "cursor": value,
		})
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	if CommandLogCursorLimit() != len(cursor) {
		t.Fatalf("cursor limit = %d", CommandLogCursorLimit())
	}
	if _, _, _, _, err := NormalizeArgs("local_command_run_status", raw(cursor)); err != nil {
		t.Fatal(err)
	}
	if _, _, _, _, err := NormalizeArgs("local_command_run_status", raw(cursor+"a")); contract.Code(err) != "invalid_request" {
		t.Fatal(err)
	}
	listArgs, _ := json.Marshal(map[string]string{"cursor": cursor})
	if _, _, _, _, err := NormalizeArgs("local_commands_list", listArgs); contract.Code(err) != "invalid_request" {
		t.Fatal(err)
	}
}

func TestPlatformWorkerServiceTierNormalization(t *testing.T) {
	marshal := func(v map[string]any) []byte {
		t.Helper()
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	for _, tc := range []struct {
		tool string
		base map[string]any
	}{
		{"coding_worker_create", map[string]any{"harness_id": "codex", "workspace_root": "C:/repo"}},
		{"coding_worker_send", map[string]any{"action": "send", "worker_id": "w1", "prompt": "review"}},
	} {
		digests := map[string]bool{}
		for _, tier := range []string{"", "inherit", "standard", "fast"} {
			args := map[string]any{}
			for k, v := range tc.base {
				args[k] = v
			}
			if tier != "" {
				args["service_tier"] = tier
			}
			_, _, digest, _, err := NormalizeArgs(tc.tool, marshal(args))
			if err != nil {
				t.Fatalf("%s tier=%q failed: %v", tc.tool, tier, err)
			}
			if digests[digest] {
				t.Fatalf("%s tier=%q collided with an earlier digest", tc.tool, tier)
			}
			digests[digest] = true
		}
		for _, bad := range []any{nil, "", "FAST", "fast ", "priority", "turbo", true, 1} {
			args := map[string]any{"service_tier": bad}
			for k, v := range tc.base {
				args[k] = v
			}
			if _, _, _, _, err := NormalizeArgs(tc.tool, marshal(args)); contract.Code(err) != "invalid_request" {
				t.Fatalf("%s bad tier=%#v: got %v, want invalid_request", tc.tool, bad, err)
			}
		}
	}
	for _, disallowed := range []map[string]any{
		{"action": "steer", "turn_id": "t1", "text": "more", "service_tier": "fast"},
		{"action": "reply", "turn_id": "t1", "text": "yes", "service_tier": "standard"},
	} {
		if _, _, _, _, err := NormalizeArgs("coding_worker_send", marshal(disallowed)); contract.Code(err) != "invalid_request" {
			t.Fatalf("coding_worker_send %v: got %v, want invalid_request", disallowed["action"], err)
		}
	}
}
