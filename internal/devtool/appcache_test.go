package devtool

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func buildTestApp(t *testing.T, workspace, src, depKey string, maxEntries int) string {
	t.Helper()
	dir := filepath.Join(workspace, "applications", src+"-"+depKey)
	writeTestFile(t, filepath.Join(dir, "app.bin"), src)
	writeTestFile(t, filepath.Join(dir, "input-host.json"), `{"schema":1,"version":"1.0.0","source_sha256":"`+src+`"}`)
	if _, err := NewAppReceipt(dir, src, depKey); err != nil {
		t.Fatalf("NewAppReceipt failed: %v", err)
	}
	if _, err := SaveApp(workspace, dir, maxEntries); err != nil {
		t.Fatalf("SaveApp failed: %v", err)
	}
	return dir
}

func TestAppReceiptFindTamperAndLegacyFallback(t *testing.T) {
	tmp := t.TempDir()
	ws := filepath.Join(tmp, "ws")
	appDir := filepath.Join(ws, "app")
	src := strings.Repeat("a", 64)
	dep := strings.Repeat("b", 64)

	writeTestFile(t, filepath.Join(appDir, "asterhand.exe"), "node-bin")
	writeTestFile(t, filepath.Join(appDir, "input-host.json"), `{"schema":1,"version":"1.0.0","source_sha256":"`+strings.Repeat("f", 64)+`"}`)
	if _, err := NewAppReceipt(appDir, src, dep); err == nil || !strings.Contains(err.Error(), "identity mismatch") {
		t.Fatalf("expected source identity mismatch, got %v", err)
	}

	writeTestFile(t, filepath.Join(appDir, "input-host.json"), `{"schema":1,"version":"1.0.0","source_sha256":"`+src+`"}`)
	receipt, err := NewAppReceipt(appDir, src, dep)
	if err != nil {
		t.Fatalf("NewAppReceipt failed: %v", err)
	}
	if receipt.Schema != 1 || receipt.Kind != "local-application" || len(receipt.Files) != 2 {
		t.Fatalf("unexpected receipt: %+v", receipt)
	}

	// Legacy application.json fallback before schema-2 index exists.
	manifestHash, _, err := hashFileSHA256(filepath.Join(appDir, "local-build.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := WriteRecord(map[string]any{"directory": appDir, "sha256": manifestHash}, filepath.Join(ws, "application.json")); err != nil {
		t.Fatal(err)
	}
	legacyHit, err := FindApp(ws, src, dep)
	if err != nil || !legacyHit.Found || legacyHit.Source != "legacy" || !PathEqual(legacyHit.Directory, appDir) {
		t.Fatalf("expected legacy application.json hit, got %+v err=%v", legacyHit, err)
	}

	// Save into schema-2 index and verify hit updates seq.
	saveRes, err := SaveApp(ws, appDir, 5)
	if err != nil || !saveRes.Saved || saveRes.Seq != 1 {
		t.Fatalf("unexpected saveRes: %+v err=%v", saveRes, err)
	}
	hit, err := FindApp(ws, src, dep)
	if err != nil || !hit.Found || hit.Source != "index" {
		t.Fatalf("expected index hit, got %+v err=%v", hit, err)
	}
	idxAfterHit, err := ReadAppIndex(ws)
	if err != nil || idxAfterHit.Seq != 2 {
		t.Fatalf("expected seq=2 after hit, got %+v err=%v", idxAfterHit, err)
	}

	// Extra unexpected file invalidates cache and evicts key from index.
	extra := filepath.Join(appDir, "extra.txt")
	writeTestFile(t, extra, "rogue")
	miss, err := FindApp(ws, src, dep)
	if err != nil || miss.Found || !strings.Contains(miss.RejectedReason, "Unexpected application files") {
		t.Fatalf("expected extra file rejection, got %+v err=%v", miss, err)
	}
	_ = os.Remove(extra)

	// Re-save, then tamper with binary content.
	if _, err := SaveApp(ws, appDir, 5); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(appDir, "asterhand.exe"), "broken")
	tampered, err := FindApp(ws, src, dep)
	if err != nil || tampered.Found || !strings.Contains(tampered.RejectedReason, "checksum mismatch") {
		t.Fatalf("expected checksum mismatch rejection, got %+v err=%v", tampered, err)
	}
}

