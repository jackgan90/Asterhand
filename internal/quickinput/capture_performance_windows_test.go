//go:build windows

package quickinput

import (
	"fmt"
	"os"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Run alone on an unlocked interactive desktop. Shows the real editor over a
// synthetic 4K source, without reading the desktop or sending system input.
// Timings start inside the host, excluding the hotkey, process launch and IPC.
func TestCapturePerformance4K(t *testing.T) {
	if os.Getenv("ASTERHAND_DESKTOP_TEST") != "1" || os.Getenv("ASTERHAND_CAPTURE_PERF") != "1" {
		t.Skip("requires ASTERHAND_DESKTOP_TEST=1 and ASTERHAND_CAPTURE_PERF=1")
	}
	requireNativeDesktop(t)
	h := &captureHost{
		peer: &hostPeer{ctx: t.Context(), out: make(chan hostDelivery, 128), failures: make(chan error, 1)},
		home: t.TempDir(), theme: "star", locale: "zh-CN",
		events: make(chan captureEvent, 16), pins: newPinCollection(t.Context()), pressure: watchCaptureMemory(),
	}
	defer h.pressure.close()
	defer h.release()
	source := capturePerfSource(t)
	base := capturePerfMemory(t, "baseline", 0)
	if len(base.samples) != 1 {
		t.Fatal("run this test alone to isolate its WebView2 processes")
	}
	cold := source.open(t, h, 1)
	s := h.editor
	var version string
	surfaceSync(t, s, func() { version = s.version })
	t.Logf("Windows build %d, %s/%s, WebView2 %s, 3840x2160 memory DC", windows.RtlGetVersion().BuildNumber, runtime.Version(), runtime.GOARCH, version)
	capturePerfMemory(t, "cold-visible", base.private)
	capturePerfCancel(t, h)
	// Do not wait for navigation, suspension or even a log write before reopening.
	reopen := source.open(t, h, 2)
	capturePerfCancel(t, h)
	capturePerfSuspended(t, s)
	capturePerfReport(t, "cold", []capturePerfTiming{cold})
	capturePerfReport(t, "immediate-reopen", []capturePerfTiming{reopen})
	warm := make([]capturePerfTiming, 50)
	for i := range warm {
		warm[i] = source.open(t, h, i+3)
		if (i+1)%10 == 0 {
			capturePerfMemory(t, fmt.Sprintf("warm-%d-visible", i+1), base.private)
		}
		capturePerfCancel(t, h)
		capturePerfSuspended(t, s)
	}
	capturePerfReport(t, "warm-after-suspend", warm)
	capturePerfIdle(t, h, base)
	resume := source.open(t, h, len(warm)+3)
	capturePerfCancel(t, h)
	capturePerfSuspended(t, s)
	capturePerfReport(t, "resume-after-40s", []capturePerfTiming{resume})
	h.release()
	select {
	case err := <-h.peer.failures:
		t.Fatal(err)
	default:
	}
	if cost := processTreeCost(); cost.Count != base.Count {
		t.Fatalf("browser cleanup: processes=%d, baseline=%d", cost.Count, base.Count)
	}
}

type capturePerfDesktop struct {
	dc      uintptr
	data    []byte
	display captureDisplay
}

func capturePerfSource(t *testing.T) capturePerfDesktop {
	t.Helper()
	// CreateCompatibleDC(NULL) is owned by its calling thread. Keep the source
	// live and touched for all samples including baseline, outside the timings.
	runtime.LockOSThread()
	t.Cleanup(runtime.UnlockOSThread)
	dc, _, _ := captureGDI.NewProc("CreateCompatibleDC").Call(0)
	if dc == 0 {
		t.Fatal("create memory DC")
	}
	t.Cleanup(func() { captureGDI.NewProc("DeleteDC").Call(dc) })
	const w, h = 3840, 2160
	var header [40]byte
	dibHeader(header[:], w, -h)
	var pixels *byte
	bitmap, _, _ := captureGDI.NewProc("CreateDIBSection").Call(dc, uintptr(unsafe.Pointer(&header)), 0, uintptr(unsafe.Pointer(&pixels)), 0, 0)
	if bitmap == 0 || pixels == nil {
		t.Fatal("create synthetic DIB")
	}
	t.Cleanup(func() { captureGDI.NewProc("DeleteObject").Call(bitmap) })
	old, _, _ := captureGDI.NewProc("SelectObject").Call(dc, bitmap)
	if old == 0 || old == ^uintptr(0) {
		t.Fatal("select synthetic DIB")
	}
	t.Cleanup(func() { captureGDI.NewProc("SelectObject").Call(dc, old) })
	data := unsafe.Slice(pixels, 4*w*h)
	for i := 0; i < len(data); i += 4 {
		data[i], data[i+1], data[i+2], data[i+3] = byte(i>>5), byte(i>>8), byte(i>>16), 255
	}
	return capturePerfDesktop{dc, data, captureDisplay{0, 0, w, h, 96}}
}

type capturePerfTiming struct {
	shared                                 bool
	flush, copy, open, ready, frames, drag time.Duration
}

func capturePerfFlush(t *testing.T) {
	t.Helper()
	if hr, _, _ := dwmDLL.NewProc("DwmFlush").Call(); int32(hr) < 0 {
		t.Fatalf("DwmFlush HRESULT %#x", hr)
	}
}

func (d capturePerfDesktop) open(t *testing.T, h *captureHost, round int) capturePerfTiming {
	t.Helper()
	// A different red value for each round catches stale pages and old pixels.
	d.data[0], d.data[1], d.data[2] = 45, 90, byte(round)
	previous := h.editor
	frame := captureFrame{bounds: d.display.bounds(), displays: []captureDisplay{d.display}, mime: "image/bmp"}
	j := h.newJob(fmt.Sprintf("perf-%d", round), "screen", "")
	start := time.Now()
	capturePerfFlush(t)
	flushed := time.Now()
	frame.pixels = copyDesktopRects(d.dc, frame.bounds, frame.displays, nil)
	copied := time.Now()
	if len(frame.pixels) != len(d.data)+54 {
		t.Fatal("copy synthetic 4K frame")
	}
	h.openFrame(frame)
	s := j.screen
	if s == nil || h.active != j || previous != nil && previous != s {
		t.Fatalf("round %d: editor unavailable or rebuilt", round)
	}
	select {
	case err := <-j.ready:
		if err != nil {
			t.Fatal(err)
		}
		j.ready = nil
	case e := <-h.events:
		t.Fatalf("round %d: unexpected %s", round, e.action)
	case <-s.done:
		t.Fatal("editor closed before ready")
	case <-time.After(12 * time.Second):
		t.Fatalf("round %d: editor timeout", round)
	}
	ready := time.Now()
	// Two visible animation frames and a compositor flush give a separate
	// observation point. This includes script round trips, not physical scanout.
	if evaluate(t, s, `(() => {
		if ('__capturePaint' in window) return false;
		window.__capturePaint = false;
		requestAnimationFrame(() => requestAnimationFrame(() => {
			window.__capturePaint = document.visibilityState === 'visible';
		}));
		return true;
	})()`) != "true" {
		t.Fatal("expected a fresh document")
	}
	for evaluate(t, s, "window.__capturePaint") != "true" {
		if time.Since(ready) > 3*time.Second {
			t.Fatal("no visible animation frames")
		}
		time.Sleep(time.Millisecond)
	}
	capturePerfFlush(t)
	frames := time.Now()
	if state := experienceState(t, s); !state.visible || state.minimized {
		t.Fatal("ready editor not visible")
	}
	drag := time.Now()
	if evaluate(t, s, captureTestDrag(260, 140)) != "true" {
		t.Fatal("first in-page drag did not create a selection")
	}
	dragTime := time.Since(drag)
	kind := evaluate(t, s, fmt.Sprintf(capturePerfPixel, round))
	if kind != `"canvas"` && kind != `"bmp"` {
		t.Fatalf("round %d: missing or stale 4K image", round)
	}
	return capturePerfTiming{
		shared: kind == `"canvas"`, flush: flushed.Sub(start), copy: copied.Sub(flushed),
		open: ready.Sub(copied), ready: ready.Sub(start), frames: frames.Sub(start), drag: dragTime,
	}
}

// Dispatch to this WebView's document only. Synthetic events have no OS
// pointer to capture, as in TestCaptureNativeDesktopCrop.
func captureTestDrag(x, y int) string {
	return fmt.Sprintf(`(() => {
	const surface = document.querySelector('#surface');
	if (document.elementFromPoint(20, 20) !== surface || !document.querySelector('#dock').hidden) return false;
	surface.setPointerCapture = () => {};
	const send = (kind, x, y) => surface.dispatchEvent(new PointerEvent(kind, {
		pointerId: 1, button: 0, isPrimary: true, bubbles: true, clientX: x, clientY: y,
	}));
	send('pointerdown', 20, 20);
	send('pointermove', %[1]d, %[2]d);
	send('pointerup', %[1]d, %[2]d);
	delete surface.setPointerCapture;
	return !document.querySelector('#dock').hidden && document.querySelector('#frame').offsetWidth > 0;
})()`, x, y)
}

const capturePerfPixel = `(() => {
	const pic = document.querySelector('#surface > img, #surface > canvas:not(#drawing)');
	if (!pic || !pic.getClientRects().length || (pic.naturalWidth || pic.width) !== 3840 ||
		(pic.naturalHeight || pic.height) !== 2160) return false;
	const probe = document.createElement('canvas');
	probe.width = probe.height = 1;
	const ctx = probe.getContext('2d');
	ctx.drawImage(pic, 0, 0, 1, 1, 0, 0, 1, 1);
	const [r, g, b, a] = ctx.getImageData(0, 0, 1, 1).data;
	if (r !== %d || g !== 90 || b !== 45 || a !== 255) return false;
	return pic.tagName === 'CANVAS' ? 'canvas' : 'bmp';
})()`

func capturePerfCancel(t *testing.T, h *captureHost) {
	t.Helper()
	j := h.active
	h.finish("")
	if h.active != nil || h.editor != j.screen {
		t.Fatal("cancel discarded the editor")
	}
	select {
	case e := <-h.events:
		t.Fatalf("unexpected editor event %s", e.action)
	case err := <-h.peer.failures:
		t.Fatal(err)
	default:
	}
	select {
	case item := <-h.peer.out:
		if p := item.message.Capture; p == nil || p.Op != "end" || p.ID != j.id {
			t.Fatal("unexpected host response")
		}
	default:
		t.Fatal("missing cancellation acknowledgement")
	}
}

func capturePerfSuspended(t *testing.T, s *nativeSurface) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); ; {
		var clean bool
		var suspended int32
		var err error
		surfaceSync(t, s, func() {
			visible, _, _ := uiDLL.NewProc("IsWindowVisible").Call(s.hwnd.Load())
			c := s.capture
			clean = visible == 0 && !s.pageInitialized && c.id == "" && c.frame.pixels == nil && c.stream.data == nil
			if !clean || !s.documentReady {
				return
			}
			// ICoreWebView2_3::get_IsSuspended, independent of TrySuspend's callback.
			var ext *comRef
			ext, err = s.core.query("{A0D6DF20-3B92-416D-AA0C-437A9C727857}")
			if err == nil {
				err = ext.call(70, uintptr(unsafe.Pointer(&suspended)))
				ext.release()
			}
		})
		if !clean || err != nil {
			t.Fatalf("empty hidden editor=%v, suspension query=%v", clean, err)
		}
		if suspended != 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("WebView2 did not suspend on the empty page")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func capturePerfReport(t *testing.T, label string, samples []capturePerfTiming) {
	t.Helper()
	var shared int
	var columns [6][]time.Duration
	for _, s := range samples {
		if s.shared {
			shared++
		}
		for i, v := range [...]time.Duration{s.flush, s.copy, s.open, s.ready, s.frames, s.drag} {
			columns[i] = append(columns[i], v)
		}
	}
	names := [...]string{"pre_flush", "copy", "open_to_ready", "start_to_ready", "start_to_2raf_flush", "in_page_drag"}
	var parts []string
	for i, values := range columns {
		slices.Sort(values)
		n := len(values)
		median := (values[(n-1)/2] + values[n/2]) / 2
		p95 := values[(95*n-1)/100] // nearest rank
		v := fmt.Sprintf("%s=%.2f", names[i], median.Seconds()*1000)
		if n > 1 {
			v += fmt.Sprintf("/%.2f", p95.Seconds()*1000)
		}
		parts = append(parts, v)
	}
	t.Logf("%s n=%d shared=%d bmp=%d ms (single or p50/p95) %s", label, len(samples), shared, len(samples)-shared, strings.Join(parts, " "))
}

type capturePerfSnapshot struct {
	processCost
	private int64
	at      time.Time
}

// GetProcessMemoryInfo's PrivateUsage is commit. Read EX2's additional
// PrivateWorkingSetSize separately. Never silently substitute total WS.
func capturePerfMemory(t *testing.T, label string, baseline int64) capturePerfSnapshot {
	t.Helper()
	cost := capturePerfSnapshot{processCost: processTreeCost(), at: time.Now()}
	if cost.Count != len(cost.samples) || cost.Count == 0 || baseline != 0 && cost.Count < 2 {
		t.Fatalf("%s: incomplete process tree, processes=%d CPU samples=%d", label, cost.Count, len(cost.samples))
	}
	var hostPrivate, hostCommit int64
	var ws, handles, gdi uint64
	info := windows.NewLazySystemDLL("psapi.dll").NewProc("GetProcessMemoryInfo")
	for id := range cost.samples {
		h, err := windows.OpenProcess(windows.PROCESS_QUERY_INFORMATION|windows.PROCESS_VM_READ, false, id)
		if err != nil {
			t.Fatal(err)
		}
		var m struct {
			size, faults                                            uint32
			peakWS, ws, peakPaged, paged, peakNonPaged, nonPaged    uintptr
			pagefile, peakPagefile, commit, privateWS, sharedCommit uintptr
		}
		m.size = uint32(unsafe.Sizeof(m))
		m.privateWS = ^uintptr(0)
		ok, _, err := info.Call(uintptr(h), uintptr(unsafe.Pointer(&m)), uintptr(m.size))
		var count uint32
		counted, _, _ := captureKernel.NewProc("GetProcessHandleCount").Call(uintptr(h), uintptr(unsafe.Pointer(&count)))
		objects, _, _ := uiDLL.NewProc("GetGuiResources").Call(uintptr(h), 0)
		windows.CloseHandle(h)
		if ok == 0 || m.size != uint32(unsafe.Sizeof(m)) || m.privateWS > m.ws || counted == 0 {
			t.Fatalf("%s: process counters unavailable (requires PROCESS_MEMORY_COUNTERS_EX2): %v", label, err)
		}
		if id == uint32(os.Getpid()) {
			hostPrivate, hostCommit = int64(m.privateWS), int64(m.commit)
		}
		cost.private += int64(m.privateWS)
		ws += uint64(m.ws)
		handles += uint64(count)
		gdi += uint64(objects)
	}
	if hostPrivate == 0 {
		t.Fatal("missing host private working set")
	}
	if baseline == 0 {
		baseline = cost.private
	}
	const mib = 1 << 20
	var heap runtime.MemStats
	runtime.ReadMemStats(&heap)
	t.Logf("%s processes=%d handles=%d GDI=%d MiB commit=%.1f (host=%.1f Go_heap=%.1f) total_WS_sum=%.1f private_WS=%.1f (host=%.1f children=%.1f) added_private_WS=%.1f",
		label, cost.Count, handles, gdi, float64(cost.Commit)/mib, float64(hostCommit)/mib, float64(heap.HeapAlloc)/mib, float64(ws)/mib, float64(cost.private)/mib,
		float64(hostPrivate)/mib, float64(cost.private-hostPrivate)/mib, float64(cost.private-baseline)/mib)
	return cost
}

func capturePerfIdle(t *testing.T, h *captureHost, base capturePerfSnapshot) {
	t.Helper()
	start := h.idleSince
	s := h.editor
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	var before capturePerfSnapshot
	for second := 1; second <= 40; second++ {
		select {
		case e := <-h.events:
			t.Fatalf("unexpected idle event %s", e.action)
		case <-s.done:
			t.Fatal("editor closed while idle")
		case now := <-ticker.C:
			h.maintain(now)
		}
		if h.editor != s {
			t.Fatal("idle editor was reclaimed during measurement")
		}
		if second != 1 && second != 15 && second != 40 {
			continue
		}
		capturePerfSuspended(t, s)
		after := capturePerfMemory(t, fmt.Sprintf("suspended-%.2fs", time.Since(start).Seconds()), base.private)
		t.Logf("added_commit=%.1f MiB", float64(int64(after.Commit)-int64(base.Commit))/(1<<20))
		if second == 40 {
			var cpu uint64
			for id, value := range after.samples {
				if old, ok := before.samples[id]; ok && value >= old {
					cpu += value - old
				} else {
					t.Log("idle CPU unavailable: process tree changed")
					return
				}
			}
			if before.Count == after.Count {
				t.Logf("idle CPU 15-40s=%.3f%% of one core", float64(cpu)/1e7/after.at.Sub(before.at).Seconds()*100)
			} else {
				t.Log("idle CPU unavailable: process tree changed")
			}
		}
		before = after
	}
}
