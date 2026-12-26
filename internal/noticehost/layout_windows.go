//go:build windows

package noticehost

import (
	notifwire "github.com/jackgan90/Asterhand/internal/notifications/wire"
	"github.com/jackgan90/Asterhand/internal/webviewhost"
)

const (
	notificationMinHeight     = 80
	notificationMaxHeight     = 160
	notificationInitialHeight = 104
)

func notificationStackBounds(work webviewhost.WindowBounds, dpi uint32, cards []notifwire.Card, capacity int, heights map[uint64]int32) []webviewhost.WindowBounds {
	return notificationStackBoundsWithBase(work, dpi, cards, capacity, heights, 0)
}

func notificationStackBoundsWithBase(work webviewhost.WindowBounds, dpi uint32, cards []notifwire.Card, capacity int, heights map[uint64]int32, baseBelow int32) []webviewhost.WindowBounds {
	bounds := make([]webviewhost.WindowBounds, len(cards))
	below := baseBelow
	for i := len(cards) - 1; i >= 0; i-- {
		height := heights[cards[i].ID]
		if height == 0 {
			height = notificationInitialHeight
		}
		bounds[i] = notificationBounds(work, dpi, height, below)
		if i < capacity {
			below += height + 10
		}
	}
	return bounds
}

func workerActionBounds(work webviewhost.WindowBounds, dpi uint32, height int32) webviewhost.WindowBounds {
	scale := func(v int32) int32 {
		return int32((int64(v)*int64(dpi) + webviewhost.BaseDPI - 1) / webviewhost.BaseDPI)
	}
	margin := min(scale(16), max(0, (work.Right-work.Left)/8), max(0, (work.Bottom-work.Top)/8))
	w := min(scale(workerActionWidth), max(1, work.Right-work.Left-2*margin))
	h := min(scale(height), max(1, work.Bottom-work.Top-2*margin))
	right := work.Right - margin
	bottom := work.Bottom - margin
	return webviewhost.WindowBounds{Left: right - w, Right: right, Top: max(work.Top, bottom-h), Bottom: max(work.Top+1, bottom)}
}

// The current native window must receive a fresh layout after a height change
// before it can reveal. Obsolete replies cannot resize or reveal a reused slot.
func (d *notificationDesktop) measured(slot int, id uint64, height int32) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.ids[slot] != id {
		return false
	}
	if d.heights[id] == height {
		return true
	}
	if d.heights == nil {
		d.heights = make(map[uint64]int32)
	}
	d.heights[id] = height
	d.renderLocked()
	return false
}