func TestAppCacheLRUPoisonGuardOrphanAdoptionAndSeqWraparound(t *testing.T) {
	tmp := t.TempDir()
	ws := filepath.Join(tmp, "lru-ws")
	dep := strings.Repeat("c", 64)
	sources := make([]string, 7)
	for i := range sources {
		sources[i] = strings.Repeat(string(rune('1'+i)), 64)
	}

	dirs := make([]string, 0, 7)
	for i := 0; i < 5; i++ {
		dirs = append(dirs, buildTestApp(t, ws, sources[i], dep, 5))
	}
	// Touch entry 0 so entry 1 becomes least recently used.
	hit0, err := FindApp(ws, sources[0], dep)
	if err != nil || !hit0.Found {
		t.Fatalf("entry 0 should hit: %+v err=%v", hit0, err)
	}

	// Poison index: point entry 1's directory at entry 5's future directory, and inject invalid key.
	indexPath := filepath.Join(ws, "applications-index.json")
	raw, err := os.ReadFile(indexPath)
	if err != nil {
		t.Fatal(err)
	}
	var doc AppIndex
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	k1 := sources[1] + "-" + dep
	e1 := doc.Entries[k1]
	e1.Directory = filepath.Join(ws, "applications", sources[5]+"-"+dep)
	doc.Entries[k1] = e1
	doc.Entries["not-a-valid-key"] = AppIndexEntry{Directory: "", SHA256: "bad"}
	if err := WriteRecord(doc, indexPath); err != nil {
		t.Fatal(err)
	}

	// Add unmanaged orphan under applications/.
	orphanDir := filepath.Join(ws, "applications", strings.Repeat("f", 64)+"-"+dep)
	writeTestFile(t, filepath.Join(orphanDir, "app.bin"), "orphan")

	// Save entry 5: orphan (seq 0) and entry 1 (seq 2) must be evicted; entry 5 MUST survive despite poisoned pointer!
	dir5 := buildTestApp(t, ws, sources[5], dep, 5)
	dirs = append(dirs, dir5)
	if _, err := os.Stat(dir5); err != nil {
		t.Fatalf("poisoned index entry deleted newly saved entry 5: %v", err)
	}
	if _, err := os.Stat(orphanDir); !os.IsNotExist(err) {
		t.Fatal("orphan directory was not adopted and evicted")
	}
	if _, err := os.Stat(dirs[1]); !os.IsNotExist(err) {
		t.Fatal("entry 1 was not evicted via key-derived path")
	}

	// Test seq wraparound compaction.
	idx, err := ReadAppIndex(ws)
	if err != nil {
		t.Fatal(err)
	}
	idx.Seq = math.MaxInt64 - 10
	if err := WriteAppIndex(ws, idx); err != nil {
		t.Fatal(err)
	}
	compacted, err := ReadAppIndex(ws)
	if err != nil {
		t.Fatal(err)
	}
	if compacted.Seq != int64(len(compacted.Entries)) {
		t.Fatalf("expected compacted seq=%d, got %d", len(compacted.Entries), compacted.Seq)
	}

	// Verify 128-hex uppercase source keys are also accepted (matching test-local-install-entry.ps1).
	upper128 := strings.Repeat("AB", 64)
	if !TestAppKey(upper128 + "-" + strings.ToUpper(dep)) {
		t.Fatal("expected 128-hex uppercase source key accepted")
	}
}

func TestReadAppIndexPerEntryFaultTolerance(t *testing.T) {
	ws := t.TempDir()
	appsDir := filepath.Join(ws, "applications")
	if err := os.MkdirAll(appsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	dep := strings.Repeat("d", 64)
	goodKey := strings.Repeat("1", 64) + "-" + dep
	badSeqKey := strings.Repeat("2", 64) + "-" + dep
	badShapeKey := strings.Repeat("3", 64) + "-" + dep
	goodDir := filepath.Join(appsDir, goodKey)
	goodUTC := "2026-12-26T01:02:03.0000000Z"

	rawIndex := fmt.Sprintf(`{
  "schema": 2,
  "seq": 42,
  "entries": {
    %q: {
      "directory": %q,
      "sha256": %q,
      "last_used_utc": %q,
      "last_used_seq": 42
    },
    %q: {
      "directory": %q,
      "sha256": %q,
      "last_used_utc": %q,
      "last_used_seq": "bad"
    },
    %q: "not-an-object"
  }
}`, goodKey, goodDir, strings.Repeat("a", 64), goodUTC, badSeqKey, filepath.Join(appsDir, badSeqKey), strings.Repeat("b", 64), goodUTC, badShapeKey)
	if err := os.WriteFile(filepath.Join(ws, "applications-index.json"), []byte(rawIndex), 0o644); err != nil {
		t.Fatal(err)
	}

	idx, err := ReadAppIndex(ws)
	if err != nil {
		t.Fatalf("ReadAppIndex failed: %v", err)
	}
	goodEntry, ok := idx.Entries[goodKey]
	if !ok {
		t.Fatalf("expected valid sibling entry %s preserved, got entries=%+v", goodKey, idx.Entries)
	}
	if goodEntry.LastUsedSeq != 42 || goodEntry.LastUsedUTC != goodUTC {
		t.Fatalf("valid entry lost LRU metadata: got seq=%d utc=%q, want seq=42 utc=%q", goodEntry.LastUsedSeq, goodEntry.LastUsedUTC, goodUTC)
	}
	if _, exists := idx.Entries[badSeqKey]; exists {
		t.Fatalf("expected malformed last_used_seq entry skipped, got %+v", idx.Entries[badSeqKey])
	}
	if _, exists := idx.Entries[badShapeKey]; exists {
		t.Fatalf("expected malformed shape entry skipped, got %+v", idx.Entries[badShapeKey])
	}
}
