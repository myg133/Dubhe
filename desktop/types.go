package desktop

import "image"

type Rect struct {
	X int
	Y int
	W int
	H int
}

func (r Rect) Empty() bool {
	return r.W <= 0 || r.H <= 0
}

func (r Rect) Intersect(o Rect) Rect {
	x1 := r.X
	if o.X > x1 {
		x1 = o.X
	}
	y1 := r.Y
	if o.Y > y1 {
		y1 = o.Y
	}
	x2 := r.X + r.W
	if o.X+o.W < x2 {
		x2 = o.X + o.W
	}
	y2 := r.Y + r.H
	if o.Y+o.H < y2 {
		y2 = o.Y + o.H
	}
	if x2 <= x1 || y2 <= y1 {
		return Rect{}
	}
	return Rect{X: x1, Y: y1, W: x2 - x1, H: y2 - y1}
}

func (r Rect) Contains(x, y int) bool {
	if r.Empty() {
		return false
	}
	return x >= r.X && y >= r.Y && x < r.X+r.W && y < r.Y+r.H
}

func (r Rect) Center() (int, int) {
	return r.X + r.W/2, r.Y + r.H/2
}

func (r Rect) Array() [4]int {
	return [4]int{r.X, r.Y, r.W, r.H}
}

type RawWindow struct {
	Handle     uint64
	PID        int
	Title      string
	Rect       Rect
	ClientRect Rect
	Visible    bool
	Minimized  bool
	Cloaked    bool
}

type ProcessBasic struct {
	PID       int
	ParentPID int
	Name      string
}

type ProcessDetail struct {
	ExePath     string
	StartTimeMs int64
	SessionID   int
}

type ProcessInfo struct {
	PID         int
	ParentPID   int
	Name        string
	ExePath     string
	StartTimeMs int64
	SessionID   int
}

type Platform interface {
	ListWindows() ([]RawWindow, error)
	Processes() ([]ProcessBasic, error)
	ProcessDetail(pid int) (ProcessDetail, error)
	ForegroundWindow() (uint64, error)
	WindowAtRoot(x, y int) (uint64, error)
	CaptureScreen() (*image.RGBA, Rect, error)
	SecureDesktop() bool
	Click(x, y int, button string, count int) error
	TypeText(text string) error
	DisplayIndex(r Rect) int
	VirtualScreen() Rect
}
