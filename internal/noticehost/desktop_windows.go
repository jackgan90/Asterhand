//go:build windows

package noticehost

import (
	"context"
	"io"
	"sync"
	"time"
	"unsafe"

	"github.com/jackgan90/Asterhand/internal/buildinfo"
	notifwire "github.com/jackgan90/Asterhand/internal/notifications/wire"
	"github.com/jackgan90/Asterhand/internal/quickinput/hostipc"
	"github.com/jackgan90/Asterhand/internal/webviewhost"
)

type notificationDesktop struct {
	mu              sync.Mutex
	peer            *hostipc.Peer
	surfaces        [notifwire.MaxVisible]*webviewhost.Surface
	roles           [notifwire.MaxVisible]*notificationSurface
	action          *webviewhost.Surface
	actionRole      *workerActionSurface
	actionHeight    int32
	ids             [notifwire.MaxVisible]uint64
	heights         map[uint64]int32
	hover           [notifwire.MaxVisible]bool
	snapshot        notifwire.Snapshot
	monitor         uintptr
	paused, reduced bool
	suspended       bool
	sessionVisible  func() bool
	capacity        int
	duration        int64
}

// ServeHost runs the dedicated --notification-host child process loop.
func ServeHost(input io.Reader, output io.Writer, initial hostipc.Message) error {
	if err := webviewhost.CheckRuntimePolicy(); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	d := &notificationDesktop{
		peer:           hostipc.NewPeer(ctx, input, output, initial.Session),
		sessionVisible: notificationSessionVisible,
	}
	defer d.close()
	for i := range d.surfaces {
		role := &notificationSurface{desktop: d, slot: i}
		s := webviewhost.NewSurface(webviewhost.Options{
			Home: initial.Home, Theme: initial.Theme, Locale: initial.Locale,
			Role: role, OnFailure: d.peer.Fail,
		})
		d.roles[i] = role
		d.surfaces[i] = s
		go s.Run()
	}
	actRole := &workerActionSurface{desktop: d}
	act := webviewhost.NewSurface(webviewhost.Options{
		Home: initial.Home, Theme: initial.Theme, Locale: initial.Locale,
		Role: actRole, OnFailure: d.peer.Fail,
	})
	d.actionRole = actRole
	d.action = act
	go act.Run()
	deadline := time.NewTimer(14 * time.Second)
	defer deadline.Stop()
	allSurfaces := append(append([]*webviewhost.Surface(nil), d.surfaces[:]...), d.action)
	for _, s := range allSurfaces {
		select {
		case err := <-s.Ready():
			if err != nil {
				return err
			}
		case err := <-d.peer.Failures:
			return err
		case <-deadline.C:
			return context.DeadlineExceeded
		}
	}
	if err := d.peer.Send(hostipc.Message{Kind: hostipc.Ready, AppVersion: buildinfo.Version, Source: buildinfo.SourceDigest, Runtime: d.surfaces[0].Version()}); err != nil {
		return err
	}
	d.RefreshEnvironment()
	for {
		select {
		case err := <-d.peer.Failures:
			return err
		case m := <-d.peer.In:
			if m.Kind == hostipc.Quit {
				return nil
			}
			if m.Kind != hostipc.NotificationFrame {
				return hostipc.ErrProtocol
			}
			d.apply(*m.Notifications)
		}
	}
}

func (d *notificationDesktop) close() {
	// All controllers sharing this browser must close before waiting for its
	// BrowserProcessExited event. Never wait for one while the others stay open.
	for _, s := range d.surfaces {
		if s != nil {
			_ = s.Dispatch(context.Background(), s.BeginClose)
		}
	}
	if d.action != nil {
		_ = d.action.Dispatch(context.Background(), d.action.BeginClose)
	}
	for _, s := range d.surfaces {
		if s != nil {
			_ = s.Close()
		}
	}
	if d.action != nil {
		_ = d.action.Close()
	}
}

func (d *notificationDesktop) emit(e notifwire.Event) {
	if err := d.peer.Send(hostipc.Message{Kind: hostipc.NotificationEvent, Notification: &e}); err != nil {
		d.peer.Fail(err)
	}
}

func (d *notificationDesktop) actionMeasured(height int32) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.actionHeight == height {
		return true
	}
	d.actionHeight = height
	d.renderLocked()
	return false
}

func (d *notificationDesktop) apply(snapshot notifwire.Snapshot) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if snapshot.Revision <= d.snapshot.Revision {
		return
	}
	wasEmpty := len(d.snapshot.Cards) == 0 && len(d.snapshot.Interactions) == 0
	nowActive := len(snapshot.Cards) > 0 || len(snapshot.Interactions) > 0
	if wasEmpty && nowActive {
		d.monitor = webviewhost.ForegroundMonitor()
		d.updateEnvironmentLocked()
	}
	if len(snapshot.Interactions) == 0 {
		d.actionHeight = 0
	}
	d.snapshot = snapshot
	d.renderLocked()
}

