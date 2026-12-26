package contract

import (
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	cmdBearerPattern   = regexp.MustCompile(`(?i)\bBearer\s+[^\s"';&|]+`)
	cmdKeyValPattern   = regexp.MustCompile(`(?i)([a-z0-9_.-]*(?:token|password|passwd|secret|api[_-]?key|apikey|access[_-]?key|auth)[a-z0-9_.-]*\s*[:=]\s*)("[^"]*"|'[^']*'|[^\s"';&|]+)`)
	cmdFlagArgPattern  = regexp.MustCompile(`(?i)((?:^|[\s"'(\[;|&])--?[a-z0-9_.-]*(?:token|password|passwd|secret|api[_-]?key|apikey|access[_-]?key|auth(?:orization)?)\s+)("[^"]*"|'[^']*'|[^\s"';&|]+)`)
	cmdUserFlagPattern = regexp.MustCompile(`(?i)((?:^|[\s"'(\[;|&])(?:-u|--user)(?:=|\s+))(?:"([^":\r\n]+):[^"]*"|'([^':\r\n]+):[^']*'|([^\s"':;&|]+):[^\s"';&|]+)`)
	cmdURLPassPattern  = regexp.MustCompile(`(?i)([a-z][a-z0-9+.-]*://[^/\s:@]+:)[^@\s/]+@`)
)

func replaceCommandSecrets(text string, re *regexp.Regexp) string {
	matches := re.FindAllStringSubmatchIndex(text, -1)
	if len(matches) == 0 {
		return text
	}
	var b strings.Builder
	b.Grow(len(text))
	last := 0
	for _, m := range matches {
		b.WriteString(text[last:m[0]])
		prefix, val, rest := text[m[2]:m[3]], text[m[4]:m[5]], text[m[5]:]
		if strings.EqualFold(val, "bearer") && len(rest) > 0 && (rest[0] == ' ' || rest[0] == '\t') {
			b.WriteString(text[m[0]:m[1]])
		} else {
			b.WriteString(prefix)
			b.WriteString("[REDACTED]")
		}
		last = m[1]
	}
	b.WriteString(text[last:])
	return b.String()
}

func replaceCommandUserFlag(text string) string {
	matches := cmdUserFlagPattern.FindAllStringSubmatchIndex(text, -1)
	if len(matches) == 0 {
		return text
	}
	var b strings.Builder
	b.Grow(len(text))
	last := 0
	for _, m := range matches {
		b.WriteString(text[last:m[0]])
		user := ""
		for _, pair := range [][2]int{{m[4], m[5]}, {m[6], m[7]}, {m[8], m[9]}} {
			if pair[0] >= 0 && pair[1] >= pair[0] {
				user = text[pair[0]:pair[1]]
				break
			}
		}
		b.WriteString(text[m[2]:m[3]])
		b.WriteString(user)
		b.WriteString(":[REDACTED]")
		last = m[1]
	}
	b.WriteString(text[last:])
	return b.String()
}

func RedactCommandSummary(raw string) string {
	if raw == "" || !utf8.ValidString(raw) {
		return ""
	}
	cleaned := NormalizeSummarySpace(raw, 4096)
	if cleaned == "" {
		return ""
	}
	text := cmdBearerPattern.ReplaceAllString(cleaned, "Bearer [REDACTED]")
	text = replaceCommandSecrets(text, cmdKeyValPattern)
	text = replaceCommandSecrets(text, cmdFlagArgPattern)
	text = replaceCommandUserFlag(text)
	text = cmdURLPassPattern.ReplaceAllString(text, "${1}[REDACTED]@")
	return TruncateSummary(text)
}

func SanitizeSummary(raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	if !utf8.ValidString(raw) {
		return "", Fail("invalid_request")
	}
	cleaned := NormalizeSummarySpace(raw, 0)
	if cleaned == "" {
		return "", nil
	}
	return TruncateSummary(cleaned), nil
}

func NormalizeSummarySpace(raw string, maxBytes int) string {
	capHint := len(raw)
	if maxBytes > 0 && capHint > maxBytes {
		capHint = maxBytes
	}
	var b strings.Builder
	b.Grow(capHint)
	pendingSpace := false
	started := false
	for _, r := range raw {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			if started {
				pendingSpace = true
			}
			continue
		}
		if maxBytes > 0 {
			add := utf8.RuneLen(r)
			if pendingSpace {
				add++
			}
			if b.Len()+add > maxBytes {
				break
			}
		}
		if pendingSpace {
			b.WriteByte(' ')
			pendingSpace = false
		}
		b.WriteRune(r)
		started = true
	}
	return b.String()
}

func TruncateSummary(cleaned string) string {
	if utf8.RuneCountInString(cleaned) <= MaxSummaryRunes && len(cleaned) <= MaxSummaryBytes {
		return cleaned
	}
	const suffix = "…"
	var out strings.Builder
	out.Grow(MaxSummaryBytes)
	runes := 0
	for _, r := range cleaned {
		rl := utf8.RuneLen(r)
		if runes+2 > MaxSummaryRunes || out.Len()+rl+len(suffix) > MaxSummaryBytes {
			out.WriteString(suffix)
			break
		}
		out.WriteRune(r)
		runes++
	}
	return out.String()
}
