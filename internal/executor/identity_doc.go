package executor

import (
	"errors"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/platform/textcodec"
	"github.com/jackgan90/Asterhand/internal/roleidentity"
	"github.com/jackgan90/Asterhand/internal/workspace"
)

// NameBaselineKind distinguishes uninitialized, native placeholder, literal
// host/backend values, and explicitly absent fields (ADR-AST-023).
type NameBaselineKind string

const (
	NameUninitialized     NameBaselineKind = "uninitialized"
	NameNativePlaceholder NameBaselineKind = "native_placeholder"
	NameLiteral           NameBaselineKind = "literal"
	NameAbsent            NameBaselineKind = "absent"
)

type NameBaseline struct {
	Kind  NameBaselineKind `json:"kind"`
	Value string           `json:"value,omitempty"`
}

type NameTarget struct {
	Kind  NameBaselineKind `json:"kind"` // NameNativePlaceholder | NameLiteral
	Value string           `json:"value,omitempty"`
}

type SourceKind string

const (
	SourceStructured  SourceKind = "structured"
	SourceAbsent      SourceKind = "absent"
	SourceUnparseable SourceKind = "unparseable"
)

type IdentityParseResult struct {
	Kind              SourceKind
	Name              NameBaseline
	Reason            string
	LineIndex         int // index in split lines (-1 if absent)
	ContinuationIndex int // optional 2-line template placeholder line (-1 if none)
	LinePrefix        string
}

var fenceMarkerRe = regexp.MustCompile(`^\s*(?:` + "`" + `{3,}|~{3,})`)

// normalizeOpenClawIdentityLabel mirrors OpenClaw 2026.10.7 normalizeIdentityLabel:
// strip Markdown formatting characters (*, _, `) then trim and lowercase.
func normalizeOpenClawIdentityLabel(label string) string {
	var b strings.Builder
	b.Grow(len(label))
	for _, r := range label {
		if r == '*' || r == '_' || r == '`' {
			continue
		}
		b.WriteRune(r)
	}
	return strings.ToLower(strings.TrimSpace(b.String()))
}

// stripOpenClawIdentityValue mirrors OpenClaw 2026.10.7 value cleanup:
// strip leading/trailing *, _, `, and whitespace.
func stripOpenClawIdentityValue(raw string) string {
	return strings.TrimSpace(strings.TrimFunc(raw, func(r rune) bool {
		return r == '*' || r == '_' || r == '`' || r == ' ' || r == '\t' || r == '\r' || r == '\n' || r == '\v' || r == '\f' || r == '\u00a0' || r == '\u3000'
	}))
}

// parseOpenClawIdentityLine mirrors OpenClaw 2026.10.7 parseIdentityLine:
// trim outer whitespace, strip at most one leading "-" bullet marker, split on
// the first ":", and normalize the label.
func parseOpenClawIdentityLine(line string) (label, rawValue string, ok bool) {
	cleaned := strings.TrimSpace(line)
	if strings.HasPrefix(cleaned, "-") {
		cleaned = strings.TrimSpace(cleaned[1:])
	}
	colon := strings.IndexByte(cleaned, ':')
	if colon < 0 {
		return "", "", false
	}
	return normalizeOpenClawIdentityLabel(cleaned[:colon]), cleaned[colon+1:], true
}

// isTwoLineNativePlaceholder reports whether nextLine is strictly an indented
// OpenClaw native template placeholder continuation (such as
// "  _(pick something you like)_"), never an unrelated field or ordinary text.
func isTwoLineNativePlaceholder(nextLine string) bool {
	if !strings.HasPrefix(nextLine, "  ") && !strings.HasPrefix(nextLine, "\t") {
		return false
	}
	trimmed := strings.TrimSpace(nextLine)
	if trimmed == "" || strings.Contains(trimmed, ":") {
		return false
	}
	if strings.HasPrefix(trimmed, "-") || strings.HasPrefix(trimmed, "#") {
		return false
	}
	return roleidentity.IsOpenClawIdentityPlaceholder(trimmed)
}

