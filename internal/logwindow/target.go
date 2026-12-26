package logwindow

import "context"

type logRunKey struct{}

// WithRun selects one retained instance when explicitly opening its window.
// The caller must validate ownership against the command before opening.
func WithRun(ctx context.Context, runID string) context.Context {
	return context.WithValue(ctx, logRunKey{}, runID)
}

// RunTarget reads the target run ID attached by WithRun, if any.
func RunTarget(ctx context.Context) string {
	v, _ := ctx.Value(logRunKey{}).(string)
	return v
}
