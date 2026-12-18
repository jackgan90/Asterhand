package executor

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/jackgan90/Asterhand/internal/config"
	"github.com/jackgan90/Asterhand/internal/conversation"
	"github.com/jackgan90/Asterhand/internal/store"
)

func TestParseAndRewriteIdentityMarkdownOpenClawAlignment(t *testing.T) {
	// 1. Standard 2-line template placeholder
	twoLine := "# IDENTITY.md\n\n- **Name:**\n  _(pick something you like)_\n- **Vibe:** calm\n"
	p := ParseIdentityMarkdown(true, []byte(twoLine))
	if p.Kind != SourceStructured || p.Name.Kind != NameNativePlaceholder {
		t.Fatalf("2-line placeholder parsed unexpectedly: %+v", p)
	}

	// 2. Single-line placeholder (- Name: not set yet)
	p = ParseIdentityMarkdown(true, []byte("- Name: not set yet\n"))
	if p.Kind != SourceStructured || p.Name.Kind != NameNativePlaceholder {
		t.Fatalf("not-set-yet placeholder failed: %+v", p)
	}

	// 3. Literal names (bullet, bold, bare)
	for _, src := range []string{
		"- Name: Alice\n",
		"- **Name:** Alice\n",
		"Name: Alice\n",
	} {
		p = ParseIdentityMarkdown(true, []byte(src))
		if p.Kind != SourceStructured || p.Name.Kind != NameLiteral || p.Name.Value != "Alice" {
			t.Fatalf("literal parse failed for %q: %+v", src, p)
		}
	}

	// 4. Fenced code block Name shadow -> MUST be unparseable (M0-7 alignment)
	codeShadow := "# IDENTITY.md\n- **Name:** Alice\n```md\n- Name: Evil\n```\n"
	p = ParseIdentityMarkdown(true, []byte(codeShadow))
	if p.Kind != SourceUnparseable || p.Reason != "code_fence_name_shadow" {
		t.Fatalf("code fence shadow must be unparseable: %+v", p)
	}

	// 5. Duplicate Name lines -> MUST be unparseable
	dup := "# IDENTITY.md\n- **Name:** Alice\n- Name: Bob\n"
	p = ParseIdentityMarkdown(true, []byte(dup))
	if p.Kind != SourceUnparseable || p.Reason != "duplicate_name_field" {
		t.Fatalf("duplicate Name must be unparseable: %+v", p)
	}

	// 6. Invalid UTF-8 -> MUST be unparseable
	p = ParseIdentityMarkdown(true, []byte{0xff, 0xfe, 'A'})
	if p.Kind != SourceUnparseable || p.Reason != "invalid_utf8" {
		t.Fatalf("invalid utf8 must be unparseable: %+v", p)
	}

	// 7. Rewrite preserves UTF-8 BOM, CRLF, and other sections + round-trips cleanly
	bomCRLF := "\xEF\xBB\xBF# IDENTITY.md\r\n\r\n- **Name:**\r\n  _(pick something you like)_\r\n- **Vibe:** sharp\r\n"
	out, err := RewriteIdentityName(true, []byte(bomCRLF), NameTarget{Kind: NameLiteral, Value: "英语教练"})
	if err != nil {
		t.Fatalf("RewriteIdentityName literal failed: %v", err)
	}
	if !strings.HasPrefix(string(out), "\xEF\xBB\xBF") || !strings.Contains(string(out), "\r\n") || !strings.Contains(string(out), "- **Vibe:** sharp") {
		t.Fatalf("BOM/CRLF/sections not preserved: %q", string(out))
	}
	if check := ParseIdentityMarkdown(true, out); check.Kind != SourceStructured || check.Name.Value != "英语教练" {
		t.Fatalf("round-trip check failed: %+v", check)
	}

	// 8. Rewrite back to native_placeholder restores 2-line template placeholder
	restored, err := RewriteIdentityName(true, out, NameTarget{Kind: NameNativePlaceholder})
	if err != nil {
		t.Fatalf("RewriteIdentityName placeholder failed: %v", err)
	}
	if check := ParseIdentityMarkdown(true, restored); check.Kind != SourceStructured || check.Name.Kind != NameNativePlaceholder {
		t.Fatalf("placeholder restore failed: %+v", check)
	}

	// 9. R3-P0-1: Non-placeholder indented lines after empty Name MUST NOT be consumed or deleted on rewrite!
	nonPlaceholderAfterEmpty := "# IDENTITY.md\n\n- **Name:**\n  Vibe: calm\n- **Emoji:** 🦊\n- **Creature:** owl\n\nOrdinary paragraph note.\n"
	p = ParseIdentityMarkdown(true, []byte(nonPlaceholderAfterEmpty))
	if p.Kind != SourceStructured || p.Name.Kind != NameNativePlaceholder || p.ContinuationIndex != -1 {
		t.Fatalf("R3-P0-1: empty Name followed by indented Vibe must stay native_placeholder without continuation: %+v", p)
	}
	rewritten, err := RewriteIdentityName(true, []byte(nonPlaceholderAfterEmpty), NameTarget{Kind: NameLiteral, Value: "Ada"})
	if err != nil {
		t.Fatalf("R3-P0-1 rewrite literal failed: %v", err)
	}
	for _, keep := range []string{"  Vibe: calm\n", "- **Emoji:** 🦊\n", "- **Creature:** owl\n", "Ordinary paragraph note.\n"} {
		if !strings.Contains(string(rewritten), keep) {
			t.Fatalf("R3-P0-1 rewrite lost non-Name content %q in:\n%s", keep, string(rewritten))
		}
	}
	backToPlaceholder, err := RewriteIdentityName(true, rewritten, NameTarget{Kind: NameNativePlaceholder})
	if err != nil {
		t.Fatalf("R3-P0-1 rewrite placeholder failed: %v", err)
	}
	for _, keep := range []string{"  Vibe: calm\n", "- **Emoji:** 🦊\n", "- **Creature:** owl\n", "Ordinary paragraph note.\n"} {
		if !strings.Contains(string(backToPlaceholder), keep) {
			t.Fatalf("R3-P0-1 placeholder rewrite lost non-Name content %q in:\n%s", keep, string(backToPlaceholder))
		}
	}
	indentedWord := "# IDENTITY.md\n- **Name:**\n  Mira\n- **Vibe:** bright\n"
	p = ParseIdentityMarkdown(true, []byte(indentedWord))
	if p.Kind != SourceStructured || p.Name.Kind != NameNativePlaceholder || p.ContinuationIndex != -1 {
		t.Fatalf("R3-P0-1: empty Name followed by indented plain text must match OpenClaw (no name, no continuation): %+v", p)
	}
	rewrittenWord, err := RewriteIdentityName(true, []byte(indentedWord), NameTarget{Kind: NameLiteral, Value: "Ada"})
	if err != nil || !strings.Contains(string(rewrittenWord), "  Mira\n") || !strings.Contains(string(rewrittenWord), "- **Vibe:** bright\n") {
		t.Fatalf("R3-P0-1 indented plain text was unexpectedly lost: %q (%v)", string(rewrittenWord), err)
	}

	// 10. R3-P1-1: OpenClaw label normalization parity (*, _, `) for single and duplicate Name lines.
	for _, tc := range []struct {
		src  string
		want string
	}{
		{"- _Name_: Mira\n", "Mira"},
		{"- *Name*: Mira\n", "Mira"},
		{"- __Name:__ Alice\n", "Alice"},
		{"- `Name`: Ada\n", "Ada"},
		{"- **_Name_:** *Nova*\n", "Nova"},
	} {
		p = ParseIdentityMarkdown(true, []byte(tc.src))
		if p.Kind != SourceStructured || p.Name.Kind != NameLiteral || p.Name.Value != tc.want {
			t.Fatalf("R3-P1-1 OpenClaw parity failed for %q: got %+v, want %q", tc.src, p, tc.want)
		}
	}
	for _, dupSrc := range []string{
		"# IDENTITY.md\n- **Name:** Ada\n- *Name*: Mira\n",
		"# IDENTITY.md\n- **Name:** Ada\n- __Name:__ Alice\n",
		"# IDENTITY.md\n- **Name:** Ada\n- _Name_: Nova\n",
	} {
		p = ParseIdentityMarkdown(true, []byte(dupSrc))
		if p.Kind != SourceUnparseable || p.Reason != "duplicate_name_field" {
			t.Fatalf("R3-P1-1 mixed duplicate Name must be unparseable for %q: got %+v", dupSrc, p)
		}
	}

	// 11. R4-P3-3: Markdown horizontal rule (***) after empty Name MUST NOT be consumed/deleted,
	// and literal "()" matches OpenClaw 2026.10.7 parseIdentityMarkdown ("()").
	hrDoc := "# IDENTITY.md\n- **Name:**\n  ***\n- **Vibe:** calm\n"
	p = ParseIdentityMarkdown(true, []byte(hrDoc))
	if p.Kind != SourceStructured || p.Name.Kind != NameNativePlaceholder || p.ContinuationIndex != -1 {
		t.Fatalf("R4-P3-3: empty Name followed by *** must not consume *** as continuation: %+v", p)
	}
	hrRewritten, err := RewriteIdentityName(true, []byte(hrDoc), NameTarget{Kind: NameLiteral, Value: "Ada"})
	if err != nil || !strings.Contains(string(hrRewritten), "  ***\n") || !strings.Contains(string(hrRewritten), "- **Vibe:** calm\n") {
		t.Fatalf("R4-P3-3: rewrite deleted *** horizontal rule: %q (%v)", string(hrRewritten), err)
	}
	parensDoc := "# IDENTITY.md\n- **Name:** ()\n"
	p = ParseIdentityMarkdown(true, []byte(parensDoc))
	if p.Kind != SourceStructured || p.Name.Kind != NameLiteral || p.Name.Value != "()" {
		t.Fatalf("R4-P3-3: Name: () must match OpenClaw 2026.10.7 literal '()', got %+v", p)
	}

	// 12. R5-P3-1: Mixed CRLF + LF file keeps every unrelated byte and line ending bit-for-bit identical!
	mixedEOL := "# IDENTITY.md\r\n- **Name:** Mira\r\n- **Vibe:** calm\n- **Emoji:** ✨\n"
	mixedOut, err := RewriteIdentityName(true, []byte(mixedEOL), NameTarget{Kind: NameLiteral, Value: "Ada"})
	wantMixed := "# IDENTITY.md\r\n- **Name:** Ada\r\n- **Vibe:** calm\n- **Emoji:** ✨\n"
	if err != nil || string(mixedOut) != wantMixed {
		t.Fatalf("R5-P3-1: mixed CRLF/LF rewrite altered unrelated line endings:\ngot:  %q\nwant: %q\nerr:  %v", string(mixedOut), wantMixed, err)
	}
}

