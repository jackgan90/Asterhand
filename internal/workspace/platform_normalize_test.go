package workspace

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPlatformNormalizationVectors(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "tests", "platform-normalize-vectors.json"))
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
			_, action, digest, err := normalizePlatformArgs(v.Tool, v.Args)
			if v.Error != "" {
				if Code(err) != v.Error {
					t.Fatalf("error %v, want %s", err, v.Error)
				}
				return
			}
			if err != nil || action != v.Action || digest != v.Digest {
				t.Fatalf("action=%s digest=%s err=%v, want %s/%s", action, digest, err, v.Action, v.Digest)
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
	if PlatformCommandLogCursorLimit() != len(cursor) {
		t.Fatalf("cursor limit = %d", PlatformCommandLogCursorLimit())
	}
	if _, _, _, err := normalizePlatformArgs("local_command_run_status", raw(cursor)); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := normalizePlatformArgs("local_command_run_status", raw(cursor+"a")); Code(err) != "invalid_request" {
		t.Fatal(err)
	}
	listArgs, _ := json.Marshal(map[string]string{"cursor": cursor})
	if _, _, _, err := normalizePlatformArgs("local_commands_list", listArgs); Code(err) != "invalid_request" {
		t.Fatal(err)
	}
}

func TestLeavePlatformCallAllowsClearedCancelFunction(t *testing.T) {
	s := &Service{sched: newScheduler(), platformInflight: 1}
	entry := &schedEntry{inflight: 1}
	s.leavePlatformCall(entry, PlatformFailed, "response_limit")
	if s.platformInflight != 0 || entry.inflight != 0 || entry.platformOutcome != PlatformFailed {
		t.Fatalf("call was not accounted for: %+v", entry)
	}
}
