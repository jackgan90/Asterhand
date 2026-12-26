//go:build windows

package app

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/model"
	"github.com/jackgan90/Asterhand/internal/operations"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// CLI and MCP use the isolated instance's named pipe and the same local
// principal. The receiving chat runtime has no visual input capability.
func TestChatFilesCLIAndMCPStdio(t *testing.T) {
	a := newNode(t, &fakeExecutor{}).app
	a.Chat.Close()
	rt := &peerImageRuntime{history: make(map[string][]conversation.Message), submissions: make(chan conversation.Submission, 1)}
	a.Chat = conversation.New(a.Config.Get().NodeID, a.Store, rt)
	a.Chat.EnableImages(t.TempDir())
	a.Chat.Start()
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	created, err := a.Chat.Call(ctx, conversation.Request{Action: "create", Operation: model.ID(), Target: a.Chat.Target()})
	if err != nil {
		t.Fatal(err)
	}
	id := created.Conversation.ID
	data := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x61}, wire.FileChunk))
	args := chatFileInput{id, fileChunkInput{Name: "sample.mp4", Size: wire.FileChunk, Data: data, Final: true}}
	var out, diag bytes.Buffer
	cli := []string{"conversations_file_upload", "--home", a.Config.Home, "--input", "-", "--operation-id", operations.NewID(time.Now())}
	if err = automation.RunCLI(ctx, cli, bytes.NewReader(compactResult(args)), &out, &diag, AutomationDefinitions()); err != nil {
		t.Fatal(err, diag.String())
	}
	var uploaded struct{ Data wire.ImageResult }
	if err = json.Unmarshal(out.Bytes(), &uploaded); err != nil || !uploaded.Data.Done || !wire.ValidFileID(uploaded.Data.ID) {
		t.Fatal("CLI upload failed", err)
	}
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestAutomationMCPChild$")
	cmd.Env = append(os.Environ(), "ASTERHAND_AUTOMATION_MCP_CHILD=1", "ASTERHAND_AUTOMATION_TEST_HOME="+a.Config.Home)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	session, err := mcp.NewClient(&mcp.Implementation{Name: "file-transfer", Version: "1"}, nil).Connect(ctx, &mcp.CommandTransport{Command: cmd}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	invoke := func(name string, args map[string]any) *mcp.CallToolResult {
		t.Helper()
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatal(name, err)
		}
		if result.IsError {
			t.Fatal(name, result.Content[0].(*mcp.TextContent).Text)
		}
		return result
	}
	fileID := uploaded.Data.ID
	invoke("conversations_send", map[string]any{"conversation_id": id, "attachment_ids": []string{fileID}})
	select {
	case s := <-rt.submissions:
		if len(s.Files) != 1 || s.Files[0].ID != fileID || len(s.Images) != 0 || s.Text != "" {
			t.Fatal("MCP send failed")
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	result := invoke("conversations_file_read", map[string]any{"conversation_id": id, "transfer": map[string]any{"id": fileID}})
	var received struct{ Data wire.ImageResult }
	if err = json.Unmarshal(compactResult(result.StructuredContent), &received); err != nil || !received.Data.Done || received.Data.Data != data {
		t.Fatal("MCP lost original bytes", err)
	}
	text := result.Content[0].(*mcp.TextContent).Text
	if !strings.Contains(text, fileID) || strings.Contains(text, data[:64]) {
		t.Fatal("MCP text should contain metadata only")
	}
}
