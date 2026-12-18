package conversation

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	maxTitleRunes        = 48
	maxTitleBytes        = 160
	fallbackDisplayWidth = 36
	maxSummaryInputRunes = 500
)

type historyAnchor struct {
	userText  string
	messageID string
	turnID    string
}

type titleSample struct {
	input         TitleInput
	userMessageID string
	turnID        string
}

// Exempted in internal/i18n/guard-rules.json: sanitization rules for CJK/English LLM titles.
var (
	titleStripPrefixes   = []string{"对话标题：", "对话标题:", "标题：", "标题:", "主题：", "主题:", "title:", "topic:"}
	titleWrapPairs       = [][2]string{{"\"", "\""}, {"'", "'"}, {"“", "”"}, {"‘", "’"}, {"「", "」"}, {"『", "』"}, {"《", "》"}, {"【", "】"}, {"**", "**"}, {"`", "`"}}
	titleTrimSuffixRunes = "。.：:；;，,"
)

// TitleInput holds bounded plain-text excerpts from the first turn for background summarization.
type TitleInput struct {
	RoleID        string
	UserText      string
	AssistantText string
}

// FallbackTitle builds a compact, single-line preview title from a user message.
func FallbackTitle(text string) string {
	cleaned := cleanMarkdownLineText(text)
	if cleaned == "" {
		return ""
	}
	return truncateDisplayWidth(cleaned, fallbackDisplayWidth, maxTitleBytes)
}

// SanitizeTitle normalizes a model-generated title into a bounded single-line display string.
func SanitizeTitle(raw string) string {
	line := firstMeaningfulLine(raw)
	if line == "" {
		return ""
	}
	line = stripControlAndCollapse(line)
	for {
		before := line
		lower := strings.ToLower(line)
		for _, prefix := range titleStripPrefixes {
			if strings.HasPrefix(lower, strings.ToLower(prefix)) {
				line = strings.TrimSpace(line[len(prefix):])
				break
			}
		}
		for _, pair := range titleWrapPairs {
			if len(line) > len(pair[0])+len(pair[1]) && strings.HasPrefix(line, pair[0]) && strings.HasSuffix(line, pair[1]) {
				line = strings.TrimSpace(line[len(pair[0]) : len(line)-len(pair[1])])
			}
		}
		line = strings.TrimRight(line, titleTrimSuffixRunes)
		if line == before {
			break
		}
	}
	line = stripControlAndCollapse(line)
	if line == "" || isPunctuationOnly(line) {
		return ""
	}
	return truncateRunesAndBytes(line, maxTitleRunes, maxTitleBytes)
}

func firstMeaningfulLine(raw string) string {
	for _, part := range strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n") {
		trimmed := strings.TrimSpace(part)
		if trimmed == "" || strings.HasPrefix(trimmed, "```") || isPunctuationOnly(trimmed) {
			continue
		}
		return trimmed
	}
	return ""
}

func cleanMarkdownLineText(raw string) string {
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	parts := make([]string, 0, len(lines))
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "```") {
			continue
		}
		trimmed = stripMarkdownPrefix(trimmed)
		trimmed = strings.ReplaceAll(trimmed, "`", "")
		trimmed = strings.ReplaceAll(trimmed, "**", "")
		if trimmed != "" {
			parts = append(parts, trimmed)
		}
	}
	return stripControlAndCollapse(strings.Join(parts, " "))
}

func stripMarkdownPrefix(line string) string {
	for {
		trimmed := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(trimmed, "#"):
			rest := strings.TrimLeft(trimmed, "#")
			if rest != "" && unicode.IsSpace(rune(rest[0])) {
				line = rest
				continue
			}
		case strings.HasPrefix(trimmed, ">"):
			line = trimmed[1:]
			continue
		case len(trimmed) >= 2 && (trimmed[0] == '-' || trimmed[0] == '*' || trimmed[0] == '+') && trimmed[1] == ' ':
			line = trimmed[2:]
			continue
		}
		if dot := strings.IndexByte(trimmed, '.'); dot > 0 && dot <= 3 && dot+1 < len(trimmed) && trimmed[dot+1] == ' ' {
			digits := true
			for i := 0; i < dot; i++ {
				if trimmed[i] < '0' || trimmed[i] > '9' {
					digits = false
					break
				}
			}
			if digits {
				line = trimmed[dot+2:]
				continue
			}
		}
		return trimmed
	}
}

