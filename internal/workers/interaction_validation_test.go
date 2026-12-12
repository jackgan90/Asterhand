package workers

import (
	"errors"
	"testing"

	"github.com/jackgan90/Asterhand/internal/automation"
)

func TestValidateInputReplyAnswers(t *testing.T) {
	questions := []InteractionQuestion{
		{ID: "format", Question: "Output format?"},
		{ID: "language", Question: "Language?"},
	}
	for _, tc := range []struct {
		name     string
		explicit bool
		text     string
		answers  map[string][]string
		valid    bool
	}{
		{"empty values", true, " ", map[string][]string{"format": {"", "\t"}}, false},
		{"unknown ID even with text", true, "yes", map[string][]string{"other": {"html"}}, false},
		{"text answers only one legacy question", false, "html", nil, false},
		{"text fills the remaining question", false, "English", map[string][]string{"format": {"html"}}, true},
		{"ID and question text", false, "", map[string][]string{"format": {"html"}, "Language?": {"English"}}, true},
		{"explicitly optional questions", true, "", map[string][]string{"format": {"html"}}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := validateInputReplyAnswers(questions, tc.explicit, tc.text, tc.answers)
			if tc.valid {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			var failure *automation.Error
			if !errors.As(err, &failure) || failure.Code != "invalid_parameters" {
				t.Fatalf("got %v, want invalid_parameters", err)
			}
		})
	}
}