func (d *notificationDesktop) renderLocked() {
	monitor, ok := webviewhost.MonitorDetails(d.monitor)
	if !ok {
		d.monitor = webviewhost.ForegroundMonitor()
		monitor, ok = webviewhost.MonitorDetails(d.monitor)
	}
	if !ok {
		return
	}
	retained := map[uint64]bool{}
	hasShown := false
	for _, id := range d.ids {
		if id != 0 {
			hasShown = true
		}
	}
	for _, c := range d.snapshot.Cards {
		retained[c.ID] = true
	}
	for id := range d.heights {
		if !retained[id] {
			delete(d.heights, id)
		}
	}
	for i, id := range d.ids {
		if id != 0 && !retained[id] {
			d.ids[i] = 0
			d.hover[i] = false
			s, role := d.surfaces[i], d.roles[i]
			_ = s.Dispatch(context.Background(), func() { role.hideNotification(s) })
		}
	}
	baseBelow := int32(0)
	if len(d.snapshot.Interactions) > 0 && !d.paused {
		ah := d.actionHeight
		if ah == 0 {
			ah = workerActionInitialHeight
		}
		baseBelow = ah + workerActionGap
	}
	if d.action != nil {
		ah := d.actionHeight
		if ah == 0 {
			ah = workerActionInitialHeight
		}
		ab := workerActionBounds(monitor.Work, monitor.DPI, ah)
		items := append([]notifwire.WorkerInteraction(nil), d.snapshot.Interactions...)
		paused, theme, locale, dpi := d.paused, d.snapshot.Theme, d.snapshot.Locale, monitor.DPI
		s, role := d.action, d.actionRole
		if err := s.Dispatch(context.Background(), func() {
			s.SetThemeLocale(theme, locale)
			role.dpi = dpi
			role.applyWorkerActions(s, items, ab, paused)
		}); err != nil {
			d.peer.Fail(err)
		}
	}
	placements := notificationStackBoundsWithBase(monitor.Work, monitor.DPI, d.snapshot.Cards, d.capacity, d.heights, baseBelow)
	for index, card := range d.snapshot.Cards {
		slot := -1
		for i, id := range d.ids {
			if id == card.ID {
				slot = i
				break
			}
		}
		if slot < 0 {
			for i, id := range d.ids {
				if id == 0 {
					slot = i
					d.ids[i] = card.ID
					break
				}
			}
		}
		if slot < 0 {
			continue
		}
		s, role := d.surfaces[slot], d.roles[slot]
		bounds := placements[index]
		paused := d.paused || index >= d.capacity
		reduced, theme, locale := d.reduced, d.snapshot.Theme, d.snapshot.Locale
		if err := s.Dispatch(context.Background(), func() {
			s.SetThemeLocale(theme, locale)
			role.dpi = monitor.DPI
			if hasShown && role.card.ID != card.ID && !reduced {
				role.revealAfter = time.Now().Add(200 * time.Millisecond)
			}
			role.applyNotification(s, card, bounds, paused, reduced)
		}); err != nil {
			d.peer.Fail(err)
		}
	}
}

func notificationBounds(work webviewhost.WindowBounds, dpi uint32, height, below int32) webviewhost.WindowBounds {
	scale := func(v int32) int32 {
		return int32((int64(v)*int64(dpi) + webviewhost.BaseDPI - 1) / webviewhost.BaseDPI)
	}
	margin := min(scale(16), max(0, (work.Right-work.Left)/8), max(0, (work.Bottom-work.Top)/8))
	w, h := min(scale(360), max(1, work.Right-work.Left-2*margin)), scale(height)
	right := work.Right - margin
	bottom := work.Bottom - margin - scale(below)
	return webviewhost.WindowBounds{Left: right - w, Right: right, Top: max(work.Top, bottom-h), Bottom: max(work.Top+1, bottom)}
}

// RefreshEnvironment implements webviewhost.PopupEnvironmentHandler.
func (d *notificationDesktop) RefreshEnvironment() {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.updateEnvironmentLocked()
	d.renderLocked()
}

func (d *notificationDesktop) updateEnvironmentLocked() {
	d.paused = d.suspended || !d.sessionVisible()
	if d.paused {
		d.hover = [notifwire.MaxVisible]bool{}
		d.emit(notifwire.Event{Kind: "hover"})
	}
	if d.monitor == 0 {
		d.monitor = webviewhost.ForegroundMonitor()
	}
	monitor, ok := webviewhost.MonitorDetails(d.monitor)
	if !ok {
		d.monitor = webviewhost.ForegroundMonitor()
		monitor, ok = webviewhost.MonitorDetails(d.monitor)
	}
	capacity := 0
	if ok {
		height := int64(monitor.Work.Bottom-monitor.Work.Top) * webviewhost.BaseDPI / int64(monitor.DPI)
		// Reserve room for the tallest accepted card; actual stacks use measured heights.
		capacity = max(0, min(notifwire.MaxVisible, int((height-32+10)/(notificationMaxHeight+10))))
	}
	var animations uint32 = 1
	webviewhost.User32DLL.NewProc("SystemParametersInfoW").Call(webviewhost.SpiGetClientAreaAnimation, 0, uintptr(unsafe.Pointer(&animations)), 0)
	var seconds uint32
	webviewhost.User32DLL.NewProc("SystemParametersInfoW").Call(webviewhost.SpiGetMessageDuration, 0, uintptr(unsafe.Pointer(&seconds)), 0)
	duration := int64(3000)
	if seconds > 5 {
		duration = min(86400000, int64(seconds)*1000)
	}
	d.capacity, d.duration, d.reduced = capacity, duration, animations == 0
	d.emit(notifwire.Event{Kind: "environment", Capacity: capacity, DurationMS: duration, Paused: d.paused})
}

// Suspend implements webviewhost.PopupEnvironmentHandler.
func (d *notificationDesktop) Suspend(paused bool) {
	d.mu.Lock()
	d.suspended = paused
	d.mu.Unlock()
	d.RefreshEnvironment()
}

func (d *notificationDesktop) setHover(slot int, value bool) {
	d.mu.Lock()
	d.hover[slot] = value
	paused := false
	for _, v := range d.hover {
		paused = paused || v
	}
	d.mu.Unlock()
	d.emit(notifwire.Event{Kind: "hover", Paused: paused})
}
