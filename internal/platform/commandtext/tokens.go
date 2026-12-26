package commandtext

import "strings"

// QuotedSpan records the interior start offset and text of a quoted segment.
type QuotedSpan struct {
	Start int
	Text  string
}

// ShellToken represents a word or operator separator scanned from shell text.
type ShellToken struct {
	Value     string
	Separator bool
}

// IsStatementBreak reports whether b unconditionally terminates a command
// statement span in raw text scanning.
func IsStatementBreak(b byte) bool {
	return b == '\r' || b == '\n' || b == ';' || b == '&' || b == '|'
}

// IsShellStmtSeparatorAt reports whether s[i] is a shell statement separator,
// treating "&&" and whitespace-delimited "&" as operators while preserving
// interior "&" characters inside names such as "R&D".
func IsShellStmtSeparatorAt(s string, i int) bool {
	if i < 0 || i >= len(s) {
		return false
	}
	switch s[i] {
	case '\r', '\n', ';', '|':
		return true
	case '&':
		prevOp := i == 0 || s[i-1] == ' ' || s[i-1] == '\t' || s[i-1] == '&'
		nextOp := i+1 >= len(s) || s[i+1] == ' ' || s[i+1] == '\t' || s[i+1] == '&'
		return prevOp || nextOp
	default:
		return false
	}
}

// CollectQuotedSpans scans s for single-quoted ('...'), double-quoted ("..."),
// and escaped double-quoted (\"...\" and `"...`") spans bounded by statement
// breaks, returning each span's starting byte offset and unquoted text.
func CollectQuotedSpans(s string) []QuotedSpan {
	var spans []QuotedSpan
	for _, q := range []byte{'"', '\''} {
		for i := 0; i < len(s); i++ {
			if s[i] != q || (q == '"' && i > 0 && (s[i-1] == '\\' || s[i-1] == '`')) {
				continue
			}
			for j := i + 1; j < len(s); j++ {
				if IsStatementBreak(s[j]) {
					i = j
					break
				}
				if s[j] == q {
					spans = append(spans, QuotedSpan{Start: i + 1, Text: s[i+1 : j]})
					i = j
					break
				}
			}
		}
	}
	for i := 1; i < len(s); i++ {
		if s[i] != '"' || (s[i-1] != '\\' && s[i-1] != '`') {
			continue
		}
		esc := s[i-1]
		for j := i + 1; j < len(s); j++ {
			if IsStatementBreak(s[j]) {
				i = j
				break
			}
			if s[j] == '"' && s[j-1] == esc {
				spans = append(spans, QuotedSpan{Start: i + 1, Text: s[i+1 : j-1]})
				i = j
				break
			}
		}
	}
	return spans
}

// ScanLooseTokens tokenizes command on ASCII whitespace and shell operators
// (;, |, &, >, <, (, ), {, }), unescaping ” inside single quotes and \", `",
// "" inside double quotes. Empty quoted strings are preserved as empty tokens.
func ScanLooseTokens(command string) []string {
	var tokens []string
	var cur strings.Builder
	var quote byte
	inTok := false
	flush := func() {
		if inTok {
			tokens = append(tokens, cur.String())
			cur.Reset()
			inTok = false
		}
	}
	for i := 0; i < len(command); i++ {
		b := command[i]
		if quote != 0 {
			if quote == '\'' && b == '\'' && i+1 < len(command) && command[i+1] == '\'' {
				cur.WriteByte('\'')
				i++
				continue
			}
			if quote == '"' && (b == '\\' || b == '`' || b == '"') && i+1 < len(command) && command[i+1] == '"' {
				cur.WriteByte('"')
				i++
				continue
			}
			if b == quote {
				quote = 0
				continue
			}
			cur.WriteByte(b)
			continue
		}
		switch b {
		case '"', '\'':
			quote = b
			inTok = true
		case ' ', '\t', '\r', '\n', ';', '|', '&', '>', '<', '(', ')', '{', '}':
			flush()
		default:
			cur.WriteByte(b)
			inTok = true
		}
	}
	flush()
	return tokens
}

// SplitStatementSegments splits command on unquoted '\r', '\n', ';', and '|'
// while respecting single quotes (including ” escapes) and double quotes,
// returning trimmed non-empty segments.
func SplitStatementSegments(command string) []string {
	var segs []string
	var quote byte
	start := 0
	for i := 0; i < len(command); i++ {
		b := command[i]
		if quote != 0 {
			if quote == '\'' && b == '\'' && i+1 < len(command) && command[i+1] == '\'' {
				i++
				continue
			}
			if b == quote {
				quote = 0
			}
			continue
		}
		switch b {
		case '"', '\'':
			quote = b
		case '\r', '\n', ';', '|':
			if s := strings.TrimSpace(command[start:i]); s != "" {
				segs = append(segs, s)
			}
			start = i + 1
		}
	}
	if s := strings.TrimSpace(command[start:]); s != "" {
		segs = append(segs, s)
	}
	return segs
}

// SplitShellTokens splits cmd into non-empty word tokens and explicit shell
// operator separators (";", "|", "||", "&", "&&", "(", ")"), preserving
// single- or double-quoted strings as part of word tokens.
func SplitShellTokens(cmd string) []ShellToken {
	var out []ShellToken
	var cur strings.Builder
	var quote byte
	flush := func() {
		if cur.Len() > 0 {
			out = append(out, ShellToken{Value: cur.String()})
			cur.Reset()
		}
	}
	for i := 0; i < len(cmd); i++ {
		c := cmd[i]
		if quote != 0 {
			if c == quote {
				quote = 0
				continue
			}
			cur.WriteByte(c)
			continue
		}
		if c == '\'' || c == '"' {
			quote = c
			continue
		}
		switch c {
		case ' ', '\t':
			flush()
		case '\r', '\n', ';':
			flush()
			out = append(out, ShellToken{Value: ";", Separator: true})
		case '|', '&':
			flush()
			sepVal := string(c)
			if i+1 < len(cmd) && cmd[i+1] == c {
				sepVal = string([]byte{c, c})
				i++
			}
			out = append(out, ShellToken{Value: sepVal, Separator: true})
		case '(', ')':
			flush()
			out = append(out, ShellToken{Value: string(c), Separator: true})
		default:
			cur.WriteByte(c)
		}
	}
	flush()
	return out
}

// SplitQuotedArgs splits cmd on ASCII whitespace (' ', '\t', '\r', '\n') while
// preserving single- or double-quoted segments without escape rewriting.
func SplitQuotedArgs(cmd string) []string {
	var out []string
	var cur strings.Builder
	var quote byte
	flush := func() {
		if cur.Len() > 0 {
			out = append(out, cur.String())
			cur.Reset()
		}
	}
	for i := 0; i < len(cmd); i++ {
		c := cmd[i]
		if quote != 0 {
			if c == quote {
				quote = 0
				continue
			}
			cur.WriteByte(c)
			continue
		}
		if c == '\'' || c == '"' {
			quote = c
			continue
		}
		if c == ' ' || c == '\t' || c == '\r' || c == '\n' {
			flush()
			continue
		}
		cur.WriteByte(c)
	}
	flush()
	return out
}
