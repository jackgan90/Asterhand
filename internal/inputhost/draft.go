package inputhost

import (
	"sync"

	"github.com/jackgan90/Asterhand/internal/i18n"
	"github.com/jackgan90/Asterhand/internal/quickinput/hostipc"
)

// Draft holds the child host's monotonic in-memory draft mirror.
type Draft struct {
	mu       sync.Mutex
	text     string
	revision uint64
}

func (d *Draft) Read() (string, uint64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.text, d.revision
}

func (d *Draft) Update(text string, revision uint64) error {
	if !hostipc.ValidText(text) {
		return i18n.Err("err.quickinput.invalid_draft")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if revision <= d.revision {
		if revision == d.revision && text == d.text {
			return nil
		}
		return i18n.Err("err.quickinput.stale_draft")
	}
	d.text, d.revision = text, revision
	return nil
}