func stripControlAndCollapse(text string) string {
	var b strings.Builder
	b.Grow(len(text))
	for _, r := range text {
		if unicode.IsControl(r) || r == '\uFFFD' {
			b.WriteByte(' ')
			continue
		}
		b.WriteRune(r)
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

func isPunctuationOnly(text string) bool {
	for _, r := range text {
		if !unicode.IsPunct(r) && !unicode.IsSymbol(r) && !unicode.IsSpace(r) {
			return false
		}
	}
	return true
}

func runeDisplayWidth(r rune) int {
	if r < 0x80 {
		return 1
	}
	if unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul) ||
		(r >= 0xFF00 && r <= 0xFFEF) || (r >= 0x3000 && r <= 0x303F) {
		return 2
	}
	return 1
}

func truncateDisplayWidth(text string, maxWidth, maxBytes int) string {
	runes := []rune(text)
	width := 0
	bytes := 0
	cut := 0
	exceeded := false
	for i, r := range runes {
		w := runeDisplayWidth(r)
		rl := utf8.RuneLen(r)
		if width+w > maxWidth || bytes+rl > maxBytes {
			exceeded = true
			break
		}
		width += w
		bytes += rl
		cut = i + 1
	}
	if !exceeded {
		return text
	}
	ellipsisBytes := utf8.RuneLen('…')
	for cut > 0 && (width+1 > maxWidth || bytes+ellipsisBytes > maxBytes) {
		cut--
		width -= runeDisplayWidth(runes[cut])
		bytes -= utf8.RuneLen(runes[cut])
	}
	if cut > 0 && cut < len(runes) && runes[cut-1] < 0x80 && runes[cut] < 0x80 && !unicode.IsSpace(runes[cut]) {
		for space := cut - 1; space > 0 && cut-space <= 8; space-- {
			if unicode.IsSpace(runes[space]) {
				cut = space
				break
			}
		}
	}
	out := strings.TrimSpace(string(runes[:cut]))
	if out == "" && len(runes) > 0 {
		return string(runes[:1])
	}
	return out + "…"
}

func truncateRunesAndBytes(text string, maxRunes, maxBytes int) string {
	runes := []rune(text)
	if len(runes) <= maxRunes && len(text) <= maxBytes {
		return text
	}
	ellipsisBytes := utf8.RuneLen('…')
	limit := min(len(runes), max(1, maxRunes-1))
	bytes := 0
	cut := 0
	for i := 0; i < limit; i++ {
		rl := utf8.RuneLen(runes[i])
		if bytes+rl+ellipsisBytes > maxBytes {
			break
		}
		bytes += rl
		cut = i + 1
	}
	out := strings.TrimSpace(string(runes[:cut]))
	if out == "" {
		return string(runes[:1])
	}
	return out + "…"
}

func clipSummaryText(text string, maxRunes int) string {
	var b strings.Builder
	for _, r := range text {
		if r == '\r' {
			continue
		}
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			b.WriteByte(' ')
			continue
		}
		b.WriteRune(r)
	}
	trimmed := strings.TrimSpace(b.String())
	runes := []rune(trimmed)
	if len(runes) <= maxRunes {
		return trimmed
	}
	return strings.TrimSpace(string(runes[:maxRunes]))
}

func messagePlainText(msg Message) string {
	var b strings.Builder
	for _, block := range msg.Blocks {
		if block.Type != "text" || strings.TrimSpace(block.Text) == "" {
			continue
		}
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(block.Text)
	}
	return strings.TrimSpace(b.String())
}

func firstUserAnchorFromPage(page Page) historyAnchor {
	for _, msg := range page.Messages {
		if msg.Role != "user" {
			continue
		}
		if text := messagePlainText(msg); text != "" {
			return historyAnchor{
				userText:  clipSummaryText(text, maxSummaryInputRunes),
				messageID: msg.ID,
				turnID:    msg.Turn,
			}
		}
	}
	return historyAnchor{}
}

func firstUserTextFromPage(page Page) string {
	return firstUserAnchorFromPage(page).userText
}

func firstVisibleTextFromPage(page Page) string {
	for _, msg := range page.Messages {
		if text := messagePlainText(msg); text != "" {
			return text
		}
	}
	return ""
}

func extractTitleSample(page Page) TitleInput {
	return extractTitleSampleWithMeta(page).input
}

func extractTitleSampleWithMeta(page Page) titleSample {
	if sample := extractTurnMatchedSample(page); sample.input.UserText != "" {
		return sample
	}
	var out titleSample
	for _, msg := range page.Messages {
		text := messagePlainText(msg)
		if text == "" {
			continue
		}
		if msg.Role == "user" {
			if out.input.UserText != "" {
				break
			}
			out.input.UserText = clipSummaryText(text, maxSummaryInputRunes)
			out.userMessageID = msg.ID
			out.turnID = msg.Turn
		} else if msg.Role == "assistant" && out.input.UserText != "" && out.input.AssistantText == "" {
			out.input.AssistantText = clipSummaryText(text, maxSummaryInputRunes)
		}
	}
	return out
}

func extractTurnMatchedSample(page Page) titleSample {
	targetTurn := ""
	var userText, userMessageID string
	for _, msg := range page.Messages {
		if msg.Role != "user" || msg.Turn == "" {
			continue
		}
		if text := messagePlainText(msg); text != "" {
			targetTurn = msg.Turn
			userText = clipSummaryText(text, maxSummaryInputRunes)
			userMessageID = msg.ID
			break
		}
	}
	if targetTurn == "" {
		return titleSample{}
	}
	var assistantText string
	for _, msg := range page.Messages {
		if msg.Turn != targetTurn || msg.Role != "assistant" {
			continue
		}
		if text := messagePlainText(msg); text != "" {
			assistantText = clipSummaryText(text, maxSummaryInputRunes)
		}
	}
	return titleSample{
		input:         TitleInput{UserText: userText, AssistantText: assistantText},
		userMessageID: userMessageID,
		turnID:        targetTurn,
	}
}
