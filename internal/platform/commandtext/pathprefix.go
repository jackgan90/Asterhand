// Package commandtext provides pure lexical and path-token preprocessing
// primitives shared across sandbox path guarding, workspace command parsing,
// and worker risk evaluation. It owns zero business or security policy.
package commandtext

import (
	"os"
	"regexp"
	"strings"
)

var (
	reWinEnvVar = regexp.MustCompile(`%([A-Za-z_][A-Za-z0-9_]*)%`)
	rePSEnvVar  = regexp.MustCompile(`(?i)\$env:([A-Za-z_][A-Za-z0-9_]*)`)
	reUnixVar   = regexp.MustCompile(`\$\{?([A-Za-z_][A-Za-z0-9_]*)\}?`)
)

var homeEnvPrefixes = []string{"$env:userprofile", "%userprofile%", "$home"}

// ASCIILower returns a copy of s with ASCII uppercase bytes ('A'..'Z') mapped
// to lowercase ('a'..'z'), preserving UTF-8 byte lengths and offsets.
func ASCIILower(s string) string {
	hasUpper := false
	for i := 0; i < len(s); i++ {
		if s[i] >= 'A' && s[i] <= 'Z' {
			hasUpper = true
			break
		}
	}
	if !hasUpper {
		return s
	}
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + ('a' - 'A')
		}
	}
	return string(b)
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func hasASCIIPrefixFold(s, lowerPrefix string) bool {
	if len(s) < len(lowerPrefix) {
		return false
	}
	for i := 0; i < len(lowerPrefix); i++ {
		b := s[i]
		if b >= 'A' && b <= 'Z' {
			b += 'a' - 'A'
		}
		if b != lowerPrefix[i] {
			return false
		}
	}
	return true
}

// HasWindowsDrivePrefix reports whether s starts with an ASCII drive letter
// followed by ":\" or ":/" (for example, "C:\work" or "d:/repo").
func HasWindowsDrivePrefix(s string) bool {
	return len(s) >= 3 && isASCIIAlpha(s[0]) && s[1] == ':' && (s[2] == '\\' || s[2] == '/')
}

// StripFileURIPrefix strips a single leading ASCII case-insensitive "file:///"
// or "file://" prefix from s, trying "file:///" first.
func StripFileURIPrefix(s string) (string, bool) {
	if hasASCIIPrefixFold(s, "file:///") {
		return s[len("file:///"):], true
	}
	if hasASCIIPrefixFold(s, "file://") {
		return s[len("file://"):], true
	}
	return s, false
}

// StripFileURIPrefixExact strips a single leading lowercase "file:///" or
// "file://" prefix from s, trying "file:///" first. Uppercase or mixed-case
// schemes are left intact.
func StripFileURIPrefixExact(s string) (string, bool) {
	if rest, ok := strings.CutPrefix(s, "file:///"); ok {
		return rest, true
	}
	if rest, ok := strings.CutPrefix(s, "file://"); ok {
		return rest, true
	}
	return s, false
}

