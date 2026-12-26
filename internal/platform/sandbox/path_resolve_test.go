package sandbox

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestPathWithinPOSIXAndWindowsRoots(t *testing.T) {
	type pathCase struct {
		name   string
		child  string
		parent string
		want   bool
	}
	cases := []pathCase{
		{name: "posix_root_contains_child", child: "/tmp", parent: "/", want: true},
		{name: "posix_root_contains_nested", child: "/tmp/a/b", parent: "/", want: true},
		{name: "posix_root_contains_self", child: "/", parent: "/", want: true},
		{name: "posix_root_internal_multi_slash", child: "/tmp///sub/", parent: "/", want: true},
		{name: "posix_child_does_not_contain_root", child: "/", parent: "/tmp", want: false},
		{name: "posix_prefix_boundary", child: "/tmp2", parent: "/tmp", want: false},
		{name: "relative_not_within_posix_root", child: "tmp", parent: "/", want: false},
		{name: "empty_child_rejected", child: "", parent: "/", want: false},
		{name: "empty_parent_rejected", child: "/tmp", parent: "", want: false},
		{name: "empty_both_rejected", child: "", parent: "", want: false},
	}
	if runtime.GOOS != "windows" {
		cases = append(cases,
			pathCase{name: "posix_leading_multi_slash", child: "///tmp///sub/", parent: "///", want: true},
		)
	}
	if runtime.GOOS == "windows" {
		cases = append(cases,
			pathCase{name: "windows_drive_root_contains_child", child: `C:\Work\Sub`, parent: `C:\`, want: true},
			pathCase{name: "windows_drive_root_contains_self", child: `C:\`, parent: `C:\`, want: true},
			pathCase{name: "windows_drive_not_within_posix_root", child: `C:\tmp`, parent: "/", want: false},
			pathCase{name: "windows_unc_not_within_posix_root", child: `\\server\share\dir`, parent: "/", want: false},
			pathCase{name: "windows_unc_same_share_within", child: `\\server\share\sub\file.txt`, parent: `\\server\share`, want: true},
			pathCase{name: "windows_unc_different_share_outside", child: `\\server\other\file.txt`, parent: `\\server\share`, want: false},
			pathCase{name: "windows_unc_prefix_boundary", child: `\\server\share2\file.txt`, parent: `\\server\share`, want: false},
			pathCase{name: "windows_extended_prefix_within", child: `\\?\C:\Work\Sub`, parent: `C:\Work`, want: true},
		)
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := PathWithin(tc.child, tc.parent); got != tc.want {
				t.Fatalf("PathWithin(%q, %q) = %v, want %v (norm child=%q parent=%q)",
					tc.child, tc.parent, got, tc.want, normalizeForCompare(tc.child), normalizeForCompare(tc.parent))
			}
		})
	}
}

func TestPathGuardRootAndEmptyTempBoundaries(t *testing.T) {
	// 1. Protected parent with explicitly granted child workspace: only granted child allowed, sibling denied.
	base := ResolveRealishPath(t.TempDir())
	ws := filepath.Join(base, "granted-ws")
	sibling := filepath.Join(base, "sibling-secret")
	if err := os.MkdirAll(ws, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(sibling, 0700); err != nil {
		t.Fatal(err)
	}
	protected := []ProtectedDir{{Label: "parent_root", Path: base}}
	if _, bad := CheckSensitiveReferencesAt(`cat "`+filepath.Join(ws, "ok.txt")+`"`, ws, "", "", protected); bad {
		t.Fatal("expected granted child workspace inside protected parent to be allowed")
	}
	if _, bad := CheckSensitiveReferencesAt(`cat "`+filepath.Join(sibling, "nope.txt")+`"`, ws, "", "", protected); !bad {
		t.Fatal("expected sibling outside granted child workspace to be denied")
	}

	// 2. Empty tempRoot must normalize to "" (not ".") so no implicit "." grant occurs.
	if got := normalizeForCompare(""); got != "" {
		t.Fatalf("normalizeForCompare(\"\") = %q, want empty", got)
	}
	extFile := filepath.Join(sibling, "ext.txt")
	if got := ExtractExternalPathCandidates(`cat "`+extFile+`"`, ws, ""); len(got) == 0 || normalizeForCompare(got[0]) != normalizeForCompare(extFile) {
		t.Fatalf("expected external candidate %q with empty tempRoot, got %v", extFile, got)
	}

	// 3. POSIX root workspace boundary: ordinary absolute paths belong to "/" while nested protected roots stay blocked.
	if runtime.GOOS != "windows" {
		if !tokenResolvesWithinAllowed("/", normalizeForCompare("/"), "") {
			t.Fatal("expected tokenResolvesWithinAllowed(\"/\", \"/\", \"\") to be true")
		}
		if got := ExtractExternalPathCandidates(`cat "/tmp/my spaced file.txt"`, "/", ""); len(got) != 0 {
			t.Fatalf("expected quoted path inside POSIX root workspace, got external %v", got)
		}
		const unquotedPOSIXExt = "/asterhand-unquoted-ext/sub/file.txt"
		if got := ExtractExternalPathCandidates("cat "+unquotedPOSIXExt, "/asterhand-unquoted-ws", ""); len(got) != 1 || normalizeForCompare(got[0]) != normalizeForCompare(unquotedPOSIXExt) {
			t.Fatalf("expected exact unquoted POSIX external candidate %q, got %v", unquotedPOSIXExt, got)
		}
		if _, bad := CheckSensitiveReferencesAt("cat /etc/shadow", "/", "", "", []ProtectedDir{{Label: "etc", Path: "/etc"}}); !bad {
			t.Fatal("expected nested protected dir under POSIX root workspace to stay blocked")
		}
		return
	}

	// 4. Windows drive root workspace, drive root tempRoot, quoted-path token resolution, and single-normalized protected drive root.
	volRoot := filepath.VolumeName(base) + `\`
	otherVol := `Z:\`
	if volRoot == otherVol {
		otherVol = `Y:\`
	}
	spacedWS := filepath.Join(base, "my spaced ws")
	spacedSibling := filepath.Join(base, "my spaced sibling")
	if err := os.MkdirAll(spacedWS, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(spacedSibling, 0700); err != nil {
		t.Fatal(err)
	}
	volNorm := normalizeForCompare(volRoot)
	otherWS := filepath.Join(otherVol, "repo")
	otherWSNorm := normalizeForCompare(otherWS)
	spacedFile := filepath.Join(spacedWS, "my file.txt")
	spacedSiblingFile := filepath.Join(spacedSibling, "ext file.txt")
	unquotedVolFile := filepath.Join(volRoot, "asterhand-unquoted-ws", "a.txt")
	unquotedOtherFile := filepath.Join(otherVol, "ext-plain", "secret.txt")

	// Direct tokenResolvesWithinAllowed assertions for drive roots (catches any double-normalization of "c:" -> "c:.").
	if !tokenResolvesWithinAllowed(volRoot, volNorm, "") {
		t.Fatalf("expected tokenResolvesWithinAllowed(%q, %q, \"\") = true", volRoot, volNorm)
	}
	if !tokenResolvesWithinAllowed(volRoot, otherWSNorm, volNorm) {
		t.Fatalf("expected tokenResolvesWithinAllowed(%q, %q, %q) = true", volRoot, otherWSNorm, volNorm)
	}
	if !tokenResolvesWithinAllowed(spacedFile, volNorm, "") {
		t.Fatalf("expected tokenResolvesWithinAllowed(%q, %q, \"\") = true", spacedFile, volNorm)
	}
	if !tokenResolvesWithinAllowed(spacedFile, otherWSNorm, volNorm) {
		t.Fatalf("expected tokenResolvesWithinAllowed(%q, %q, %q) = true", spacedFile, otherWSNorm, volNorm)
	}
	if tokenResolvesWithinAllowed(otherVol, volNorm, "") {
		t.Fatalf("expected different drive root %q outside %q", otherVol, volNorm)
	}

	// Unquoted and quoted commands against drive-root workspace and drive-root tempRoot.
	if got := ExtractExternalPathCandidates("Get-Content "+unquotedVolFile, volRoot, ""); len(got) != 0 {
		t.Fatalf("expected unquoted path on drive-root workspace %s not extracted as external, got %v", volRoot, got)
	}
	if got := ExtractExternalPathCandidates("Get-Content "+unquotedVolFile, otherWS, volRoot); len(got) != 0 {
		t.Fatalf("expected unquoted path on drive-root tempRoot %s not extracted as external, got %v", volRoot, got)
	}
	if got := ExtractExternalPathCandidates(`Get-ChildItem "`+volRoot+`"`, volRoot, ""); len(got) != 0 {
		t.Fatalf("expected quoted drive-root path on drive-root workspace not extracted as external, got %v", got)
	}
	if got := ExtractExternalPathCandidates(`Get-ChildItem "`+volRoot+`"`, otherWS, volRoot); len(got) != 0 {
		t.Fatalf("expected quoted drive-root path on drive-root tempRoot not extracted as external, got %v", got)
	}
	if got := ExtractExternalPathCandidates(`Get-Content "`+spacedFile+`"`, spacedWS, ""); len(got) != 0 {
		t.Fatalf("expected quoted spaced path inside spaced workspace not extracted as external, got %v", got)
	}
	if got := ExtractExternalPathCandidates(`Get-Content "`+spacedFile+`"`, otherWS, spacedWS); len(got) != 0 {
		t.Fatalf("expected quoted spaced path inside spaced tempRoot not extracted as external, got %v", got)
	}
	if got := ExtractExternalPathCandidates(`Get-Content "`+spacedFile+`"`, volRoot, ""); len(got) != 0 {
		t.Fatalf("expected quoted spaced path inside drive-root workspace not extracted as external, got %v", got)
	}
	if got := ExtractExternalPathCandidates(`Get-Content "`+spacedFile+`"`, otherWS, volRoot); len(got) != 0 {
		t.Fatalf("expected quoted spaced path inside drive-root tempRoot not extracted as external, got %v", got)
	}
	if got := ExtractExternalPathCandidates("Get-Content "+unquotedOtherFile, volRoot, ""); len(got) != 1 || normalizeForCompare(got[0]) != normalizeForCompare(unquotedOtherFile) {
		t.Fatalf("expected exact unquoted external path %q on other drive, got %v", unquotedOtherFile, got)
	}
	if _, bad := CheckSensitiveReferencesAt(`Get-Content "`+spacedFile+`"`, spacedWS, "", "", protected); bad {
		t.Fatal("expected quoted spaced path inside granted workspace to be allowed")
	}
	if _, bad := CheckSensitiveReferencesAt(`Get-Content "`+spacedSiblingFile+`"`, spacedWS, "", "", protected); !bad {
		t.Fatal("expected quoted spaced path inside sibling protected dir to be denied")
	}

	// Regression: normalizeTokenPath returns raw resolved path (not pre-normalized "c:"),
	// so protectedTarget matching a protected drive root via an alias never double-normalizes "c:" -> "c:.".
	_, realRoot, ok := normalizeTokenPath(volRoot)
	if !ok {
		t.Fatalf("normalizeTokenPath(%q) unexpectedly returned ok=false", volRoot)
	}
	driveProtected := prenormalizeProtected([]ProtectedDir{{Label: "drive_root", Path: volRoot}})
	if label, bad := protectedTarget(filepath.Join(otherVol, "alias"), realRoot, normalizeForCompare(filepath.Join(otherVol, "ws")), "", driveProtected); !bad || label != "drive_root" {
		t.Fatalf("expected alias resolving to protected drive root %s to be blocked, got label=%q bad=%v (realRoot=%q)", volRoot, label, bad, realRoot)
	}
	relFromRoot, rErr := filepath.Rel(volRoot, ws)
	if rErr != nil {
		t.Fatal(rErr)
	}
	if gotDir, wErr := ResolveWorkdir(volRoot, relFromRoot); wErr != nil || !PathWithin(gotDir, volRoot) {
		t.Fatalf("ResolveWorkdir(%q, %q) = %q, %v", volRoot, relFromRoot, gotDir, wErr)
	}
}

func TestFileURIPrefixCaseSensitivityBoundaries(t *testing.T) {
	base := ResolveRealishPath(t.TempDir())
	ws := filepath.Join(base, "ws")
	ext := filepath.Join(base, "ext")
	if err := os.MkdirAll(ws, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(ext, 0o700); err != nil {
		t.Fatal(err)
	}
	extFile := filepath.Join(ext, "note.txt")
	extSlash := filepath.ToSlash(extFile)

	// Lowercase file:/// strips and extracts the external candidate.
	gotLower := ExtractExternalPathCandidates("Write-Output 'file:///"+extSlash+"'", ws, "")
	if len(gotLower) != 1 || normalizeForCompare(gotLower[0]) != normalizeForCompare(extFile) {
		t.Fatalf("expected lowercase file:/// to extract external %q, got %v", extFile, gotLower)
	}

	// Uppercase FILE:/// and mixed-case File:/// stay unstripped by stripTokenPathPrefixes.
	for _, scheme := range []string{"FILE:///", "File:///"} {
		cmd := "Write-Output '" + scheme + extSlash + "'"
		if got := ExtractExternalPathCandidates(cmd, ws, ""); len(got) != 0 {
			t.Fatalf("expected %s URI not to be extracted as external path, got %v", scheme, got)
		}
	}

	// unquotedAllowedSpanCandidates keeps ASCII case-insensitive file:/// handling for allowed roots.
	wsNorm := normalizeForCompare(ws)
	wsSlash := filepath.ToSlash(filepath.Join(ws, "my file.txt"))
	for _, scheme := range []string{"file:///", "FILE:///", "File:///"} {
		sample := scheme + wsSlash
		if cands, ok := unquotedAllowedSpanCandidates(sample, 0, wsNorm, ""); !ok || len(cands) == 0 {
			t.Fatalf("expected unquotedAllowedSpanCandidates(%q) to match allowed workspace", sample)
		}
	}
}