func TestRoleMetadataAntiDriftStateMachine(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("workspace identity host methods require Windows handle safety")
	}
	home := t.TempDir()
	mgr, err := config.Open(home)
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(filepath.Join(home, "asterhand.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// Disable tools on default role to verify host-only IDENTITY.md sync STILL works!
	c := mgr.Get()
	c.Roles[0].Tools.Enabled = false
	c.Roles = append(c.Roles, config.RoleConfig{
		ID:       "r_0123456789abcdef",
		Name:     "英语老师",
		Revision: "rev-en-1",
		Tools:    config.RoleToolPolicy{Enabled: false, Revision: "pol-en"},
	})
	if err := mgr.Save(c); err != nil {
		t.Fatal(err)
	}

	rt := NewConversationRuntime(mgr)
	defer rt.Close()
	busy := false
	hostUpdates := 0
	coord := NewRoleMetadataCoordinator(mgr, db, NewOpenClawMetadataAdapter(rt), func(string) bool { return busy }, func(string) { hostUpdates++ })

	ctx := context.Background()
	rtRoot := filepath.Join(home, "conversations", "runtime-"+chatBindingID())
	defIDPath := filepath.Join(RoleWorkspaceDir(rtRoot, config.DefaultRoleID), "IDENTITY.md")
	enIDPath := filepath.Join(RoleWorkspaceDir(rtRoot, "r_0123456789abcdef"), "IDENTITY.md")

	// Case A: Fresh default role with NameDefault=true and missing IDENTITY.md -> in_sync (native_placeholder), no file created!
	rec, err := coord.ReconcileRoleMetadata(ctx, ReconcileRequest{RoleID: config.DefaultRoleID, Op: ReconcileAuto})
	if err != nil || rec.Status != SyncInSync || rec.SyncedBase.Kind != NameNativePlaceholder {
		t.Fatalf("default fresh sync unexpected: %+v %v", rec, err)
	}
	if _, statErr := os.Stat(defIDPath); !os.IsNotExist(statErr) {
		t.Fatal("default NameDefault=true must not write IDENTITY.md on initial reconcile")
	}

	// Case B: Brand-new non-default role initialization writes literal IDENTITY.md even with Tools.Enabled=false!
	recEn, err := coord.ReconcileRoleMetadata(ctx, ReconcileRequest{RoleID: "r_0123456789abcdef", Op: ReconcileAuto, InitNewRole: true})
	if err != nil || recEn.Status != SyncInSync || recEn.SyncedBase.Kind != NameLiteral || recEn.SyncedBase.Value != "英语老师" {
		t.Fatalf("new role init sync failed: %+v %v", recEn, err)
	}
	rawEn, err := os.ReadFile(enIDPath)
	if err != nil || !strings.Contains(string(rawEn), "英语老师") {
		t.Fatalf("new role IDENTITY.md not written: %q (%v)", string(rawEn), err)
	}

	// Case C: Chat/backend modifies default IDENTITY.md to "小助手" -> backend_changed!
	if err := os.MkdirAll(filepath.Dir(defIDPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(defIDPath, []byte("# IDENTITY.md\n- **Name:** 小助手\n"), 0600); err != nil {
		t.Fatal(err)
	}
	rec, err = coord.ReconcileRoleMetadata(ctx, ReconcileRequest{RoleID: config.DefaultRoleID, Op: ReconcileAuto})
	if err != nil || rec.Status != SyncBackendChanged || rec.ObservedBackend.Value != "小助手" || !coord.IsNameDriftUnresolved(config.DefaultRoleID) {
		t.Fatalf("expected backend_changed for default: %+v %v", rec, err)
	}

	// Case D: keep_host on NameDefault=true restores native_placeholder AND preserves NameDefault=true!
	defRole := mgr.Get().DefaultRole()
	// Verify TOCTOU: wrong source hash must be rejected.
	if _, err := coord.ReconcileRoleMetadata(ctx, ReconcileRequest{
		RoleID: config.DefaultRoleID, Op: ReconcileKeepHost,
		ExpectedRoleRevision: defRole.Revision, ExpectedSourceHash: "stale-hash", ExpectedSyncRevision: rec.SyncRevision,
	}); conversation.PublicError(err).Code != "revision_conflict" {
		t.Fatalf("expected revision_conflict on stale hash, got %v", err)
	}
	rec, err = coord.ReconcileRoleMetadata(ctx, ReconcileRequest{
		RoleID: config.DefaultRoleID, Op: ReconcileKeepHost,
		ExpectedRoleRevision: defRole.Revision, ExpectedSourceHash: rec.ObservedSourceHash, ExpectedSyncRevision: rec.SyncRevision,
	})
	if err != nil || rec.Status != SyncInSync || rec.SyncedBase.Kind != NameNativePlaceholder || !mgr.Get().DefaultRole().NameDefault {
		t.Fatalf("keep_host on NameDefault=true failed: rec=%+v role=%+v err=%v", rec, mgr.Get().DefaultRole(), err)
	}

	// Case E: Backend edits role B -> backend_changed -> human adopt_backend updates host config & sets NameDefault=false!
	if err := os.WriteFile(enIDPath, []byte("# IDENTITY.md\n- **Name:** 口语陪练\n"), 0600); err != nil {
		t.Fatal(err)
	}
	recEn, err = coord.ReconcileRoleMetadata(ctx, ReconcileRequest{RoleID: "r_0123456789abcdef", Op: ReconcileAuto})
	if err != nil || recEn.Status != SyncBackendChanged || recEn.ObservedBackend.Value != "口语陪练" {
		t.Fatalf("expected backend_changed on role B: %+v %v", recEn, err)
	}
	roleB, _ := mgr.Get().Role("r_0123456789abcdef")
	recEn, err = coord.ReconcileRoleMetadata(ctx, ReconcileRequest{
		RoleID: "r_0123456789abcdef", Op: ReconcileAdoptBackend,
		ExpectedRoleRevision: roleB.Revision, ExpectedSourceHash: recEn.ObservedSourceHash, ExpectedSyncRevision: recEn.SyncRevision,
	})
	if err != nil || recEn.Status != SyncInSync || hostUpdates != 1 {
		t.Fatalf("adopt_backend failed: rec=%+v updates=%d err=%v", recEn, hostUpdates, err)
	}
	roleB, _ = mgr.Get().Role("r_0123456789abcdef")
	if roleB.Name != "口语陪练" || roleB.NameDefault {
		t.Fatalf("host config not updated on adopt_backend: %+v", roleB)
	}

	// Case F: Host renames while role is busy -> host_ahead + PendingWrite=true; once idle -> auto_reconcile pushes!
	busy = true
	if _, err := mgr.Update(func(cur config.Config) (config.Config, error) {
		cur.Roles[1].Name = "雅思教练"
		cur.Roles[1].Revision = "rev-en-busy"
		return cur, nil
	}); err != nil {
		t.Fatal(err)
	}
	recEn, err = coord.ReconcileRoleMetadata(ctx, ReconcileRequest{RoleID: "r_0123456789abcdef", Op: ReconcileAuto})
	if err != nil || recEn.Status != SyncHostAhead || !recEn.PendingWrite {
		t.Fatalf("expected host_ahead + PendingWrite while busy: %+v %v", recEn, err)
	}
	busy = false
	recEn, err = coord.ReconcileRoleMetadata(ctx, ReconcileRequest{RoleID: "r_0123456789abcdef", Op: ReconcileAuto})
	if err != nil || recEn.Status != SyncInSync || recEn.PendingWrite || recEn.SyncedBase.Value != "雅思教练" {
		t.Fatalf("deferred push after idle failed: %+v %v", recEn, err)
	}

	// Case G: Unparseable file cannot be overwritten by general keep_host!
	if err := os.WriteFile(enIDPath, []byte("# IDENTITY.md\n- **Name:** A\n- Name: B\n"), 0600); err != nil {
		t.Fatal(err)
	}
	recEn, err = coord.ReconcileRoleMetadata(ctx, ReconcileRequest{RoleID: "r_0123456789abcdef", Op: ReconcileAuto})
	if err != nil || recEn.Status != SyncUnparseable {
		t.Fatalf("expected unparseable: %+v %v", recEn, err)
	}
	roleB, _ = mgr.Get().Role("r_0123456789abcdef")
	if _, err := coord.ReconcileRoleMetadata(ctx, ReconcileRequest{
		RoleID: "r_0123456789abcdef", Op: ReconcileKeepHost,
		ExpectedRoleRevision: roleB.Revision, ExpectedSourceHash: recEn.ObservedSourceHash, ExpectedSyncRevision: recEn.SyncRevision,
	}); conversation.PublicError(err).Code != "unparseable" {
		t.Fatalf("general keep_host must refuse unparseable file, got %v", err)
	}
}

func TestDefaultRoleAbsentIdentityFirstRenameAndPlaceholderParity(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("workspace identity host methods require Windows handle safety")
	}
	// 1. Placeholder parity: any name accepted by config.ValidateRoleName MUST parse as NameLiteral, never placeholder.
	for _, allowed := range []string{"Unknown", "Todo", "TBD", "N/A", "Default"} {
		clean, err := config.ValidateRoleName(allowed)
		if err != nil {
			continue
		}
		parsed := ParseIdentityMarkdown(true, []byte("# IDENTITY.md\n- **Name:** "+clean+"\n"))
		if parsed.Kind != SourceStructured || parsed.Name.Kind != NameLiteral || parsed.Name.Value != clean {
			t.Fatalf("accepted role name %q did not round-trip as NameLiteral: %+v", clean, parsed)
		}
	}

	// 2. Default role with absent IDENTITY.md: first rename MUST push cleanly without false conflict!
	home := t.TempDir()
	mgr, err := config.Open(home)
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(filepath.Join(home, "asterhand.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	rt := NewConversationRuntime(mgr)
	defer rt.Close()
	coord := NewRoleMetadataCoordinator(mgr, db, NewOpenClawMetadataAdapter(rt), func(string) bool { return false }, nil)
	ctx := context.Background()

	// Initial startup reconcile on absent IDENTITY.md sets SyncedBase=NameNativePlaceholder.
	rec, err := coord.ReconcileRoleMetadata(ctx, ReconcileRequest{RoleID: config.DefaultRoleID, Op: ReconcileAuto})
	if err != nil || rec.Status != SyncInSync || rec.SyncedBase.Kind != NameNativePlaceholder {
		t.Fatalf("initial reconcile unexpected: %+v %v", rec, err)
	}
	// Host renames default role while IDENTITY.md is still absent.
	if _, err := mgr.Update(func(c config.Config) (config.Config, error) {
		c.Roles[0].Name = "星伴总管"
		c.Roles[0].NameDefault = false
		c.Roles[0].Revision = "rev-renamed-1"
		return c, nil
	}); err != nil {
		t.Fatal(err)
	}
	rec, err = coord.ReconcileRoleMetadata(ctx, ReconcileRequest{RoleID: config.DefaultRoleID, Op: ReconcileAuto})
	if err != nil || rec.Status != SyncInSync || rec.SyncedBase.Kind != NameLiteral || rec.SyncedBase.Value != "星伴总管" {
		t.Fatalf("first rename of default role with absent IDENTITY.md must push cleanly, got %+v %v", rec, err)
	}
}

type flakyMetadataAdapter struct {
	failRead bool
	name     string
	hash     string
}

func (f *flakyMetadataAdapter) AdapterVersion() string            { return "test-adapter-v1" }
func (f *flakyMetadataAdapter) SupportedMetadataFields() []string { return []string{"name"} }
func (f *flakyMetadataAdapter) ExtractRoleMetadata(_ context.Context, _ string) (MetadataSnapshot, error) {
	if f.failRead {
		return MetadataSnapshot{}, os.ErrPermission
	}
	return MetadataSnapshot{
		Supported:  true,
		SourceKind: SourceStructured,
		Source:     SourceVersion{Adapter: f.AdapterVersion(), Exists: true, Hash: f.hash},
		Name:       NameBaseline{Kind: NameLiteral, Value: f.name},
	}, nil
}
func (f *flakyMetadataAdapter) PushRoleMetadata(_ context.Context, _ string, _ SourceVersion, desired RoleMetadata) (MetadataSnapshot, error) {
	f.name = desired.Name.Value
	f.hash = "hash-" + desired.Name.Value
	return MetadataSnapshot{
		Supported:  true,
		SourceKind: SourceStructured,
		Source:     SourceVersion{Adapter: f.AdapterVersion(), Exists: true, Hash: f.hash},
		Name:       NameBaseline{Kind: NameLiteral, Value: f.name},
	}, nil
}

func TestAutomationRenameBlockedWhenIdentityUnavailableAndOneTimeSeeding(t *testing.T) {
	home := t.TempDir()
	mgr, err := config.Open(home)
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(filepath.Join(home, "asterhand.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	adapter := &flakyMetadataAdapter{name: "原名", hash: "h1"}
	if _, err := mgr.Update(func(c config.Config) (config.Config, error) {
		c.Roles[0].Name = "原名"
		c.Roles[0].NameDefault = false
		c.Roles[0].Revision = "rev-1"
		return c, nil
	}); err != nil {
		t.Fatal(err)
	}
	coord := NewRoleMetadataCoordinator(mgr, db, adapter, func(string) bool { return false }, nil)
	ctx := context.Background()

	// Baseline in_sync first.
	if rec, err := coord.ReconcileRoleMetadata(ctx, ReconcileRequest{RoleID: config.DefaultRoleID, Op: ReconcileAuto}); err != nil || rec.Status != SyncInSync {
		t.Fatalf("baseline sync failed: %+v %v", rec, err)
	}

	// 1. Read failure while in_sync -> automation rename MUST fail with retryable unavailable (not bypass!).
	adapter.failRead = true
	_, _, err = coord.RunSerializedRename(ctx, config.DefaultRoleID, true, func() (config.Config, config.RoleConfig, bool, error) {
		t.Fatal("apply must not run when IDENTITY.md is unavailable")
		return config.Config{}, config.RoleConfig{}, false, nil
	})
	if conversation.PublicError(err).Code != "unavailable" {
		t.Fatalf("expected unavailable on read failure, got %v", err)
	}

	// 2. Backend drifts to "新名" -> backend_changed; subsequent read lock failure MUST preserve drift and reject with human_required!
	adapter.failRead = false
	adapter.name = "新名"
	adapter.hash = "h2"
	if rec, err := coord.ReconcileRoleMetadata(ctx, ReconcileRequest{RoleID: config.DefaultRoleID, Op: ReconcileAuto}); err != nil || rec.Status != SyncBackendChanged {
		t.Fatalf("expected backend_changed, got %+v %v", rec, err)
	}
	adapter.failRead = true
	_, _, err = coord.RunSerializedRename(ctx, config.DefaultRoleID, true, func() (config.Config, config.RoleConfig, bool, error) {
		t.Fatal("apply must not bypass unresolved drift when IDENTITY.md is locked")
		return config.Config{}, config.RoleConfig{}, false, nil
	})
	if conversation.PublicError(err).Code != "human_required" {
		t.Fatalf("expected human_required when drift exists and file is locked, got %v", err)
	}

	// 3. One-time template seeding: user deleting a template is respected on subsequent runs, and archived roles are skipped.
	tplEntry := filepath.Join(home, "bundle", "openclaw.mjs")
	tplDir := filepath.Join(filepath.Dir(tplEntry), "docs", "reference", "templates")
	if err := os.MkdirAll(tplDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tplDir, "BOOTSTRAP.md"), []byte("bootstrap"), 0o600); err != nil {
		t.Fatal(err)
	}
	rtRoot := filepath.Join(home, "rt")
	roleID := "r_0123456789abcdef"
	if err := seedNativeWorkspaceDirOnce(rtRoot, roleID, tplEntry); err != nil {
		t.Fatal(err)
	}
	bootPath := filepath.Join(RoleWorkspaceDir(rtRoot, roleID), "BOOTSTRAP.md")
	if err := os.Remove(bootPath); err != nil {
		t.Fatal(err)
	}
	if err := seedNativeWorkspaceDirOnce(rtRoot, roleID, tplEntry); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(bootPath); !os.IsNotExist(err) {
		t.Fatal("seedNativeWorkspaceDirOnce recreated user-deleted template on subsequent startup")
	}
	// R4-P2-7: Tools-enabled Gateway startup checks the same unified seeded marker and must
	// NOT recreate BOOTSTRAP.md even after policy revision changes.
	if !isRoleWorkspaceSeeded(rtRoot, roleID) {
		t.Fatal("R4-P2-7: expected unified seeded marker to be set after CreateRole template seeding")
	}
	// Verify a fresh tools-enabled workspace that was seeded via startWithWorkspace also marks seeded once.
	roleTools := "r_fedcba9876543210"
	if isRoleWorkspaceSeeded(rtRoot, roleTools) {
		t.Fatal("fresh role should not be marked seeded yet")
	}
	markRoleWorkspaceSeeded(rtRoot, roleTools)
	if !isRoleWorkspaceSeeded(rtRoot, roleTools) {
		t.Fatal("markRoleWorkspaceSeeded failed to record unified marker")
	}

	// R5-P2-2: Pure-text OpenClaw native initialization (wrote AGENTS.md & IDENTITY.md, then deleted BOOTSTRAP.md)
	// followed by adding a tools-enabled role & transitioning to mixed Gateway MUST NOT recreate BOOTSTRAP.md!
	nativeRoot := filepath.Join(home, "rt-native-transition")
	defDir := RoleWorkspaceDir(nativeRoot, config.DefaultRoleID)
	if err := os.MkdirAll(defDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(defDir, "AGENTS.md"), []byte("# AGENTS"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(defDir, "IDENTITY.md"), []byte("# IDENTITY.md\n- **Name:** 小帮手\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Simulate mixed Gateway startup invoking seedNativeWorkspaceDirOnce for tools-disabled default role.
	if err := seedNativeWorkspaceDirOnce(nativeRoot, config.DefaultRoleID, tplEntry); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(defDir, "BOOTSTRAP.md")); !os.IsNotExist(err) {
		t.Fatal("R5-P2-2: mixed Gateway recreated deleted BOOTSTRAP.md after pure-text native initialization")
	}
	if !isRoleWorkspaceSeeded(nativeRoot, config.DefaultRoleID) {
		t.Fatal("R5-P2-2: expected host seeded marker recorded upon recognizing native-initialized workspace")
	}
}
