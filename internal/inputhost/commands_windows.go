//go:build windows

package inputhost

import (
	"os"

	commandswire "github.com/jackgan90/Asterhand/internal/localcommands/wire"
	"github.com/jackgan90/Asterhand/internal/logwindow"
	"github.com/jackgan90/Asterhand/internal/quickinput/hostipc"
	"github.com/jackgan90/Asterhand/internal/webviewhost"
)

func (r *quickInputRole) commandRequest(s *webviewhost.Surface, message BridgeMessage) {
	if message.Command == nil || message.Command.Validate() != nil || !commandswire.ValidID(message.ID) || r.commandSend == nil || r.remoteDraft == nil {
		return
	}
	epoch, _, _ := r.remoteDraft.state()
	call := hostipc.Message{Kind: hostipc.CommandCall, Epoch: epoch, CommandID: message.ID, Command: message.Command}
	switch message.Command.Action {
	case "logs":
		call.Anchor = logwindow.AnchorForWindow(s.HWND())
		webviewhost.AllowForegroundTransfer()
	case "settings":
		// The node owns the independent management host. Pass foreground
		// permission to that parent, which can grant it to the selected HWND.
		if pid := os.Getppid(); pid > 0 {
			webviewhost.User32DLL.NewProc("AllowSetForegroundWindow").Call(uintptr(pid))
		}
	}
	_ = r.commandSend(call)
}
