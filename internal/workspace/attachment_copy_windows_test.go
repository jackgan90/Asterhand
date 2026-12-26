//go:build windows

package workspace

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const copyFixtureID = "file_0123456789abcdef"

func TestPublishAttachmentBinaryAndRetry(t *testing.T) {
	for _, tc := range []struct {
		name string
		data []byte
	}{
		{"空文件", nil},
		{"数据库 1.bin", bytes.Repeat([]byte{0, 0xff, '\n', 0x10}, MaxFileBytes/4+1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := testService(t)
			source := filepath.Join(t.TempDir(), tc.name)
			writeHostFixture(t, source, tc.data)
			publish := func() (string, error) {
				src, err := os.Open(source)
				if err != nil {
					t.Fatal(err)
				}
				defer src.Close()
				return s.publishAttachment(t.Context(), copyFixtureID, tc.name, revision(tc.data), int64(len(tc.data)), src, nil)
			}
			rel, err := publish()
			if err != nil || rel != "attachments/"+copyFixtureID+"/"+tc.name {
				t.Fatalf("publish = %q, %v", rel, err)
			}
			path := filepath.Join(s.root, rel)
			initial, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, tc.data) {
				t.Fatalf("copied bytes = %d, %v", len(got), err)
			}
			if retry, err := publish(); err != nil || retry != rel {
				t.Fatalf("retry = %q, %v", retry, err)
			}
			if after, err := os.Stat(path); err != nil || !os.SameFile(initial, after) {
				t.Fatalf("retry replaced file: %v", err)
			}

			edited := bytes.Repeat([]byte{1}, max(1, len(tc.data)))
			writeHostFixture(t, path, edited)
			if retry, err := publish(); Code(err) != "revision_conflict" || retry != "" {
				t.Fatalf("retry after edit = %q, %v", retry, err)
			}
			if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, edited) {
				t.Fatalf("retry overwrote edit: %v", err)
			}
			if got, err := os.ReadFile(source); err != nil || !bytes.Equal(got, tc.data) {
				t.Fatalf("archive changed: %v", err)
			}
		})
	}
}

type cancelAttachmentRead struct {
	io.Reader
	cancel context.CancelFunc
}

func (r cancelAttachmentRead) Read(buf []byte) (int, error) {
	n, err := r.Reader.Read(buf)
	r.cancel()
	return n, err
}

func TestPublishAttachmentRejectsAndCleansUp(t *testing.T) {
	s, _ := testService(t)
	cancelled, cancel := context.WithCancel(t.Context())
	defer cancel()
	sample := "abc"
	original := func() io.Reader { return strings.NewReader(sample) }
	for _, tc := range []struct {
		label    string
		ctx      context.Context
		id, name string
		size     int64
		src      io.Reader
		guard    func() error
		want     string
	}{
		{"parent", t.Context(), copyFixtureID, "../outside", 3, original(), nil, "invalid_attachment"},
		{"drive", t.Context(), copyFixtureID, "C:\\outside", 3, original(), nil, "invalid_attachment"},
		{"ads", t.Context(), copyFixtureID, "file:stream", 3, original(), nil, "invalid_attachment"},
		{"alias", t.Context(), copyFixtureID, "CON.txt", 3, original(), nil, "invalid_attachment"},
		{"image", t.Context(), "img_0123456789abcdef", "a", 3, original(), nil, "invalid_attachment"},
		{"id", t.Context(), copyFixtureID + "/..", "a", 3, original(), nil, "invalid_attachment"},
		{"negative", t.Context(), copyFixtureID, "a", -1, original(), nil, "invalid_attachment"},
		{"capacity", t.Context(), copyFixtureID, "a", MaxWorkspaceBytes + 1, original(), nil, "workspace_limit"},
		{"short", t.Context(), copyFixtureID, "a", 4, original(), nil, "attachment_corrupt"},
		{"long", t.Context(), copyFixtureID, "a", 2, original(), nil, "attachment_corrupt"},
		{"checksum", t.Context(), copyFixtureID, "a", 3, strings.NewReader("xyz"), nil, "attachment_corrupt"},
		{"cancel", cancelled, copyFixtureID, "a", 3, cancelAttachmentRead{original(), cancel}, nil, "cancelled"},
		{"revoke", t.Context(), copyFixtureID, "a", 3, original(), func() error { return fail("not_authorized") }, "not_authorized"},
	} {
		t.Run(tc.label, func(t *testing.T) {
			rel, err := s.publishAttachment(tc.ctx, tc.id, tc.name, revision([]byte(sample)), tc.size, tc.src, tc.guard)
			if rel != "" || Code(err) != tc.want {
				t.Fatalf("wanted %q, got %q, %v", tc.want, rel, err)
			}
			for _, dir := range []string{s.root, filepath.Join(s.journal, "staging")} {
				if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
					t.Fatalf("leftovers in %s: %v (%v)", dir, entries, err)
				}
			}
		})
	}
}

