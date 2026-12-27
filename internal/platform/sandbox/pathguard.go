package sandbox

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/jackgan90/Asterhand/internal/platform/commandtext"
	"github.com/jackgan90/Asterhand/internal/platform/privatedirs"
	"github.com/jackgan90/Asterhand/internal/platform/winfs"
)

// DefaultProtectedDirs collects symbolic labels and normalized host paths for
// sensitive user credential directories and Asterhand's private home directory.
func DefaultProtectedDirs(homeRoot string, extraHomes ...string) []ProtectedDir {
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
	for _, root := range privatedirs.Common(homeRoot, extraHomes...) {
		add(root.Label, root.Path)
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		for _, name := range privatedirs.HarnessHomes() {
			add("~/"+name, filepath.Join(home, name))
		}
	}
	return out
}

type normProtected struct {
	label string
	norm  string
	lower string
}

func prenormalizeProtected(protected []ProtectedDir) []normProtected {
	out := make([]normProtected, 0, len(protected))
	for _, p := range protected {
		n := normalizeForCompare(winfs.ExpandShortPath(p.Path))
		if n == "" {
			continue
		}
		out = append(out, normProtected{label: p.Label, norm: n, lower: strings.ToLower(n)})
		// Keep scanning for the literal spelling as well as the expanded one.
		if raw := normalizeForCompare(p.Path); raw != n {
			out = append(out, normProtected{label: p.Label, norm: n, lower: strings.ToLower(raw)})
		}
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
	prefixes := grantSpellings(workspaceRoot, tempRoot, wsNorm, tmpNorm)

	for _, sample := range sampleVariants(text) {
		// Check full normalized string for literal/env-expanded prefixes of protected paths,
		// skipping spans that actually point inside allowed workspaceRoot or tempRoot.
		sampleSlash := strings.ToLower(strings.ReplaceAll(sample, `\`, "/"))
		for _, p := range norms {
			if containsProtectedOutsideAllowed(sampleSlash, p, wsNorm, tmpNorm, prefixes) {
				return p.label, true
			}
		}
		// Inspect tokenized path candidates for ~/, short 8.3 names, or symlinks.
		for _, tok := range extractPathTokens(sample, wsNorm, tmpNorm, prefixes) {
			if label, bad := checkTokenCandidate(tok, wsNorm, tmpNorm, workdir, norms); bad {
				return label, true
			}
		}
	}
	return "", false
}

func checkTokenCandidate(tok, wsNorm, tmpNorm, workdir string, protected []normProtected) (string, bool) {
	abs, real, ok := normalizeTokenPath(tok)
	if !ok {
		tok = commandtext.TrimTokenEnclosure(tok)
		if workdir == "" || len(tok) > 4096 || !strings.ContainsAny(tok, `/\`) || strings.Contains(tok, "://") || filepath.IsAbs(tok) {
			return "", false
		}
		abs = filepath.Join(workdir, tok)
		real = ResolveRealishPath(abs)
	}
	return protectedTarget(abs, real, wsNorm, tmpNorm, protected)
}

// An explicitly granted workspace within a node's own home remains usable.
// A broader repository grant cannot override a private root inside the repo.
func protectedTarget(abs, real, wsNorm, tmpNorm string, protected []normProtected) (string, bool) {
	raw, norm := normalizeForCompare(winfs.ExpandShortPath(abs)), normalizeForCompare(real)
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

func grantedChild(candidate, grant, private string) bool {
	return grant != private && withinNormalized(grant, private) && withinNormalized(candidate, grant)
}

func stripTokenPathPrefixes(tok string) string {
	tok = commandtext.TrimTokenEnclosure(tok)
	tok, _ = commandtext.StripFileURIPrefixExact(tok)
	if rest, ok := commandtext.StripTildePrefix(tok); ok {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			tok = filepath.Join(home, rest)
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
	return abs, ResolveRealishPath(abs), true
}

func tokenResolvesWithinAllowed(tok, wsNorm, tmpNorm string) bool {
	_, real, ok := normalizeTokenPath(tok)
	if !ok {
		return false
	}
	norm := normalizeForCompare(real)
	return withinNormalized(norm, wsNorm) || (tmpNorm != "" && withinNormalized(norm, tmpNorm))
}

func looksLikeHostPath(tok string) bool {
	if commandtext.HasWindowsDrivePrefix(tok) {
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
	return commandtext.ExpandKnownPathEnvVars(s)
}

func isTokenDelim(b byte) bool {
	return b == ' ' || b == '\t' || b == '"' || b == '\'' || b == '`' || b == '=' || commandtext.IsStatementBreak(b)
}

// Token boundaries must be measured in the original spelling, especially
// when an unquoted path has spaces after an 8.3 component. Aliases only
// affect tokenization. Grant checks still use the resolved roots.
func grantSpellings(workspace, temp, wsNorm, tmpNorm string) []string {
	prefixes := []string{wsNorm, tmpNorm}
	for i, path := range []string{workspace, temp} {
		raw := normalizeForCompare(path)
		if raw != prefixes[i] && normalizeForCompare(winfs.ExpandShortPath(path)) == prefixes[i] {
			prefixes = append(prefixes, raw)
		}
	}
	return prefixes
}

func unquotedAllowedSpanCandidates(s string, start int, prefixes ...string) ([]string, bool) {
	maxPref := 0
	for _, prefix := range prefixes {
		maxPref = max(maxPref, len(prefix))
	}
	if maxPref == 0 {
		return nil, false
	}
	trimStart := start
	for trimStart < len(s) && (s[trimStart] == '(' || s[trimStart] == '[' || s[trimStart] == '{') {
		trimStart++
	}
	rest := s[trimStart:]
	tail, _ := commandtext.StripFileURIPrefix(rest)
	offset := len(rest) - len(tail)
	headEnd := min(len(tail), maxPref+2)
	headNorm := strings.ReplaceAll(tail[:headEnd], `\`, "/")
	if runtime.GOOS == "windows" {
		headNorm = strings.ToLower(headNorm)
	}
	prefixLen := allowedPrefixMatchLen(headNorm, prefixes)
	if prefixLen == 0 {
		return nil, false
	}
	segEnd := trimStart + offset + prefixLen
	for segEnd < len(s) && !commandtext.IsStatementBreak(s[segEnd]) && s[segEnd] != '"' && s[segEnd] != '\'' && s[segEnd] != '`' && s[segEnd] != '=' {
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

func extractPathTokens(s, wsNorm, tmpNorm string, prefixes []string) []string {
	var tokens []string
	seen := make(map[string]bool)
	addTok := func(tok string) {
		if tok != "" && !seen[tok] {
			seen[tok] = true
			tokens = append(tokens, tok)
		}
	}
	safeQuoteStarts := make(map[int]bool)
	for _, qs := range commandtext.CollectQuotedSpans(s) {
		addTok(qs.Text)
		if tokenResolvesWithinAllowed(qs.Text, wsNorm, tmpNorm) {
			safeQuoteStarts[qs.Start] = true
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
		if cands, ok := unquotedAllowedSpanCandidates(s, start, prefixes...); ok {
			for _, c := range cands {
				addTok(c)
			}
			continue
		}
		addTok(s[start:i])
	}
	return tokens
}

func containsProtectedOutsideAllowed(haystackSlash string, protected normProtected, wsNorm, tmpNorm string, prefixes []string) bool {
	wsNorm, tmpNorm = strings.ToLower(wsNorm), strings.ToLower(tmpNorm)
	needleNorm := protected.lower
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
			span := extractPathSpanAt(haystackSlash, absPos, len(needleNorm), prefixes)
			norm := normalizeForCompare(winfs.ExpandShortPath(span))
			private := strings.ToLower(protected.norm)
			if !grantedChild(norm, wsNorm, private) && !grantedChild(norm, tmpNorm, private) {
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

func allowedPrefixMatchLen(rest string, prefixes []string) int {
	best := 0
	for _, prefix := range prefixes {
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

func extractPathSpanAt(haystackSlash string, absPos, needleLen int, prefixes []string) string {
	rest := haystackSlash[absPos:]
	if q := detectEnclosingQuote(haystackSlash, absPos); q != 0 {
		for i := needleLen; i < len(rest); i++ {
			b := rest[i]
			if b == q || commandtext.IsStatementBreak(b) || (q == '"' && b == '`') {
				return strings.TrimRight(rest[:i], "/")
			}
		}
		return strings.TrimRight(rest, "/")
	}
	start := needleLen
	if n := allowedPrefixMatchLen(rest, prefixes); n > start {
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
	prefixes := grantSpellings(workspaceRoot, tempRoot, wsNorm, tmpNorm)
	seen := map[string]bool{}
	var out []string
	for _, sample := range sampleVariants(text) {
		for _, tok := range extractPathTokens(sample, wsNorm, tmpNorm, prefixes) {
			_, real, ok := normalizeTokenPath(tok)
			if !ok {
				continue
			}
			norm := normalizeForCompare(real)
			if withinNormalized(norm, wsNorm) || (tmpNorm != "" && withinNormalized(norm, tmpNorm)) {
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
