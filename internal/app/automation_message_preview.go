package app

import (
	"unicode/utf8"

	"github.com/jackgan90/Asterhand/internal/automation"
	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/platform/textcodec"
)

// Lists preserve every message identity and the domain cursor. Full bodies
// remain independently readable through messages_get, even for escaped text.
func messagePreview(message conversation.Message) conversation.Message {
	blocks := make([]conversation.Block, 0, len(message.Blocks))
	remaining := 256
	for _, block := range message.Blocks {
		if block.Type != "text" {
			blocks = append(blocks, block)
			continue
		}
		text, end, _ := textFragment(block.Text, 0, remaining)
		remaining -= len(text)
		if end < len(block.Text) {
			if block.ID != "" {
				block.Truncated = true
			} else {
				message.Truncated = true
			}
		}
		block.Text = text
		blocks = append(blocks, block)
	}
	message.Blocks = blocks
	return message
}

func textFragment(text string, offset, limit int) (string, int, error) {
	if offset < 0 || offset > len(text) || offset < len(text) && !utf8.RuneStart(text[offset]) {
		return "", 0, automation.Fail("invalid_cursor", "Text cursor is not a UTF-8 boundary")
	}
	part := textcodec.ClampUTF8String(text[offset:], limit)
	return part, offset + len(part), nil
}
