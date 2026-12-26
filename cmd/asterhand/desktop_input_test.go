package main

import (
	"testing"

	"github.com/jackgan90/Asterhand/internal/quickinput"
)

func TestAdaptDesktopInput(t *testing.T) {
	if adaptDesktopInput(nil) != nil {
		t.Fatal("expected nil InputHost for nil controller")
	}
	c := quickinput.New(t.TempDir())
	t.Cleanup(c.Close)
	c.UpdateInbox(2, true)

	host := adaptDesktopInput(c)
	if host == nil {
		t.Fatal("expected non-nil InputHost")
	}
	st := host.InputStatus()
	raw := c.Status()
	if st.Supported != raw.Supported || st.Enabled != raw.Desired.Enabled || st.EffectiveLocale != raw.EffectiveLocale || st.MenuLabel != raw.MenuLabel() || st.HasError != (raw.Error != "") {
		t.Fatalf("adapted status mismatch: got %+v, raw %+v", st, raw)
	}
	count, alert := host.InboxStatus()
	if count != 2 || alert == 0 {
		t.Fatalf("unexpected inbox status: count=%d alert=%d", count, alert)
	}
	notified := false
	host.SetApprovalNotifier(func() { notified = true })
	c.ApprovalPending()
	if !notified {
		t.Fatal("approval notifier did not forward through adapter")
	}
	host.SetApprovalNotifier(nil)
}
