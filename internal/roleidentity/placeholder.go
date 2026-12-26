// Package roleidentity provides pure, zero-dependency helpers for recognizing
// OpenClaw native identity placeholder values shared by configuration validation
// and runtime identity synchronization.
package roleidentity

import "strings"

// Exact normalized placeholder set matching locked OpenClaw 2026.10.7 identity-file.ts.
var openClawIdentityPlaceholders = map[string]bool{
	"not set yet":             true,
	"pick something you like": true,
	"ai? robot? familiar? ghost in the machine? something weirder?": true,
	"how do you come across? sharp? warm? chaotic? calm?":           true,
	"your signature - pick one that feels right":                    true,
	"workspace-relative path, http(s) url, or data uri":             true,
}

// NormalizeOpenClawIdentityValue mirrors OpenClaw 2026.10.7 normalizeIdentityValue.
func NormalizeOpenClawIdentityValue(value string) string {
	v := strings.TrimSpace(value)
	v = strings.Trim(v, "*_` \t\r\n")
	v = strings.TrimSpace(v)
	if strings.HasPrefix(v, "(") && strings.HasSuffix(v, ")") && len(v) >= 2 {
		v = strings.TrimSpace(v[1 : len(v)-1])
	}
	v = strings.ReplaceAll(v, "\u2013", "-")
	v = strings.ReplaceAll(v, "\u2014", "-")
	fields := strings.Fields(v)
	return strings.ToLower(strings.Join(fields, " "))
}

// IsOpenClawIdentityPlaceholder reports whether raw normalizes to an explicit
// OpenClaw 2026.10.7 native placeholder value (matching IDENTITY_PLACEHOLDER_VALUES;
// empty normalization alone is not a placeholder).
func IsOpenClawIdentityPlaceholder(raw string) bool {
	norm := NormalizeOpenClawIdentityValue(raw)
	return norm != "" && openClawIdentityPlaceholders[norm]
}
