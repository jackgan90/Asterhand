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
