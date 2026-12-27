package webviewhost

import "testing"

func TestCompactHeightRangeAndWorkArea(t *testing.T) {
	work := WindowBounds{0, 0, 1920, 2160}
	for _, height := range []int{MinimumSurfaceHeight, 178, 431, 760, MaximumSurfaceHeight} {
		if !ValidSurfaceHeight(height) {
			t.Fatalf("rejected usable height %d", height)
		}
		bounds := FitWindow(work, 144, height, nil)
		if bounds.Bottom-bounds.Top != Scaled(int32(height), 144) {
			t.Fatalf("height %d was not respected: %+v", height, bounds)
		}
	}
	for _, height := range []int{-1, 0, MinimumSurfaceHeight - 1, MaximumSurfaceHeight + 1} {
		if ValidSurfaceHeight(height) {
			t.Fatalf("accepted invalid height %d", height)
		}
	}
	for _, height := range []int{0, 178, 431, 760, 10000} {
		bounds := FitWindow(WindowBounds{0, 0, 340, 210}, 192, height, nil)
		if bounds.Bottom > 210 || bounds.Right > 340 || bounds.Top < 0 || bounds.Left < 0 {
			t.Fatalf("clamped compact layout outside work area: %+v", bounds)
		}
	}
}

func TestWindowPlacementPreservesDragAcrossResizeAndDPI(t *testing.T) {
	work := WindowBounds{-1920, 0, 0, 1080}
	origin := WindowPoint{-1800, 80}
	compact := FitWindow(work, 96, 240, &origin)
	expanded := FitWindow(work, 96, 760, &origin)
	if compact.Left != expanded.Left || compact.Top != expanded.Top {
		t.Fatal("resize moved the user's anchor")
	}
	saved := RememberWindow(work, 96, compact)
	other := WindowBounds{0, 60, 2560, 1500}
	point := saved.Point(other, 144)
	if point != (WindowPoint{180, 180}) {
		t.Fatal("DPI-relative restoration", point)
	}
	clamped := FitWindow(WindowBounds{0, 0, 320, 240}, 192, 760, &origin)
	if clamped.Left < 0 || clamped.Top < 0 || clamped.Right > 320 || clamped.Bottom > 240 {
		t.Fatal("off-screen window", clamped)
	}
	if clamped.Right <= clamped.Left || clamped.Bottom <= clamped.Top {
		t.Fatal("empty layout")
	}
}

func TestWindowPlacementKeepsVisibleControlsOnWorkAreaChanges(t *testing.T) {
	for _, work := range []WindowBounds{{0, 40, 1920, 1080}, {-1280, -720, 0, 0}, {0, 0, 1, 1}} {
		for _, dpi := range []uint32{0, 96, 144, 192} {
			for _, origin := range []*WindowPoint{nil, {-100000, -100000}, {100000, 100000}} {
				bounds := FitWindow(work, dpi, 760, origin)
				if bounds.Left < work.Left || bounds.Top < work.Top || bounds.Right > work.Right || bounds.Bottom > work.Bottom {
					t.Fatalf("window outside work area: %+v %+v", work, bounds)
				}
			}
		}
	}
}

func TestDefaultAnchorStableAcrossHeightsAndWorkAreaClamp(t *testing.T) {
	tall := WindowBounds{0, 0, 3840, 2088}
	compact := FitWindow(tall, 144, InitialSurfaceHeight, nil)
	grown := FitWindow(tall, 144, 320, nil)
	expanded := FitWindow(tall, 144, 760, nil)
	if compact.Left != grown.Left || compact.Top != grown.Top || compact.Left != expanded.Left || compact.Top != expanded.Top {
		t.Fatalf("default anchor shifted across heights: compact=%+v grown=%+v expanded=%+v", compact, grown, expanded)
	}

	customCompact := FitSizedWindow(tall, 144, 900, 240, nil)
	customExpanded := FitSizedWindow(tall, 144, 900, 760, nil)
	if customCompact.Left != customExpanded.Left || customCompact.Top != customExpanded.Top {
		t.Fatalf("custom width default anchor shifted across heights: compact=%+v expanded=%+v", customCompact, customExpanded)
	}

	// On shorter displays, expanded height clamps into the work area
	// deterministically and collapsing restores the default compact anchor.
	short := WindowBounds{0, 0, 1920, 1032}
	shortCompact := FitWindow(short, 96, InitialSurfaceHeight, nil)
	shortExpanded := FitWindow(short, 96, 760, nil)
	if shortExpanded.Bottom > short.Bottom-8 || shortExpanded.Top < short.Top+8 {
		t.Fatalf("expanded window escaped short work area: %+v", shortExpanded)
	}
	if again := FitWindow(short, 96, 760, nil); again != shortExpanded {
		t.Fatalf("expanded show bounds were not deterministic: %+v != %+v", again, shortExpanded)
	}
	if restored := FitWindow(short, 96, InitialSurfaceHeight, nil); restored != shortCompact {
		t.Fatalf("collapse did not restore default compact anchor: %+v != %+v", restored, shortCompact)
	}
}
