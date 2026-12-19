package sandbox

import (
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"github.com/jackgan90/Asterhand/internal/platform/privatedirs"
)

// DefaultProtectedDirs collects symbolic labels and normalized host paths for
// sensitive user credential directories and Asterhand's private home directory.
func DefaultProtectedDirs(homeRoot string) []ProtectedDir {
	var out []ProtectedDir
	add := func(label, p string) {
		if strings.TrimSpace(p) == "" {
			return
		}
		abs, err := filepath.Abs(filepath.Clean(p))
		if err != nil {
			return
		}
		out = append(out, ProtectedDir{Label: label, Path: abs})
		if real := ResolveRealishPath(abs); !strings.EqualFold(real, abs) {
			out = append(out, ProtectedDir{Label: label, Path: real})
		}
	}
	for _, root := range privatedirs.Common(homeRoot) {
		add(root.Label, root.Path)
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		for _, name := range privatedirs.HarnessHomes() {
			add("~/"+name, filepath.Join(home, name))
		}
	}
	return out
}

var (
	reWinEnvVar = regexp.MustCompile(`%([A-Za-z_][A-Za-z0-9_]*)%`)
	rePSEnvVar  = regexp.MustCompile(`(?i)\$env:([A-Za-z_][A-Za-z0-9_]*)`)
	reUnixVar   = regexp.MustCompile(`\$\{?([A-Za-z_][A-Za-z0-9_]*)\}?`)
)

type normProtected struct {
	label string
	norm  string
	lower string
}

func prenormalizeProtected(protected []ProtectedDir) []normProtected {
	out := make([]normProtected, 0, len(protected))
	for _, p := range protected {
		n := normalizeForCompare(p.Path)
		if n == "" {
			continue
		}
		out = append(out, normProtected{label: p.Label, norm: n, lower: strings.ToLower(n)})
	}
	return out
}

func sampleVariants(text string) []string {
	expanded := expandKnownPathTokens(text)
	if expanded == text {
		return []string{text}
	}
	return []string{text, expanded}
}

// CheckSensitiveReferences uses the workspace as the default working directory.
func CheckSensitiveReferences(text, workspaceRoot, tempRoot string, protected []ProtectedDir) (string, bool) {
	return CheckSensitiveReferencesAt(text, workspaceRoot, tempRoot, "", protected)
}

