package inputhost

import (
	"testing"

	"github.com/jackgan90/Asterhand/internal/quickinput/hostipc"
)

func TestRelayCoalescesAndWaitsForParentSnapshotAcceptance(t *testing.T) {
	var sent []hostipc.Message
	r := newEditorRelay(1, 0, func(m hostipc.Message) error { sent = append(sent, m); return nil }, func(err error) { t.Fatal(err) })
	r.submit("a", 1, "", nil)
	r.submit("ab", 2, "", nil)
	done := false
	r.submit("abc", 3, "snapshot", func() { done = true })
	if len(sent) != 1 || done {
		t.Fatal("unbounded delivery or premature snapshot")
	}
	if err := r.accept(hostipc.Message{Sequence: 1, Epoch: 1, Revision: 1}); err != nil {
		t.Fatal(err)
	}
	if len(sent) != 2 || sent[1].Text != "abc" || sent[1].Sequence != 3 || done {
		t.Fatal("latest full draft was not coalesced")
	}
	if err := r.accept(hostipc.Message{Sequence: 3, Epoch: 1, Revision: 2}); err != nil || !done {
		t.Fatal("snapshot did not wait for latest parent confirmation", err)
	}
	if r.accept(hostipc.Message{Sequence: 1, Epoch: 1, Revision: 1}) == nil {
		t.Fatal("stale ACK accepted")
	}
}
