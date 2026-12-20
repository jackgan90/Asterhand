package hostipc

import (
	"bytes"
	"slices"
	"testing"
)

func TestActivationProgressRoundTripAndBounds(t *testing.T) {
	trace := ActivationTrace{ReceivedMicros: 1, FirstShow: true, Samples: []ActivationSample{
		{Stage: ActivationReturned, AtMicros: 2, Window: 1, Foreground: 2, Hit: 3, HitPID: 4, HitTopmost: true, Visible: true},
		{Stage: ActivationReorderReturned, AtMicros: 3, Window: 1, Foreground: 1, Hit: 1, RelatedWindow: 3, Visible: true, Result: true},
	}}
	message := Message{Version: Version, Session: "input-host-session", Kind: ActivationProgress, Request: 7, Activation: &trace}
	var frame bytes.Buffer
	if err := Write(&frame, message, true); err != nil {
		t.Fatal(err)
	}
	got, err := Read(&frame, true)
	if err != nil || got.Activation == nil || got.Request != 7 || !got.Activation.FirstShow ||
		!slices.Equal(got.Activation.Samples, trace.Samples) {
		t.Fatalf("activation round trip = %+v, %v", got, err)
	}
	if message.Validate(false) == nil {
		t.Fatal("accepted activation diagnostics from the parent")
	}
	for _, test := range []struct {
		name   string
		change func(*Message)
	}{
		{"unrelated fields", func(m *Message) { m.Code = "unrelated" }},
		{"unrelated message", func(m *Message) { m.Kind = State }},
		{"missing request", func(m *Message) { m.Request = 0 }},
		{"too many samples", func(m *Message) { m.Activation.Samples = make([]ActivationSample, MaxActivationSamples+1) }},
		{"unknown stage", func(m *Message) { m.Activation.Samples[0].Stage = "unknown" }},
	} {
		t.Run(test.name, func(t *testing.T) {
			invalid := message
			invalid.Activation = &ActivationTrace{ReceivedMicros: 1, Samples: append([]ActivationSample(nil), trace.Samples...)}
			test.change(&invalid)
			if invalid.Validate(true) == nil {
				t.Fatal("accepted invalid activation diagnostic")
			}
		})
	}
}
