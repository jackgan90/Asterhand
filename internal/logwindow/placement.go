package logwindow

import (
	"context"

	"github.com/jackgan90/Asterhand/internal/quickinput/hostipc"
	"github.com/jackgan90/Asterhand/internal/webviewhost"
)

type logAnchorContextKey struct{}

// WithAnchor attaches a caller window monitor anchor to ctx for Host.Open.
func WithAnchor(ctx context.Context, anchor hostipc.WindowAnchor) context.Context {
	return context.WithValue(ctx, logAnchorContextKey{}, anchor)
}

// OpenAnchor resolves an explicit anchor from ctx or falls back to the
// current foreground monitor center.
func OpenAnchor(ctx context.Context) *hostipc.WindowAnchor {
	if anchor, ok := ctx.Value(logAnchorContextKey{}).(hostipc.WindowAnchor); ok && anchor.Valid() {
		return &anchor
	}
	return defaultLogAnchor()
}

// FitWindow computes clamped physical bounds for a command log window.
func FitWindow(work webviewhost.WindowBounds, dpi uint32, size webviewhost.WindowPoint, origin *webviewhost.WindowPoint) webviewhost.WindowBounds {
	if dpi == 0 {
		dpi = webviewhost.BaseDPI
	}
	if size.X <= 0 || size.Y <= 0 {
		size = webviewhost.WindowPoint{X: webviewhost.Scaled(920, dpi), Y: webviewhost.Scaled(640, dpi)}
	}
	marginX := min(webviewhost.Scaled(8, dpi), max(0, (work.Right-work.Left-1)/2))
	marginY := min(webviewhost.Scaled(8, dpi), max(0, (work.Bottom-work.Top-1)/2))
	w := min(size.X, max(1, work.Right-work.Left-2*marginX))
	h := min(size.Y, max(1, work.Bottom-work.Top-2*marginY))
	x, y := work.Left+(work.Right-work.Left-w)/2, work.Top+(work.Bottom-work.Top-h)/2
	if origin != nil {
		x, y = origin.X, origin.Y
	}
	x = max(work.Left+marginX, min(x, work.Right-marginX-w))
	y = max(work.Top+marginY, min(y, work.Bottom-marginY-h))
	return webviewhost.WindowBounds{Left: x, Top: y, Right: x + w, Bottom: y + h}
}
