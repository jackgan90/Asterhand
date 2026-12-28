package workers

import (
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jackgan90/Asterhand/internal/harnesses"
)

func TestPanelPopupFollowsOnlyVisibleRequests(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &Service{interactions: newInteractionCoordinator()}
		linked := &runningTurn{preview: &panelPreview{}}
		add := func(id, kind string, turn *runningTurn, questions ...InteractionQuestion) {
			s.interactions.addPendingLocked(id, &pendingInteraction{rt: turn, view: InteractionView{
				RequestID: id, TurnID: id + "-turn", Kind: kind, Questions: questions, VisibleToHuman: true,
			}})
		}
		add("approval", InteractionApproval, linked)
		add("question", InteractionInput, linked)
		add("other", InteractionApproval, linked)
		add("cli", InteractionApproval, &runningTurn{})
		add("secret", InteractionInput, linked, InteractionQuestion{IsSecret: true})

		var popup []string
		s.SetInteractionsObserver(func(views []InteractionView) {
			popup = nil
			for _, v := range views {
				popup = append(popup, v.RequestID)
			}
			slices.Sort(popup)
		})
		check := func(want ...string) {
			t.Helper()
			synctest.Wait()
			if !slices.Equal(popup, want) {
				t.Fatalf("popup contains %v, want %v", popup, want)
			}
		}
		s.notifyInteractionsChanged()
		check("cli", "secret")
		if len(s.ListHumanInteractions()) != 5 {
			t.Fatal("popup filtering changed the Web queue")
		}
		// Virtual time. Continued panel reads suppress only the matching
		// requests. Other workers still get their fallback after six seconds.
		for i := 0; i < 4; i++ {
			time.Sleep(2 * time.Second)
			synctest.Wait()
			s.PanelShowing("approval-turn", []string{"approval", "other"})
			s.PanelShowing("question-turn", []string{"question"})
		}
		check("cli", "other", "secret")
		s.mu.Lock()
		s.interactions.deletePendingLocked("question")
		s.mu.Unlock()
		s.notifyInteractionsChanged()
		time.Sleep(6*time.Second - time.Millisecond)
		check("cli", "other", "secret")
		time.Sleep(time.Millisecond)
		check("approval", "cli", "other", "secret")
		// Reopening a panel must not withdraw a popup already in use.
		s.PanelShowing("approval-turn", []string{"approval"})
		s.notifyInteractionsChanged()
		check("approval", "cli", "other", "secret")
		if len(s.ListHumanInteractions()) != 4 {
			t.Fatal("popup fallback consumed a pending request")
		}
	})
}

func TestPanelApprovalRequiresOriginalPendingItem(t *testing.T) {
	s := &Service{interactions: newInteractionCoordinator()}
	turn := Turn{ID: "turn", WorkerID: "worker", WorkspaceID: "project", HarnessID: harnesses.HarnessAntigravity}
	v := InteractionView{TurnID: turn.ID, WorkerID: turn.WorkerID, WorkspaceID: turn.WorkspaceID,
		HarnessID: turn.HarnessID, VisibleToHuman: true, Kind: InteractionApproval, RequestID: "permission"}
	pi := &pendingInteraction{view: v, decisionCh: make(chan InteractionDecision, 1)}
	s.interactions.addPendingLocked(v.RequestID, pi)
	check := func() error { return nil }
	for _, forbidden := range []string{DecisionAllowSession, DecisionAnswer, DecisionCancelTurn, ""} {
		if err := s.DecidePanelApproval(turn, v.RequestID, forbidden, check); err == nil {
			t.Fatalf("accepted unsupported decision %q", forbidden)
		}
	}
	other := turn
	other.ID = "other"
	if _, err := s.PanelApproval(other, v.RequestID); err == nil {
		t.Fatal("read another turn's approval")
	}
	if err := s.DecidePanelApproval(other, v.RequestID, DecisionDeny, check); err == nil {
		t.Fatal("denied another turn's approval")
	}
	revoked := errors.New("revoked")
	err := s.DecidePanelApproval(turn, v.RequestID, DecisionAllowOnce, func() error { return revoked })
	if !errors.Is(err, revoked) || pi.isResolved() || len(pi.decisionCh) != 0 {
		t.Fatal("approval survived revocation or consumed request", err)
	}
	pi.view.Kind = InteractionInput
	if _, err := s.PanelApproval(turn, v.RequestID); err == nil {
		t.Fatal("ordinary question treated as an approval")
	}
	pi.view.Questions = []InteractionQuestion{{IsSecret: true}}
	if _, err := s.PanelApproval(turn, v.RequestID); err == nil {
		t.Fatal("secret question exposed to approval form")
	}
}