// ParseIdentityMarkdown parses IDENTITY.md with strict alignment to locked
// OpenClaw 2026.10.7 parseIdentityMarkdown (M0-7). Any structure that OpenClaw
// could interpret differently from the host (duplicate Name lines in any
// Markdown emphasis form, Name inside fenced code blocks, invalid UTF-8,
// oversized file, or disallowed literal name) is flagged as SourceUnparseable
// so host and runtime can never silently drift.
func ParseIdentityMarkdown(exists bool, raw []byte) IdentityParseResult {
	if !exists {
		return IdentityParseResult{
			Kind:              SourceAbsent,
			Name:              NameBaseline{Kind: NameAbsent},
			LineIndex:         -1,
			ContinuationIndex: -1,
		}
	}
	if len(raw) > workspace.MaxIdentityBytes {
		return IdentityParseResult{Kind: SourceUnparseable, Reason: "file_too_large", LineIndex: -1, ContinuationIndex: -1}
	}
	if !utf8.Valid(raw) {
		return IdentityParseResult{Kind: SourceUnparseable, Reason: "invalid_utf8", LineIndex: -1, ContinuationIndex: -1}
	}

	content := textcodec.TrimUTF8BOM(raw)
	normalized := strings.ReplaceAll(string(content), "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")
	lines := strings.Split(normalized, "\n")

	inFence := false
	fenceChar := byte(0)
	matches := 0
	foundIdx := -1
	foundCont := -1
	foundRawVal := ""

	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if fenceMarkerRe.MatchString(line) {
			ch := trimmed[0]
			if !inFence {
				inFence = true
				fenceChar = ch
			} else if ch == fenceChar {
				inFence = false
				fenceChar = 0
			}
			continue
		}
		label, rawVal, ok := parseOpenClawIdentityLine(line)
		if !ok || label != "name" {
			continue
		}
		if inFence {
			// OpenClaw 2026.10.7 does NOT skip fenced code blocks when scanning Name:.
			// Flagging as unparseable prevents silent host/runtime divergence.
			return IdentityParseResult{Kind: SourceUnparseable, Reason: "code_fence_name_shadow", LineIndex: -1, ContinuationIndex: -1}
		}
		matches++
		if matches > 1 {
			return IdentityParseResult{Kind: SourceUnparseable, Reason: "duplicate_name_field", LineIndex: -1, ContinuationIndex: -1}
		}
		foundIdx = i
		foundRawVal = stripOpenClawIdentityValue(rawVal)

		// Only consume an immediately following indented line when it is an
		// explicitly recognized OpenClaw template placeholder (e.g.
		// "  _(pick something you like)_"). Never treat ordinary indented text
		// or sibling identity fields (like "  Vibe: calm") as Name continuations.
		if foundRawVal == "" && i+1 < len(lines) && isTwoLineNativePlaceholder(lines[i+1]) {
			foundCont = i + 1
		}
	}

	if matches == 0 {
		return IdentityParseResult{
			Kind:              SourceStructured,
			Name:              NameBaseline{Kind: NameAbsent},
			LineIndex:         -1,
			ContinuationIndex: -1,
		}
	}

	if foundRawVal == "" || roleidentity.IsOpenClawIdentityPlaceholder(foundRawVal) {
		return IdentityParseResult{
			Kind:              SourceStructured,
			Name:              NameBaseline{Kind: NameNativePlaceholder},
			LineIndex:         foundIdx,
			ContinuationIndex: foundCont,
		}
	}

	// Validate the exact stripped value that OpenClaw 2026.10.7 reads.
	clean, err := config.ValidateRoleName(foundRawVal)
	if err != nil {
		return IdentityParseResult{
			Kind:              SourceUnparseable,
			Reason:            "invalid_name_value",
			LineIndex:         foundIdx,
			ContinuationIndex: foundCont,
		}
	}

	return IdentityParseResult{
		Kind:              SourceStructured,
		Name:              NameBaseline{Kind: NameLiteral, Value: clean},
		LineIndex:         foundIdx,
		ContinuationIndex: foundCont,
	}
}

const defaultIdentityTemplate = `# IDENTITY.md - Who Am I?

- **Name:**
  _(pick something you like)_
- **Creature:**
  _(AI? robot? familiar? ghost in the machine? something weirder?)_
- **Vibe:**
  _(how do you come across? sharp? warm? chaotic? calm?)_
- **Emoji:**
  _(your signature — pick one that feels right)_
`

type rawLineSpan struct {
	start int // byte offset of line content start in body
	end   int // byte offset of line content end (excluding eol)
	eol   string
	text  string
}

func splitRawLineSpans(body []byte) []rawLineSpan {
	var spans []rawLineSpan
	s := string(body)
	i := 0
	for i <= len(s) {
		start := i
		for i < len(s) && s[i] != '\n' && s[i] != '\r' {
			i++
		}
		end := i
		eol := ""
		if i < len(s) {
			if s[i] == '\r' && i+1 < len(s) && s[i+1] == '\n' {
				eol = "\r\n"
				i += 2
			} else if s[i] == '\r' {
				eol = "\r"
				i++
			} else {
				eol = "\n"
				i++
			}
			spans = append(spans, rawLineSpan{start: start, end: end, eol: eol, text: s[start:end]})
			if i == len(s) {
				spans = append(spans, rawLineSpan{start: i, end: i, eol: "", text: ""})
				break
			}
		} else {
			spans = append(spans, rawLineSpan{start: start, end: end, eol: "", text: s[start:end]})
			break
		}
	}
	return spans
}

