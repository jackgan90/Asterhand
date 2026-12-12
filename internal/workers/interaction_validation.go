package workers

import (
	"fmt"
	"strings"

	"github.com/jackgan90/Asterhand/internal/automation"
)

// Human decisions and caller replies must satisfy the same question requirements.
func validateInputReplyAnswers(qs []InteractionQuestion, explicitRequired bool, text string, answers map[string][]string) error {
	trimmedText := strings.TrimSpace(text)
	hasNonEmpty := func(vals []string) bool {
		for _, v := range vals {
			if strings.TrimSpace(v) != "" {
				return true
			}
		}
		return false
	}
	anyValidAnswer := trimmedText != ""
	for _, vals := range answers {
		if hasNonEmpty(vals) {
			anyValidAnswer = true
			break
		}
	}
	if !anyValidAnswer {
		return automation.Fail("invalid_parameters", "Provide at least one non-empty answer in text or answers")
	}
	if len(qs) == 0 {
		return nil
	}
	validKeys := map[string]bool{}
	hasExplicitRequired := explicitRequired
	for _, q := range qs {
		if q.ID != "" {
			validKeys[q.ID] = true
		}
		if q.Question != "" {
			validKeys[q.Question] = true
		}
		if q.Required {
			hasExplicitRequired = true
		}
	}
	for k := range answers {
		if !validKeys[k] {
			return automation.Fail("invalid_parameters", fmt.Sprintf("Unknown question id %q in answers", k))
		}
	}
	usedFallback := false
	var missing []string
	for _, q := range qs {
		answered := hasNonEmpty(answers[q.ID]) || (q.Question != "" && hasNonEmpty(answers[q.Question]))
		if !answered && !usedFallback && trimmedText != "" {
			answered = true
			usedFallback = true
		}
		required := q.Required
		if !hasExplicitRequired && len(qs) > 1 {
			required = true
		}
		if required && !answered {
			missing = append(missing, firstNonEmptyStr(q.ID, q.Question))
		}
	}
	if len(missing) > 0 {
		return automation.Fail("invalid_parameters", fmt.Sprintf("Missing answer for required question(s): %s", strings.Join(missing, ", ")))
	}
	return nil
}
