//go:build windows

package inputhost

import (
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
	if message.Command.Action == "logs" {
		call.Anchor = logwindow.AnchorForWindow(s.HWND())
		webviewhost.AllowForegroundTransfer()
	}
	_ = r.commandSend(call)
}