// StripTildePrefix strips a leading "~/" or "~\" prefix from s.
func StripTildePrefix(s string) (string, bool) {
	if strings.HasPrefix(s, "~/") || strings.HasPrefix(s, `~\`) {
		return s[2:], true
	}
	return "", false
}

// StripHomePrefix strips a leading ASCII case-insensitive "~", "$env:userprofile",
// "%userprofile%", or "$home" immediately followed by "/" or "\", returning the
// remainder after the separator.
func StripHomePrefix(s string) (string, bool) {
	if rest, ok := StripTildePrefix(s); ok {
		return rest, true
	}
	for _, p := range homeEnvPrefixes {
		if len(s) > len(p) && hasASCIIPrefixFold(s, p) && (s[len(p)] == '/' || s[len(p)] == '\\') {
			return s[len(p)+1:], true
		}
	}
	return "", false
}

// ExpandEnvVars expands Windows (%VAR%), PowerShell ($env:VAR), and Unix
// ($VAR / ${VAR}) environment variable references in s using lookup.
func ExpandEnvVars(s string, lookup func(name string) (string, bool)) string {
	if lookup == nil || !strings.ContainsAny(s, "%$") {
		return s
	}
	s = reWinEnvVar.ReplaceAllStringFunc(s, func(m string) string {
		if v, ok := lookup(m[1 : len(m)-1]); ok {
			return v
		}
		return m
	})
	s = rePSEnvVar.ReplaceAllStringFunc(s, func(m string) string {
		if idx := strings.IndexByte(m, ':'); idx >= 0 {
			if v, ok := lookup(m[idx+1:]); ok {
				return v
			}
		}
		return m
	})
	s = reUnixVar.ReplaceAllStringFunc(s, func(m string) string {
		name := strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(m, "$"), "{"), "}")
		if v, ok := lookup(name); ok {
			return v
		}
		return m
	})
	return s
}

// ExpandKnownPathEnvVars expands USERPROFILE/HOME (via os.UserHomeDir) and
// APPDATA/LOCALAPPDATA/PROGRAMDATA (via os.Getenv) references in s.
func ExpandKnownPathEnvVars(s string) string {
	if !strings.ContainsAny(s, "%$") {
		return s
	}
	home, _ := os.UserHomeDir()
	return ExpandEnvVars(s, func(name string) (string, bool) {
		switch strings.ToUpper(name) {
		case "USERPROFILE", "HOME":
			if home != "" {
				return home, true
			}
		case "APPDATA", "LOCALAPPDATA", "PROGRAMDATA":
			if v := os.Getenv(strings.ToUpper(name)); v != "" {
				return v, true
			}
		}
		return "", false
	})
}

// HasDotDotSegment reports whether s contains a ".." path segment after
// normalizing backslashes to forward slashes and trimming outer whitespace.
func HasDotDotSegment(s string) bool {
	norm := strings.ReplaceAll(strings.TrimSpace(s), `\`, `/`)
	for _, seg := range strings.Split(norm, "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

// TrimShellQuotes trims leading and trailing double quotes, single quotes, and
// backticks from s, then trims surrounding whitespace.
func TrimShellQuotes(s string) string {
	return strings.TrimSpace(strings.Trim(s, `"'`+"`"))
}

// SplitAssignmentValue splits a "key=value" token at the first '=' when both
// key and value are non-empty, returning value and true.
func SplitAssignmentValue(tok string) (string, bool) {
	if idx := strings.IndexByte(tok, '='); idx > 0 && idx+1 < len(tok) {
		return tok[idx+1:], true
	}
	return "", false
}

// ExtractFlagArgValue trims shell quotes and whitespace from tok. For flag
// tokens starting with '-', it returns the trimmed value after '=' when the
// flag name before '=' is non-empty (e.g. "--file=path" -> "path"), or "" for
// bare flags. Non-flag tokens are returned trimmed.
func ExtractFlagArgValue(tok string) string {
	clean := TrimShellQuotes(tok)
	if clean == "" {
		return ""
	}
	if strings.HasPrefix(clean, "-") {
		if eq := strings.IndexByte(clean, '='); eq > 1 && eq+1 < len(clean) {
			return TrimShellQuotes(clean[eq+1:])
		}
		return ""
	}
	return clean
}

// TrimTokenEnclosure iteratively strips surrounding whitespace, quotes,
// commas/semicolons, and enclosing or unbalanced (), [], {} delimiters while
// preserving balanced internal brackets such as "file (1).txt".
func TrimTokenEnclosure(tok string) string {
	pairs := [][2]byte{{'(', ')'}, {'[', ']'}, {'{', '}'}}
	for {
		prev := tok
		tok = strings.TrimSpace(strings.Trim(tok, `"'`+"`"+`,;`))
		for _, pair := range pairs {
			tok = stripMatchingOrUnmatched(tok, pair[0], pair[1])
		}
		if tok == prev {
			return tok
		}
	}
}

func stripMatchingOrUnmatched(tok string, open, close byte) string {
	n := len(tok)
	if n == 0 {
		return tok
	}
	if n >= 2 && tok[0] == open && tok[n-1] == close && isOuterEnclosed(tok, open, close) {
		return tok[1 : n-1]
	}
	opens := strings.Count(tok, string(open))
	closes := strings.Count(tok, string(close))
	if tok[0] == open && opens > closes {
		return tok[1:]
	}
	if tok[n-1] == close && closes > opens {
		return tok[:n-1]
	}
	return tok
}

func isOuterEnclosed(tok string, open, close byte) bool {
	depth := 0
	for i := 0; i < len(tok); i++ {
		switch tok[i] {
		case open:
			depth++
		case close:
			depth--
			if depth == 0 && i < len(tok)-1 {
				return false
			}
		}
	}
	return depth == 0
}