// RewriteIdentityName updates ONLY the Name field of IDENTITY.md while
// preserving BOM, mixed CRLF/LF line endings, and all unrelated bytes intact.
// Before returning, it performs a mandatory ParseIdentityMarkdown round-trip
// check to guarantee OpenClaw 2026.10.7 reads the exact intended target.
func RewriteIdentityName(exists bool, current []byte, target NameTarget) ([]byte, error) {
	var want NameBaseline
	switch target.Kind {
	case NameNativePlaceholder:
		want = NameBaseline{Kind: NameNativePlaceholder}
	case NameLiteral:
		clean, err := config.ValidateRoleName(target.Value)
		if err != nil {
			return nil, err
		}
		target.Value = clean
		want = NameBaseline{Kind: NameLiteral, Value: clean}
	default:
		return nil, errors.New("invalid identity name target")
	}

	if !exists {
		var body string
		if target.Kind == NameNativePlaceholder {
			body = defaultIdentityTemplate
		} else {
			body = strings.Replace(defaultIdentityTemplate, "- **Name:**\n  _(pick something you like)_", "- **Name:** "+target.Value, 1)
		}
		out := []byte(body)
		if err := verifyIdentityRoundTrip(out, want); err != nil {
			return nil, err
		}
		return out, nil
	}

	parsed := ParseIdentityMarkdown(true, current)
	if parsed.Kind == SourceUnparseable {
		return nil, errors.New("cannot rewrite unparseable IDENTITY.md: " + parsed.Reason)
	}

	rawBody := textcodec.TrimUTF8BOM(current)
	hasBOM := len(rawBody) != len(current)
	spans := splitRawLineSpans(rawBody)

	var outBody []byte
	if parsed.LineIndex >= 0 && parsed.LineIndex < len(spans) {
		endIdx := parsed.LineIndex
		if parsed.ContinuationIndex == parsed.LineIndex+1 && parsed.ContinuationIndex < len(spans) {
			endIdx = parsed.ContinuationIndex
		}
		lineEOL := spans[parsed.LineIndex].eol
		if lineEOL == "" {
			lineEOL = "\n"
		}
		var repl string
		if target.Kind == NameNativePlaceholder {
			repl = "- **Name:**" + lineEOL + "  _(pick something you like)_"
		} else if strings.HasPrefix(strings.TrimSpace(spans[parsed.LineIndex].text), "- **Name:**") {
			repl = "- **Name:** " + target.Value
		} else if strings.HasPrefix(strings.TrimSpace(spans[parsed.LineIndex].text), "- Name:") {
			repl = "- Name: " + target.Value
		} else {
			repl = "- **Name:** " + target.Value
		}
		startByte := spans[parsed.LineIndex].start
		endByte := spans[endIdx].end
		outBody = make([]byte, 0, len(rawBody)-endByte+startByte+len(repl))
		outBody = append(outBody, rawBody[:startByte]...)
		outBody = append(outBody, repl...)
		outBody = append(outBody, rawBody[endByte:]...)
	} else {
		// Name line was absent: insert right after leading "# ..." heading if present,
		// adopting that adjacent line's EOL while keeping all other lines bit-for-bit intact.
		insertIdx := 0
		insertEOL := "\n"
		for i, sp := range spans {
			if strings.HasPrefix(strings.TrimSpace(sp.text), "#") {
				if sp.eol != "" {
					insertEOL = sp.eol
				}
				insertIdx = i + 1
				if insertIdx < len(spans) && strings.TrimSpace(spans[insertIdx].text) == "" && spans[insertIdx].eol != "" {
					insertIdx++
				}
				break
			}
		}
		var repl string
		if target.Kind == NameNativePlaceholder {
			repl = "- **Name:**" + insertEOL + "  _(pick something you like)_"
		} else {
			repl = "- **Name:** " + target.Value
		}
		if len(rawBody) == 0 {
			outBody = []byte(repl + insertEOL)
		} else if insertIdx >= len(spans) {
			prefix := rawBody
			if len(prefix) > 0 && prefix[len(prefix)-1] != '\n' && prefix[len(prefix)-1] != '\r' {
				outBody = append(append([]byte{}, prefix...), insertEOL...)
			} else {
				outBody = append([]byte{}, prefix...)
			}
			outBody = append(outBody, repl+insertEOL...)
		} else {
			at := spans[insertIdx].start
			outBody = make([]byte, 0, len(rawBody)+len(repl)+len(insertEOL))
			outBody = append(outBody, rawBody[:at]...)
			outBody = append(outBody, repl+insertEOL...)
			outBody = append(outBody, rawBody[at:]...)
		}
	}

	out := outBody
	if hasBOM {
		out = append(append(make([]byte, 0, 3+len(outBody)), current[:3]...), outBody...)
	}
	if err := verifyIdentityRoundTrip(out, want); err != nil {
		return nil, err
	}
	return out, nil
}

func verifyIdentityRoundTrip(candidate []byte, want NameBaseline) error {
	check := ParseIdentityMarkdown(true, candidate)
	if check.Kind != SourceStructured || check.Name != want {
		return errors.New("identity markdown round-trip verification failed")
	}
	return nil
}
