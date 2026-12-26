//go:build windows

package inputhost

import (
	"context"
	"time"
	"unsafe"

	"github.com/jackgan90/Asterhand/internal/quickinput/hostipc"
	"github.com/jackgan90/Asterhand/internal/webviewhost"
)

const activationSampleDelay = time.Second
const maxActivationTransitions = 8

type quickInputActivationTrace struct {
	report      hostipc.ActivationTrace
	send        func(*hostipc.ActivationTrace)
	timer       *time.Timer
	transitions int
}

func (s *quickInputSurface) traceHostToggle(request uint64, send func(hostipc.Message) error) {
	trace := &quickInputActivationTrace{
		report: hostipc.ActivationTrace{ReceivedMicros: time.Now().UnixMicro()},
		send: func(report *hostipc.ActivationTrace) {
			_ = send(hostipc.Message{Kind: hostipc.ActivationProgress, Request: request, Activation: report})
		},
	}
	if err := s.toggle(trace); err != nil {
		trace.report.Samples = []hostipc.ActivationSample{{Stage: hostipc.ActivationDispatchFailed, AtMicros: time.Now().UnixMicro()}}
		trace.send(&trace.report)
	}
}

func (r *quickInputRole) traceWindowActivation(s *webviewhost.Surface, active bool, related uintptr) {
	trace := r.activationTrace
	if trace == nil || trace.transitions >= maxActivationTransitions {
		return
	}
	trace.transitions++
	stage := hostipc.ActivationDeactivated
	if active {
		stage = hostipc.ActivationActivated
	}
	r.sampleActivation(s, stage, related, false)
}

func (r *quickInputRole) scheduleActivationSample(s *webviewhost.Surface) {
	trace := r.activationTrace
	if trace == nil {
		return
	}
	trace.timer = time.AfterFunc(activationSampleDelay, func() {
		_ = s.Dispatch(context.Background(), func() {
			if r.activationTrace == trace {
				r.finishActivationTrace(s, hostipc.ActivationSettled)
			}
		})
	})
}

func (r *quickInputRole) finishActivationTrace(s *webviewhost.Surface, stage hostipc.ActivationStage) {
	trace := r.activationTrace
	if trace == nil {
		return
	}
	r.sampleActivation(s, stage, 0, false)
	r.activationTrace = nil
	if trace.timer != nil {
		trace.timer.Stop()
	}
	trace.send(&trace.report)
}

func (r *quickInputRole) sampleActivation(s *webviewhost.Surface, stage hostipc.ActivationStage, related uintptr, result bool) {
	if r.activationTrace == nil {
		return
	}
	r.recordActivation(readActivationSample(s.HWND(), stage, related, result))
}

func (r *quickInputRole) recordActivation(sample hostipc.ActivationSample) {
	if trace := r.activationTrace; trace != nil {
		trace.report.Samples = append(trace.report.Samples, sample)
	}
}

func readActivationSample(hwnd uintptr, stage hostipc.ActivationStage, related uintptr, result bool) hostipc.ActivationSample {
	stamp := time.Now().UnixMicro()
	foreground, input := webviewhost.ActivationInputState()
	visible, _, _ := webviewhost.User32DLL.NewProc("IsWindowVisible").Call(hwnd)
	minimized, _, _ := webviewhost.User32DLL.NewProc("IsIconic").Call(hwnd)
	sample := hostipc.ActivationSample{
		Stage: stage, AtMicros: stamp, Window: uint64(hwnd), Foreground: uint64(foreground),
		ForegroundPID: activationWindowPID(foreground), InputTick: input, Visible: visible != 0,
		Minimized: minimized != 0, Topmost: webviewhost.WindowTopmost(hwnd), RelatedWindow: uint64(related), Result: result,
	}
	if sample.Visible && !sample.Minimized {
		switch stage {
		case hostipc.ActivationReturned, hostipc.ActivationReorderReturned, hostipc.ActivationSettled, hostipc.ActivationInterrupted:
			hit := activationCenterWindow(hwnd)
			sample.Hit, sample.HitPID, sample.HitTopmost = uint64(hit), activationWindowPID(hit), webviewhost.WindowTopmost(hit)
		}
	}
	return sample
}

func activationWindowPID(hwnd uintptr) uint32 {
	var pid uint32
	if hwnd != 0 {
		webviewhost.User32DLL.NewProc("GetWindowThreadProcessId").Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	}
	return pid
}

func activationCenterWindow(hwnd uintptr) uintptr {
	var bounds webviewhost.NativeRect
	ok, _, _ := webviewhost.User32DLL.NewProc("GetWindowRect").Call(hwnd, uintptr(unsafe.Pointer(&bounds)))
	if ok == 0 || bounds.Right <= bounds.Left || bounds.Bottom <= bounds.Top {
		return 0
	}
	x := bounds.Left + (bounds.Right-bounds.Left)/2
	y := bounds.Top + (bounds.Bottom-bounds.Top)/2
	point := uint64(uint32(x)) | uint64(uint32(y))<<32
	hit, _, _ := webviewhost.User32DLL.NewProc("WindowFromPoint").Call(uintptr(point))
	if hit == 0 {
		return 0
	}
	root, _, _ := webviewhost.User32DLL.NewProc("GetAncestor").Call(hit, 2) // GA_ROOT includes WebView2 child windows.
	if root != 0 {
		return root
	}
	return hit
}