// CheckSensitiveReferencesAt resolves literal relative paths against the same
// directory used to launch the command. Keep the workspace grant independent.
func CheckSensitiveReferencesAt(text, workspaceRoot, tempRoot, workdir string, protected []ProtectedDir) (string, bool) {
	if strings.TrimSpace(text) == "" || len(protected) == 0 {
		return "", false
	}
	norms := prenormalizeProtected(protected)
	if len(norms) == 0 {
		return "", false
	}
	wsNorm := normalizeForCompare(ResolveRealishPath(workspaceRoot))
	tmpNorm := normalizeForCompare(ResolveRealishPath(tempRoot))
	workdir = strings.TrimSpace(workdir)
	if !filepath.IsAbs(workdir) {
		workdir = filepath.Join(workspaceRoot, workdir)
	}
	workdir = ResolveRealishPath(workdir)
	if label, bad := protectedTarget(workdir, workdir, wsNorm, tmpNorm, norms); bad {
		return label, true
	}
	wsLower := strings.ToLower(wsNorm)
	tmpLower := strings.ToLower(tmpNorm)

	for _, sample := range sampleVariants(text) {
		// Check full normalized string for literal/env-expanded prefixes of protected paths,
		// skipping spans that actually point inside allowed workspaceRoot or tempRoot.
		sampleSlash := strings.ToLower(strings.ReplaceAll(sample, `\`, "/"))
		for _, p := range norms {
			if containsProtectedOutsideAllowed(sampleSlash, p.lower, wsLower, tmpLower) {
				return p.label, true
			}
		}
		// Inspect tokenized path candidates for ~/, short 8.3 names, or symlinks.
		for _, tok := range extractPathTokens(sample, wsNorm, tmpNorm) {
			if label, bad := checkTokenCandidate(tok, wsNorm, tmpNorm, workdir, norms); bad {
				return label, true
			}
		}
	}
	return "", false
}

func checkTokenCandidate(tok, wsNorm, tmpNorm, workdir string, protected []normProtected) (string, bool) {
	abs, norm, ok := normalizeTokenPath(tok)
	if !ok {
		tok = trimTokenEnclosure(tok)
		if workdir == "" || len(tok) > 4096 || !strings.ContainsAny(tok, `/\`) || strings.Contains(tok, "://") || filepath.IsAbs(tok) {
			return "", false
		}
		abs = filepath.Join(workdir, tok)
		norm = ResolveRealishPath(abs)
	}
	return protectedTarget(abs, norm, wsNorm, tmpNorm, protected)
}

// An explicitly granted workspace within a node's own home remains usable.
// A broader repository grant cannot override a private root inside the repo.
func protectedTarget(abs, real, wsNorm, tmpNorm string, protected []normProtected) (string, bool) {
	raw, norm := normalizeForCompare(abs), normalizeForCompare(real)
	for _, p := range protected {
		if !withinNormalized(norm, p.norm) && !withinNormalized(raw, p.norm) {
			continue
		}
		if grantedChild(norm, wsNorm, p.norm) || grantedChild(norm, tmpNorm, p.norm) {
			continue
		}
		return p.label, true
	}
	return "", false
}

func withinNormalized(candidate, base string) bool {
	return base != "" && (candidate == base || strings.HasPrefix(candidate, base+"/"))
}

func grantedChild(candidate, grant, private string) bool {
	return grant != private && withinNormalized(grant, private) && withinNormalized(candidate, grant)
}

func stripTokenPathPrefixes(tok string) string {
	tok = trimTokenEnclosure(tok)
	tok = strings.TrimPrefix(tok, "file:///")
	tok = strings.TrimPrefix(tok, "file://")
	if strings.HasPrefix(tok, "~/") || strings.HasPrefix(tok, `~\`) {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			tok = filepath.Join(home, tok[2:])
		}
	}
	return tok
}

func normalizeTokenPath(tok string) (string, string, bool) {
	if len(tok) > 4096 {
		return "", "", false
	}
	tok = stripTokenPathPrefixes(tok)
	if tok == "" {
		return "", "", false
	}
	if !looksLikeHostPath(tok) {
		return "", "", false
	}
	abs, err := filepath.Abs(filepath.Clean(tok))
	if err != nil {
		return "", "", false
	}
	return abs, normalizeForCompare(ResolveRealishPath(abs)), true
}

func tokenResolvesWithinAllowed(tok, wsNorm, tmpNorm string) bool {
	_, norm, ok := normalizeTokenPath(tok)
	if !ok {
		return false
	}
	return PathWithin(norm, wsNorm) || (tmpNorm != "" && PathWithin(norm, tmpNorm))
}

func trimTokenEnclosure(tok string) string {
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

func looksLikeHostPath(tok string) bool {
	if len(tok) >= 3 && tok[1] == ':' && (tok[2] == '\\' || tok[2] == '/') {
		return true
	}
	if strings.HasPrefix(tok, `\\`) {
		return true
	}
	if !strings.HasPrefix(tok, "/") {
		return false
	}
	if runtime.GOOS != "windows" || tok == "/" || strings.ContainsAny(tok[1:], `/\`) {
		return true
	}
	if strings.ContainsAny(tok[1:], ":?*") {
		return false
	}
	abs, err := filepath.Abs(filepath.Clean(tok))
	if err != nil {
		return false
	}
	_, statErr := os.Lstat(abs)
	return statErr == nil
}

func expandKnownPathTokens(s string) string {
	if !strings.ContainsAny(s, "%$") {
		return s
	}
	home, _ := os.UserHomeDir()
	lookup := func(name string) (string, bool) {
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

type quotedSpan struct {
	start int
	text  string
}

func collectQuotedSpans(s string) []quotedSpan {
	var spans []quotedSpan
	for _, q := range []byte{'"', '\''} {
		for i := 0; i < len(s); i++ {
			if s[i] != q || (q == '"' && i > 0 && (s[i-1] == '\\' || s[i-1] == '`')) {
				continue
			}
			for j := i + 1; j < len(s); j++ {
				if isStatementBreak(s[j]) {
					i = j
					break
				}
				if s[j] == q {
					spans = append(spans, quotedSpan{start: i + 1, text: s[i+1 : j]})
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
			if isStatementBreak(s[j]) {
				i = j
				break
			}
			if s[j] == '"' && s[j-1] == esc {
				spans = append(spans, quotedSpan{start: i + 1, text: s[i+1 : j-1]})
				i = j
				break
			}
		}
	}
	return spans
}

func isStatementBreak(b byte) bool {
	return b == '\r' || b == '\n' || b == ';' || b == '&' || b == '|'
}

func isTokenDelim(b byte) bool {
	return b == ' ' || b == '\t' || b == '"' || b == '\'' || b == '`' || b == '=' || isStatementBreak(b)
}

func unquotedAllowedSpanCandidates(s string, start int, wsNorm, tmpNorm string) ([]string, bool) {
	maxPref := max(len(wsNorm), len(tmpNorm))
	if maxPref == 0 {
		return nil, false
	}
	trimStart := start
	for trimStart < len(s) && (s[trimStart] == '(' || s[trimStart] == '[' || s[trimStart] == '{') {
		trimStart++
	}
	rest := s[trimStart:]
	offset := 0
	if len(rest) >= 7 {
		if strings.HasPrefix(strings.ToLower(rest[:min(len(rest), 8)]), "file:///") {
			offset = len("file:///")
		} else if strings.HasPrefix(strings.ToLower(rest[:7]), "file://") {
			offset = len("file://")
		}
	}
	tail := rest[offset:]
	headEnd := min(len(tail), maxPref+2)
	headNorm := strings.ReplaceAll(tail[:headEnd], `\`, "/")
	if runtime.GOOS == "windows" {
		headNorm = strings.ToLower(headNorm)
	}
	prefixLen := allowedPrefixMatchLen(headNorm, wsNorm, tmpNorm)
	if prefixLen == 0 {
		return nil, false
	}
	segEnd := trimStart + offset + prefixLen
	for segEnd < len(s) && !isStatementBreak(s[segEnd]) && s[segEnd] != '"' && s[segEnd] != '\'' && s[segEnd] != '`' && s[segEnd] != '=' {
		segEnd++
	}
	var cands []string
	minEnd := trimStart + offset + prefixLen
	for pos := minEnd; pos < segEnd; pos++ {
		switch s[pos] {
		case ' ', '\t', ',', ')', ']', '}':
			cands = append(cands, s[trimStart:pos])
		}
	}
	cands = append(cands, s[trimStart:segEnd])
	return cands, true
}

func extractPathTokens(s, wsNorm, tmpNorm string) []string {
	var tokens []string
	seen := make(map[string]bool)
	addTok := func(tok string) {
		if tok != "" && !seen[tok] {
			seen[tok] = true
			tokens = append(tokens, tok)
		}
	}
	safeQuoteStarts := make(map[int]bool)
	for _, qs := range collectQuotedSpans(s) {
		addTok(qs.text)
		if tokenResolvesWithinAllowed(qs.text, wsNorm, tmpNorm) {
			safeQuoteStarts[qs.start] = true
		}
	}
	for i := 0; i < len(s); {
		for i < len(s) && isTokenDelim(s[i]) {
			i++
		}
		if i >= len(s) {
			break
		}
		start := i
		for i < len(s) && !isTokenDelim(s[i]) {
			i++
		}
		if safeQuoteStarts[start] {
			continue
		}
		if cands, ok := unquotedAllowedSpanCandidates(s, start, wsNorm, tmpNorm); ok {
			for _, c := range cands {
				addTok(c)
			}
			continue
		}
		addTok(s[start:i])
	}
	return tokens
}

func containsProtectedOutsideAllowed(haystackSlash, needleNorm, wsNorm, tmpNorm string) bool {
	idx := 0
	for {
		pos := strings.Index(haystackSlash[idx:], needleNorm)
		if pos < 0 {
			return false
		}
		absPos := idx + pos
		endPos := absPos + len(needleNorm)
		beforeOK := absPos == 0 || !isIdentChar(haystackSlash[absPos-1])
		afterOK := endPos == len(haystackSlash) || haystackSlash[endPos] == '/' || !isIdentChar(haystackSlash[endPos])
		if beforeOK && afterOK {
			span := extractPathSpanAt(haystackSlash, absPos, len(needleNorm), wsNorm, tmpNorm)
			if !grantedChild(normalizeForCompare(span), wsNorm, needleNorm) && !grantedChild(normalizeForCompare(span), tmpNorm, needleNorm) {
				return true
			}
		}
		idx = absPos + 1
	}
}

func detectEnclosingQuote(haystackSlash string, absPos int) byte {
	qPos := absPos
	if strings.HasSuffix(haystackSlash[:qPos], "file:///") {
		qPos -= len("file:///")
	} else if strings.HasSuffix(haystackSlash[:qPos], "file://") {
		qPos -= len("file://")
	}
	if qPos > 0 {
		ch := haystackSlash[qPos-1]
		if ch == '"' || ch == '\'' || ch == '`' {
			return ch
		}
	}
	return 0
}

func allowedPrefixMatchLen(rest, wsNorm, tmpNorm string) int {
	best := 0
	for _, prefix := range []string{wsNorm, tmpNorm} {
		if prefix == "" || len(rest) < len(prefix) || !strings.HasPrefix(rest, prefix) {
			continue
		}
		if len(rest) == len(prefix) {
			if len(prefix) > best {
				best = len(prefix)
			}
			continue
		}
		next := rest[len(prefix)]
		if next == '/' || next == ' ' || next == '\t' || isUnquotedSpanDelimiter(next) {
			if len(prefix) > best {
				best = len(prefix)
			}
		}
	}
	return best
}

func isUnquotedSpanDelimiter(b byte) bool {
	switch b {
	case '"', '\'', '`', '\r', '\n', ';', '&', '|', '=', ',', '(', ')', '[', ']', '{', '}', '\t', ' ':
		return true
	default:
		return false
	}
}

func extractPathSpanAt(haystackSlash string, absPos, needleLen int, wsNorm, tmpNorm string) string {
	rest := haystackSlash[absPos:]
	if q := detectEnclosingQuote(haystackSlash, absPos); q != 0 {
		for i := needleLen; i < len(rest); i++ {
			b := rest[i]
			if b == q || isStatementBreak(b) || (q == '"' && b == '`') {
				return strings.TrimRight(rest[:i], "/")
			}
		}
		return strings.TrimRight(rest, "/")
	}
	start := needleLen
	if n := allowedPrefixMatchLen(rest, wsNorm, tmpNorm); n > start {
		start = n
	}
	for i := start; i < len(rest); i++ {
		if isUnquotedSpanDelimiter(rest[i]) {
			return strings.TrimRight(rest[:i], "/")
		}
	}
	return strings.TrimRight(rest, "/")
}

func isIdentChar(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_' || b == '-' || b == '.'
}

// PathTargetsProtected checks the original and resolved target.
func PathTargetsProtected(candidate, workspaceRoot, tempRoot string, protected []ProtectedDir) (string, bool) {
	wsNorm := normalizeForCompare(ResolveRealishPath(workspaceRoot))
	tmpNorm := normalizeForCompare(ResolveRealishPath(tempRoot))
	return protectedTarget(candidate, ResolveRealishPath(candidate), wsNorm, tmpNorm, prenormalizeProtected(protected))
}

// ExtractExternalPathCandidates extracts resolved host paths from text that fall outside workspaceRoot and tempRoot.
func ExtractExternalPathCandidates(text, workspaceRoot, tempRoot string) []string {
	if strings.TrimSpace(text) == "" {
		return nil
	}
	wsNorm := normalizeForCompare(ResolveRealishPath(workspaceRoot))
	tmpNorm := normalizeForCompare(ResolveRealishPath(tempRoot))
	seen := map[string]bool{}
	var out []string
	for _, sample := range sampleVariants(text) {
		for _, tok := range extractPathTokens(sample, wsNorm, tmpNorm) {
			_, norm, ok := normalizeTokenPath(tok)
			if !ok || PathWithin(norm, wsNorm) || (tmpNorm != "" && PathWithin(norm, tmpNorm)) {
				continue
			}
			resolved := ResolveRealishPath(trimTokenPathTail(tok))
			key := normalizeForCompare(resolved)
			if key == "" || seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, resolved)
		}
	}
	return out
}

func trimTokenPathTail(tok string) string {
	return stripExtendedPrefix(filepath.Clean(stripTokenPathPrefixes(tok)))
}
