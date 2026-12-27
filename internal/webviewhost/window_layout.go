package webviewhost

// Layout uses device-independent saved offsets and an adapter-provided work
// area. OS handles and moving/activation protocols stay in the native adapter.
type WindowBounds struct{ Left, Top, Right, Bottom int32 }
type WindowPoint struct{ X, Y int32 }
type WindowPlacement struct{ X, Y int32 }

const (
	BaseDPI              = 96
	MinimumSurfaceHeight = 128 // DIP; below the full one-line chrome, above an unusable request.
	MaximumSurfaceHeight = 800
	InitialSurfaceHeight = 180
)

func ValidSurfaceHeight(height int) bool {
	return height >= MinimumSurfaceHeight && height <= MaximumSurfaceHeight
}

func Scaled(value int32, dpi uint32) int32 {
	return int32(int64(value) * int64(dpi) / BaseDPI)
}

func FitWindow(work WindowBounds, dpi uint32, height int, origin *WindowPoint) WindowBounds {
	return FitSizedWindow(work, dpi, 680, min(MaximumSurfaceHeight, height), origin)
}

func FitSizedWindow(work WindowBounds, dpi uint32, widthDIP, height int, origin *WindowPoint) WindowBounds {
	if dpi == 0 {
		dpi = BaseDPI
	}
	marginX := min(Scaled(8, dpi), max(0, (work.Right-work.Left-1)/2))
	marginY := min(Scaled(8, dpi), max(0, (work.Bottom-work.Top-1)/2))
	width := min(Scaled(int32(widthDIP), dpi), max(1, work.Right-work.Left-2*marginX))
	h := min(Scaled(int32(max(MinimumSurfaceHeight, height)), dpi), max(1, work.Bottom-work.Top-2*marginY))
	// Anchor default vertical placement to the initial compact height so
	// expand/collapse and hide/show keep the same top edge until dragged.
	anchorH := min(Scaled(InitialSurfaceHeight, dpi), max(1, work.Bottom-work.Top-2*marginY))
	x := work.Left + (work.Right-work.Left-width)/2
	y := work.Top + (work.Bottom-work.Top-anchorH)/3
	if origin != nil {
		x, y = origin.X, origin.Y
	}
	x = max(work.Left+marginX, min(x, work.Right-marginX-width))
	y = max(work.Top+marginY, min(y, work.Bottom-marginY-h))
	return WindowBounds{x, y, x + width, y + h}
}

func RememberWindow(work WindowBounds, dpi uint32, bounds WindowBounds) WindowPlacement {
	if dpi == 0 {
		dpi = BaseDPI
	}
	return WindowPlacement{
		X: int32(int64(bounds.Left-work.Left) * BaseDPI / int64(dpi)),
		Y: int32(int64(bounds.Top-work.Top) * BaseDPI / int64(dpi)),
	}
}

func (p WindowPlacement) Point(work WindowBounds, dpi uint32) WindowPoint {
	if dpi == 0 {
		dpi = BaseDPI
	}
	return WindowPoint{X: work.Left + Scaled(p.X, dpi), Y: work.Top + Scaled(p.Y, dpi)}
}
