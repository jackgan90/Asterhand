package peer

import "net/url"

// AnswerRejection proves that the original job's answer was refused by the
// target. Transport and storage failures leave delivery unconfirmed.
type AnswerRejection struct {
	JobID string `json:"job_id"`
	Code  string `json:"code"`
}

func (e *AnswerRejection) Error() string { return e.Code }

func (e *AnswerRejection) validFor(path string) bool {
	if e.JobID == "" || path != "/v1/jobs/"+url.PathEscape(e.JobID)+"/answer" {
		return false
	}
	switch e.Code {
	case "not_found", "invalid_request", "conflict", "human_required", "question_expired":
		return true
	}
	return false
}
