package harnesses

import (
	"runtime"
	"testing"
)

func TestContextCapabilitiesAndCollabCallerEpochs(t *testing.T) {
	isWin := runtime.GOOS == "windows"
	cases := []struct {
		id     string
		source bool
		recv   bool
	}{
		{HarnessAntigravity, isWin, false},
		{HarnessCodex, isWin, true},
		{HarnessClaudeCode, isWin, true},
		{HarnessDeepSeek, false, true},
	}
	for _, tc := range cases {
		caps, ok := StaticCapabilities(tc.id)
		if !ok {
			t.Fatalf("missing static capabilities for %s", tc.id)
		}
		if caps.SupportsContextSource != tc.source || caps.SupportsContextReceive != tc.recv {
			t.Fatalf("%s caps mismatch: got source=%v recv=%v want source=%v recv=%v",
				tc.id, caps.SupportsContextSource, caps.SupportsContextReceive, tc.source, tc.recv)
		}
	}

	svc, err := Open(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	svc.DisableVersionProbe = true

	tr, fa := true, false
	if _, err := svc.UpdatePolicy(UpdatePolicyInput{
		HarnessID:           HarnessCodex,
		GeneralToolsEnabled: &tr,
		CollabCallerEnabled: &tr,
		CollabWorkerEnabled: &tr,
	}); err != nil {
		t.Fatal(err)
	}
	tok1, err := svc.CallerTokenForTest(HarnessCodex)
	if err != nil {
		t.Fatal(err)
	}
	p1, ok, err := svc.AuthenticateCaller(tok1)
	if err != nil || !ok || p1.CollabCallerEpoch == 0 {
		t.Fatalf("expected valid caller with non-zero CollabCallerEpoch, got p=%+v ok=%v err=%v", p1, ok, err)
	}

	// IssueCallerCredential rotates token and increments CollabCallerEpoch.
	if _, err := svc.IssueCallerCredential(HarnessCodex); err != nil {
		t.Fatal(err)
	}
	tok2, err := svc.CallerTokenForTest(HarnessCodex)
	if err != nil {
		t.Fatal(err)
	}
	p2, ok, err := svc.AuthenticateCaller(tok2)
	if err != nil || !ok || p2.CollabCallerEpoch <= p1.CollabCallerEpoch {
		t.Fatalf("expected CollabCallerEpoch to increase after rotation: p1=%d p2=%d", p1.CollabCallerEpoch, p2.CollabCallerEpoch)
	}

	// UpdatePolicy disabling collab_caller_enabled increments CollabCallerEpoch.
	if _, err := svc.UpdatePolicy(UpdatePolicyInput{
		HarnessID:           HarnessCodex,
		CollabCallerEnabled: &fa,
	}); err != nil {
		t.Fatal(err)
	}
	var snap CollabPolicySnapshot
	if err := svc.WithCollabPolicyAdmit(HarnessCodex, HarnessCodex, func(s CollabPolicySnapshot) error {
		snap = s
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if snap.CallerEnabled || !snap.CallerCredActive || snap.CollabCallerEpoch <= p2.CollabCallerEpoch || !snap.WorkerEnabled {
		t.Fatalf("unexpected collab policy snapshot after disabling collab caller: %+v", snap)
	}

	// RevokeCallerCredential also increments CollabCallerEpoch and clears credential.
	prevEpoch := snap.CollabCallerEpoch
	if _, err := svc.RevokeCallerCredential(HarnessCodex); err != nil {
		t.Fatal(err)
	}
	_ = svc.WithCollabPolicyAdmit(HarnessCodex, HarnessCodex, func(s CollabPolicySnapshot) error {
		snap = s
		return nil
	})
	if snap.CallerCredActive || snap.CallerEnabled || snap.CollabCallerEpoch <= prevEpoch {
		t.Fatalf("expected RevokeCallerCredential to bump epoch and clear cred: %+v prev=%d", snap, prevEpoch)
	}
}
