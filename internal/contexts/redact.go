package contexts

import (
	"regexp"
	"strings"
)

type redactRule struct {
	re          *regexp.Regexp
	replacement string
}

var redactionRules = []redactRule{
	{
		re:          regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?-----END [A-Z0-9 ]*PRIVATE KEY-----`),
		replacement: "[REDACTED:pem_private_key]",
	},
	{
		// Defense-in-depth: also redact truncated or unterminated PEM private key blocks.
		re:          regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*`),
		replacement: "[REDACTED:pem_private_key]",
	},
	{
		re:          regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._~+/=-]{16,}`),
		replacement: "Bearer [REDACTED:bearer_token]",
	},
	{
		re:          regexp.MustCompile(`\bsk-ant-[A-Za-z0-9_-]{16,}\b`),
		replacement: "[REDACTED:anthropic_key]",
	},
	{
		re:          regexp.MustCompile(`\bsk-(?:proj-|svcacct-)?[A-Za-z0-9_-]{20,}\b`),
		replacement: "[REDACTED:openai_key]",
	},
	{
		re:          regexp.MustCompile(`\b(?:ghp|gho|ghu|ghs)_[A-Za-z0-9]{20,}\b`),
		replacement: "[REDACTED:github_token]",
	},
	{
		re:          regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{20,}\b`),
		replacement: "[REDACTED:github_token]",
	},
	{
		re:          regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`),
		replacement: "[REDACTED:aws_access_key]",
	},
}

// RedactText applies deterministic secret redaction and strips illegal XML 1.0
// control characters before XML escaping and budgeting.
func RedactText(s string) string {
	if s == "" {
		return ""
	}
	out := stripIllegalXMLControlChars(s)
	for _, rule := range redactionRules {
		out = rule.re.ReplaceAllString(out, rule.replacement)
	}
	return out
}

func stripIllegalXMLControlChars(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	changed := false
	for _, r := range s {
		if r == 0x09 || r == 0x0A || r == 0x0D || (r >= 0x20 && r <= 0xD7FF) || (r >= 0xE000 && r <= 0xFFFD) || (r >= 0x10000 && r <= 0x10FFFF) {
			b.WriteRune(r)
		} else {
			changed = true
		}
	}
	if !changed {
		return s
	}
	return b.String()
}
