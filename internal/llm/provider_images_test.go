package llm

import "testing"

func TestSupportsImages(t *testing.T) {
	for _, model := range (DeepSeek{}).Describe().Models {
		if got, want := SupportsImages(model), model == "deepseek/deepseek-flash"; got != want {
			t.Errorf("SupportsImages(%q) = %t, want %t", model, got, want)
		}
	}
	for _, model := range []string{"", "unknown/model", "deepseek-flash"} {
		if SupportsImages(model) {
			t.Errorf("unknown model %q accepted image inputs", model)
		}
	}
}
