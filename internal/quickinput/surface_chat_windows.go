//go:build windows

package quickinput

import (
	"context"
	"encoding/binary"
	"fmt"
	"strings"
	"unicode/utf16"

	"github.com/jackgan90/Asterhand/internal/conversation/wire"
	"github.com/jackgan90/Asterhand/internal/quickinput/hostipc"
)

func (s *nativeSurface) chatRequest(message bridgeMessage) {
	if message.Chat == nil || !wire.ValidID(message.ID) || s.chatSend == nil || s.remoteDraft == nil {
		return
	}
	if err := message.Chat.Validate(); err != nil {
		_ = s.postJSON(map[string]any{"kind": "chat_result", "id": message.ID,
			"reply": hostipc.ChatReply{Response: wire.Response{Error: wire.PublicError(err)}}})
		return
	}
	request := *message.Chat
	sendsText := request.Action == "submit" || request.Action == "enqueue"
	send := s.chatSend
	relay := s.remoteDraft
	deliver := func() {
		epoch, sequence, revision := relay.state()
		if sendsText && sequence != request.DraftRevision {
			// A newer coalesced edit won. The original snapshot may still be sent,
			// but it is no longer eligible to clear a restored parent draft.
			revision = 0
		}
		if sendsText {
			sequence = request.DraftRevision
		}
		_ = send(hostipc.Message{Kind: hostipc.ChatCall, ChatID: message.ID, Chat: &request,
			Epoch: epoch, Sequence: sequence, Revision: revision})
	}
	if sendsText {
		if request.DraftRevision != message.Revision {
			return
		}
		relay.submit(request.Text, request.DraftRevision, "chat-"+message.ID, deliver)
	} else {
		deliver()
	}
}

func writeChatClipboard(window uintptr, text string) error {
	if strings.ContainsRune(text, 0) {
		return fmt.Errorf("clipboard text contains NUL")
	}
	units := append(utf16.Encode([]rune(text)), 0)
	raw := make([]byte, len(units)*2)
	for i, u := range units {
		binary.LittleEndian.PutUint16(raw[i*2:], u)
	}
	return writeClipboardItems(context.Background(), window, clipboardItem{format: cfUnicodeText, data: raw})
}
