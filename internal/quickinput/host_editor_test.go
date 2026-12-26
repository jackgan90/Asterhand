package quickinput

import (
	"io"
	"strings"
	"testing"

	"github.com/jackgan90/Asterhand/internal/quickinput/hostipc"
)

func TestRetiredHostCannotOverwriteReplacementDraft(t *testing.T) {
	for _, retirement := range []string{"close", "failure"} {
		t.Run(retirement, func(t *testing.T) {
			commands, input := io.Pipe()
			output, events := io.Pipe()
			defer commands.Close()
			defer events.Close()
			p := &pipeHost{commands: input, events: output, exited: make(chan struct{})}
			defer p.Stop()
			draft := &Draft{}
			s := &remoteSurface{process: p, draft: draft, epoch: 1, initialized: true,
				out: make(chan hostipc.Message, 32), done: make(chan struct{}), session: "old-session-1234"}
			if retirement == "close" {
				p.Stop()
				if err := s.Close(); err != nil {
					t.Fatal(err)
				}
			} else {
				s.finish(hostFailure("host_disconnected"))
			}
			if _, err := draft.accept("replacement draft", 1); err != nil {
				t.Fatal(err)
			}
			// Model a frame read by the old loop before retirement, delivered after
			// its replacement has accepted text in the same draft epoch.
			err := s.receive(hostipc.Message{Kind: hostipc.Edit, Epoch: 1, Sequence: 2, Text: "late old draft"})
			text, revision := draft.Read()
			if err == nil || text != "replacement draft" || revision != 1 {
				t.Fatalf("retired frame changed draft: text=%q revision=%d error=%v", text, revision, err)
			}
		})
	}
}

func TestParentDraftRejectsStaleEpochAndConflictingSequence(t *testing.T) {
	d := &Draft{}
	s := &remoteSurface{draft: d, epoch: 1, lastText: "", out: make(chan hostipc.Message, 32), done: make(chan struct{}), session: "test-session-1234"}
	m := hostipc.Message{Kind: hostipc.Edit, Epoch: 1, Sequence: 5, Text: "中文"}
	if err := s.acceptEdit(m); err != nil {
		t.Fatal(err)
	}
	if err := s.acceptEdit(m); err != nil {
		t.Fatal("idempotent resend", err)
	}
	text, rev := d.Read()
	if text != "中文" || rev != 1 {
		t.Fatal("canonical revision should advance once")
	}
	m.Text = "conflict"
	if s.acceptEdit(m) == nil {
		t.Fatal("same sequence with other text")
	}
	d.Clear()
	m.Sequence = 6
	if s.acceptEdit(m) == nil {
		t.Fatal("pre-clear epoch resurrected draft")
	}
	text, _ = d.Read()
	if text != "" {
		t.Fatal("clear lost")
	}
}

func TestMenuOnlyShowsActuallyUsableShortcut(t *testing.T) {
	s := Status{Desired: Defaults(), EffectiveLocale: "zh-CN", Supported: true, Registration: "unavailable", Surface: "failed"}
	if strings.Contains(s.MenuLabel(), "Ctrl") {
		t.Fatal("unregistered shortcut advertised")
	}
	s.Effective = &s.Desired.Binding
	s.Registration = "registered"
	s.Surface = "ready"
	if !strings.Contains(s.MenuLabel(), "Ctrl+Alt+J") {
		t.Fatal("effective shortcut omitted")
	}
	s.Registration = "recovering"
	if strings.Contains(s.MenuLabel(), "Ctrl") || !strings.Contains(s.MenuLabel(), "恢复") {
		t.Fatal("recovering advertised ready")
	}
	s.EffectiveLocale = "en-US"
	if strings.Contains(s.MenuLabel(), "Ctrl") || !strings.Contains(s.MenuLabel(), "Recovering") {
		t.Fatal("english recovering label mismatch")
	}
}
