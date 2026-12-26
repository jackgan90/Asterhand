package quickinput

import (
	"context"

	"github.com/jackgan90/Asterhand/internal/filepicker"
	"github.com/jackgan90/Asterhand/internal/logwindow"
)

// LogWindowHost is the parent-facing interface for isolated command log windows.
type LogWindowHost = logwindow.Host

// WithLogRun binds a specific execution run ID onto ctx for logwindow.Host.Open.
func WithLogRun(ctx context.Context, runID string) context.Context {
	return logwindow.WithRun(ctx, runID)
}

// PickLocalCommandScript opens the ordinary-user local command script picker.
func PickLocalCommandScript(ctx context.Context) (string, error) {
	return filepicker.PickLocalCommandScript(ctx)
}

// RunScriptPicker runs the isolated --pick-script helper mode.
func RunScriptPicker(locale string) (string, error) {
	return filepicker.RunScriptPicker(locale)
}