func TestPublishAttachmentLargerThan256MiB(t *testing.T) {
	if testing.Short() {
		t.Skip("large binary copy")
	}
	s, _ := testService(t)
	const size = 257 << 20
	source := func() io.Reader {
		return io.LimitReader(rand.New(rand.NewSource(42)), size)
	}
	digest := func(r io.Reader) string {
		t.Helper()
		sum := sha256.New()
		if n, err := io.Copy(sum, r); err != nil || n != size {
			t.Fatalf("read %d bytes: %v", n, err)
		}
		return hex.EncodeToString(sum.Sum(nil))
	}
	want := digest(source())
	rel, err := s.publishAttachment(t.Context(), copyFixtureID, "large.bin", want, size, source(), nil)
	if err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(filepath.Join(s.root, rel))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if digest(f) != want {
		t.Fatal("large attachment changed during materialization")
	}
}

func TestPublishAttachmentCountsExistingWorkspaceBytes(t *testing.T) {
	s, _ := testService(t)
	limits := s.Status().Limits
	if limits["workspace_bytes"] != 10<<30 || limits["workspace_files"] != 10000 || limits["sandbox_temp_bytes"] != 256<<20 {
		t.Fatalf("unexpected workspace or script limits: %v", limits)
	}
	createQuotaFixture(t, filepath.Join(s.root, "large.bin"), MaxWorkspaceBytes-1)
	publish := func(data string) error {
		_, err := s.publishAttachment(t.Context(), copyFixtureID, "a", revision([]byte(data)), int64(len(data)), strings.NewReader(data), nil)
		return err
	}
	if err := publish("ab"); Code(err) != "workspace_limit" {
		t.Fatalf("over-capacity copy: %v", err)
	}
	if err := publish("a"); err != nil {
		t.Fatalf("fit remaining capacity: %v", err)
	}
	if err := publish("a"); err != nil {
		t.Fatalf("existing file counted twice: %v", err)
	}
}

func TestPublishAttachmentPinningAndRace(t *testing.T) {
	for _, tc := range []string{"junction", "repoint", "hardlink", "racing_creator", "acl", "staging"} {
		t.Run(tc, func(t *testing.T) {
			s, _ := testService(t)
			outside := t.TempDir()
			parent := filepath.Join(s.root, "attachments", copyFixtureID)
			path := filepath.Join(parent, "a")
			if err := os.MkdirAll(filepath.Dir(parent), 0700); err != nil {
				t.Fatal(err)
			}
			var guard func() error
			switch tc {
			case "staging":
				dir := filepath.Join(s.journal, "staging")
				if err := makeJunctionInPlace(dir, outside); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = os.Remove(dir) })
			case "junction":
				hostJunction(t, parent, outside)
			case "repoint":
				if err := os.Mkdir(parent, 0700); err != nil {
					t.Fatal(err)
				}
				guard = func() error {
					if err := makeJunctionInPlace(parent, outside); err != nil {
						t.Fatal(err)
					}
					t.Cleanup(func() { _ = os.Remove(parent) })
					return nil
				}
			case "hardlink":
				if err := os.Mkdir(parent, 0700); err != nil {
					t.Fatal(err)
				}
				source := filepath.Join(outside, "linked")
				writeHostFixture(t, source, []byte("abc"))
				if err := os.Link(source, path); err != nil {
					t.Fatal(err)
				}
			case "racing_creator":
				guard = func() error { writeHostFixture(t, path, []byte("other")); return nil }
			case "acl":
				previous := reinheritHandleDACL
				t.Cleanup(func() { reinheritHandleDACL = previous })
				reinheritHandleDACL = func(*os.File) error { return errors.New("acl error") }
			}
			rel, err := s.publishAttachment(t.Context(), copyFixtureID, "a", revision([]byte("abc")), 3, strings.NewReader("abc"), guard)
			if err == nil || rel != "" {
				t.Fatalf("unexpected publish: %q, %v", rel, err)
			}
			if _, err := os.Stat(filepath.Join(outside, "a")); !os.IsNotExist(err) {
				t.Fatalf("wrote outside root: %v", err)
			}
			if tc == "racing_creator" {
				if Code(err) != "revision_conflict" {
					t.Fatalf("expected revision conflict, got %v", err)
				}
				if got, err := os.ReadFile(path); err != nil || string(got) != "other" {
					t.Fatalf("overwrote racing file: %q, %v", got, err)
				}
			}
			if tc == "acl" {
				if _, err := os.Stat(path); !os.IsNotExist(err) {
					t.Fatalf("left inaccessible output: %v", err)
				}
			}
			if staged, err := os.ReadDir(filepath.Join(s.journal, "staging")); err != nil || len(staged) != 0 {
				t.Fatalf("leftovers in staging: %v, %v", staged, err)
			}
		})
	}
}
