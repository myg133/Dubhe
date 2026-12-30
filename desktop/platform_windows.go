package desktop

import (
	"errors"
	"image"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"
)

const (
	smXVirtualScreen  = 76
	smYVirtualScreen  = 77
	smCxVirtualScreen = 78
	smCyVirtualScreen = 79

	gwHwndNext = 2
	gaRoot     = 2

	dwmwaExtendedFrameBounds = 9
	dwmwaCloaked             = 14

	th32csSnapProcess       = 0x00000002
	processQueryLimitedInfo = 0x1000
	tokenQuery              = 0x0008
	tokenElevationClass     = 20
	desktopReadObjects      = 0x0001
	desktopSwitchDesktop    = 0x0100
	uoiName                 = 2
	srcCopy                 = 0x00CC0020
	captureBlt              = 0x40000000
	dibRgbColors            = 0
	inputMouse              = 0
	inputKeyboard           = 1
	mouseEventMove          = 0x0001
	mouseEventLeftDown      = 0x0002
	mouseEventLeftUp        = 0x0004
	mouseEventRightDown     = 0x0008
	mouseEventRightUp       = 0x0010
	mouseEventMiddleDown    = 0x0020
	mouseEventMiddleUp      = 0x0040
	mouseEventAbsolute      = 0x8000
	mouseEventVirtualDesk   = 0x4000
	keyEventKeyUp           = 0x0002
	keyEventUnicode         = 0x0004
)

var (
	user32   = syscall.NewLazyDLL("user32.dll")
	gdi32    = syscall.NewLazyDLL("gdi32.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")
	dwmapi   = syscall.NewLazyDLL("dwmapi.dll")
	advapi32 = syscall.NewLazyDLL("advapi32.dll")

	procSetProcessDpiAwarenessContext = user32.NewProc("SetProcessDpiAwarenessContext")
	procSetProcessDPIAware            = user32.NewProc("SetProcessDPIAware")
	procGetTopWindow                  = user32.NewProc("GetTopWindow")
	procGetWindow                     = user32.NewProc("GetWindow")
	procIsWindowVisible               = user32.NewProc("IsWindowVisible")
	procIsIconic                      = user32.NewProc("IsIconic")
	procGetWindowTextLengthW          = user32.NewProc("GetWindowTextLengthW")
	procGetWindowTextW                = user32.NewProc("GetWindowTextW")
	procGetWindowThreadProcessId      = user32.NewProc("GetWindowThreadProcessId")
	procGetWindowRect                 = user32.NewProc("GetWindowRect")
	procGetClientRect                 = user32.NewProc("GetClientRect")
	procClientToScreen                = user32.NewProc("ClientToScreen")
	procGetForegroundWindow           = user32.NewProc("GetForegroundWindow")
	procWindowFromPoint               = user32.NewProc("WindowFromPoint")
	procGetAncestor                   = user32.NewProc("GetAncestor")
	procGetSystemMetrics              = user32.NewProc("GetSystemMetrics")
	procGetDC                         = user32.NewProc("GetDC")
	procReleaseDC                     = user32.NewProc("ReleaseDC")
	procEnumDisplayMonitors           = user32.NewProc("EnumDisplayMonitors")
	procGetMonitorInfoW               = user32.NewProc("GetMonitorInfoW")
	procOpenInputDesktop              = user32.NewProc("OpenInputDesktop")
	procCloseDesktop                  = user32.NewProc("CloseDesktop")
	procGetUserObjectInformationW     = user32.NewProc("GetUserObjectInformationW")
	procSendInput                     = user32.NewProc("SendInput")
	procDwmGetWindowAttribute         = dwmapi.NewProc("DwmGetWindowAttribute")
	procCreateCompatibleDC            = gdi32.NewProc("CreateCompatibleDC")
	procCreateDIBSection              = gdi32.NewProc("CreateDIBSection")
	procSelectObject                  = gdi32.NewProc("SelectObject")
	procBitBlt                        = gdi32.NewProc("BitBlt")
	procDeleteObject                  = gdi32.NewProc("DeleteObject")
	procDeleteDC                      = gdi32.NewProc("DeleteDC")
	procCreateToolhelp32Snapshot      = kernel32.NewProc("CreateToolhelp32Snapshot")
	procProcess32FirstW               = kernel32.NewProc("Process32FirstW")
	procProcess32NextW                = kernel32.NewProc("Process32NextW")
	procOpenProcess                   = kernel32.NewProc("OpenProcess")
	procQueryFullProcessImageNameW    = kernel32.NewProc("QueryFullProcessImageNameW")
	procGetProcessTimes               = kernel32.NewProc("GetProcessTimes")
	procProcessIdToSessionId          = kernel32.NewProc("ProcessIdToSessionId")
	procCloseHandle                   = kernel32.NewProc("CloseHandle")
	procOpenProcessToken              = advapi32.NewProc("OpenProcessToken")
	procGetTokenInformation           = advapi32.NewProc("GetTokenInformation")
)

type winRect struct {
	Left   int32
	Top    int32
	Right  int32
	Bottom int32
}

func (r winRect) toRect() Rect {
	return Rect{X: int(r.Left), Y: int(r.Top), W: int(r.Right - r.Left), H: int(r.Bottom - r.Top)}
}

type winPoint struct {
	X int32
	Y int32
}

type winFiletime struct {
	Low  uint32
	High uint32
}

type processEntry32W struct {
	Size            uint32
	Usage           uint32
	ProcessID       uint32
	DefaultHeapID   uintptr
	ModuleID        uint32
	Threads         uint32
	ParentProcessID uint32
	PriClassBase    int32
	Flags           uint32
	ExeFile         [260]uint16
}

type bitmapInfoHeader struct {
	Size          uint32
	Width         int32
	Height        int32
	Planes        uint16
	BitCount      uint16
	Compression   uint32
	SizeImage     uint32
	XPelsPerMeter int32
	YPelsPerMeter int32
	ClrUsed       uint32
	ClrImportant  uint32
}

type monitorInfo struct {
	Size    uint32
	Monitor winRect
	Work    winRect
	Flags   uint32
}

type bitmapInfo struct {
	Header bitmapInfoHeader
	Colors [1]uint32
}

type winMouseInput struct {
	Dx        int32
	Dy        int32
	MouseData uint32
	Flags     uint32
	Time      uint32
	ExtraInfo uintptr
}

type winKeybdInput struct {
	Vk        uint16
	Scan      uint16
	Flags     uint32
	Time      uint32
	ExtraInfo uintptr
}

type winInputMouse struct {
	Type uint32
	Pad  uint32
	Mi   winMouseInput
}

type winInputKey struct {
	Type uint32
	Pad  uint32
	Ki   winKeybdInput
	Pad2 [8]byte
}

type windowsPlatform struct{}

func newWindowsPlatform() Platform {
	setDPIAwareness()
	return &windowsPlatform{}
}

func init() {
	platformFactory = func() Platform { return newWindowsPlatform() }
	elevationProbe = windowsElevated
}

func setDPIAwareness() {
	r1, _, _ := procSetProcessDpiAwarenessContext.Call(^uintptr(3))
	if r1 != 0 {
		return
	}
	_, _, _ = procSetProcessDPIAware.Call()
}

func windowsElevated() bool {
	proc, _ := syscall.GetCurrentProcess()
	var tok uintptr
	r1, _, _ := procOpenProcessToken.Call(uintptr(proc), tokenQuery, uintptr(unsafe.Pointer(&tok)))
	if r1 == 0 {
		return true
	}
	defer procCloseHandle.Call(tok)
	var elev uint32
	var retLen uint32
	r2, _, _ := procGetTokenInformation.Call(tok, tokenElevationClass, uintptr(unsafe.Pointer(&elev)), 4, uintptr(unsafe.Pointer(&retLen)))
	if r2 == 0 {
		return true
	}
	return elev != 0
}

func readWindowTitle(hwnd uintptr) string {
	n, _, _ := procGetWindowTextLengthW.Call(hwnd)
	if n == 0 || n > 1024 {
		return ""
	}
	buf := make([]uint16, n+1)
	copied, _, _ := procGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if copied == 0 {
		return ""
	}
	return syscall.UTF16ToString(buf[:copied])
}

func isWindowCloaked(hwnd uintptr) bool {
	var cloaked uint32
	r1, _, _ := procDwmGetWindowAttribute.Call(hwnd, dwmwaCloaked, uintptr(unsafe.Pointer(&cloaked)), 4)
	return r1 == 0 && cloaked != 0
}

func windowFrameRect(hwnd uintptr) winRect {
	var r winRect
	r1, _, _ := procDwmGetWindowAttribute.Call(hwnd, dwmwaExtendedFrameBounds, uintptr(unsafe.Pointer(&r)), uintptr(unsafe.Sizeof(r)))
	if r1 == 0 && r.Right > r.Left && r.Bottom > r.Top {
		return r
	}
	_, _, _ = procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&r)))
	return r
}

func windowClientRect(hwnd uintptr) winRect {
	var r winRect
	ok, _, _ := procGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&r)))
	if ok == 0 {
		return winRect{}
	}
	pt := winPoint{}
	sc, _, _ := procClientToScreen.Call(hwnd, uintptr(unsafe.Pointer(&pt)))
	if sc == 0 {
		return winRect{}
	}
	return winRect{Left: pt.X, Top: pt.Y, Right: pt.X + (r.Right - r.Left), Bottom: pt.Y + (r.Bottom - r.Top)}
}

func rawWindowFromHandle(hwnd uintptr) (RawWindow, bool) {
	vis, _, _ := procIsWindowVisible.Call(hwnd)
	visible := vis != 0
	ico, _, _ := procIsIconic.Call(hwnd)
	minimized := ico != 0
	title := readWindowTitle(hwnd)
	if !visible && !minimized && title == "" {
		return RawWindow{}, false
	}
	var pid uint32
	_, _, _ = procGetWindowThreadProcessId.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	frame := windowFrameRect(hwnd)
	client := windowClientRect(hwnd)
	return RawWindow{
		Handle: uint64(hwnd), PID: int(pid), Title: title, Rect: frame.toRect(), ClientRect: client.toRect(),
		Visible: visible, Minimized: minimized, Cloaked: isWindowCloaked(hwnd),
	}, true
}

func (p *windowsPlatform) ListWindows() ([]RawWindow, error) {
	out := make([]RawWindow, 0, 32)
	h, _, _ := procGetTopWindow.Call(0)
	for steps := 0; h != 0 && steps < 4096; steps++ {
		if rw, ok := rawWindowFromHandle(h); ok {
			out = append(out, rw)
		}
		h, _, _ = procGetWindow.Call(h, gwHwndNext)
	}
	return out, nil
}

func (p *windowsPlatform) Processes() ([]ProcessBasic, error) {
	snap, _, _ := procCreateToolhelp32Snapshot.Call(th32csSnapProcess, 0)
	if snap == 0 {
		return nil, errors.New("process snapshot failed")
	}
	defer procCloseHandle.Call(snap)
	var pe processEntry32W
	pe.Size = uint32(unsafe.Sizeof(pe))
	ok, _, _ := procProcess32FirstW.Call(snap, uintptr(unsafe.Pointer(&pe)))
	if ok == 0 {
		return nil, errors.New("process snapshot iterate failed")
	}
	out := make([]ProcessBasic, 0, 128)
	for {
		out = append(out, ProcessBasic{
			PID: int(pe.ProcessID), ParentPID: int(pe.ParentProcessID), Name: syscall.UTF16ToString(pe.ExeFile[:]),
		})
		pe.Size = uint32(unsafe.Sizeof(pe))
		next, _, _ := procProcess32NextW.Call(snap, uintptr(unsafe.Pointer(&pe)))
		if next == 0 {
			break
		}
	}
	return out, nil
}

func filetimeToUnixMs(ft winFiletime) int64 {
	ticks := int64(ft.High)<<32 | int64(ft.Low)
	return ticks/10000 - 11644473600000
}

func (p *windowsPlatform) ProcessDetail(pid int) (ProcessDetail, error) {
	if pid <= 0 {
		return ProcessDetail{}, errors.New("invalid pid")
	}
	h, _, _ := procOpenProcess.Call(processQueryLimitedInfo, 0, uintptr(uint32(pid)))
	if h == 0 {
		return ProcessDetail{}, errors.New("open process failed")
	}
	defer procCloseHandle.Call(h)
	buf := make([]uint16, 1024)
	size := uint32(len(buf))
	ok, _, _ := procQueryFullProcessImageNameW.Call(h, 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)))
	if ok == 0 || size == 0 || size > uint32(len(buf)) {
		return ProcessDetail{}, errors.New("process image path unavailable")
	}
	var creation, exitTime, kernelTime, userTime winFiletime
	tok, _, _ := procGetProcessTimes.Call(h, uintptr(unsafe.Pointer(&creation)), uintptr(unsafe.Pointer(&exitTime)), uintptr(unsafe.Pointer(&kernelTime)), uintptr(unsafe.Pointer(&userTime)))
	if tok == 0 {
		return ProcessDetail{}, errors.New("process times unavailable")
	}
	var sid uint32
	_, _, _ = procProcessIdToSessionId.Call(uintptr(uint32(pid)), uintptr(unsafe.Pointer(&sid)))
	return ProcessDetail{ExePath: syscall.UTF16ToString(buf[:size]), StartTimeMs: filetimeToUnixMs(creation), SessionID: int(sid)}, nil
}

func (p *windowsPlatform) ForegroundWindow() (uint64, error) {
	h, _, _ := procGetForegroundWindow.Call()
	return uint64(h), nil
}

func (p *windowsPlatform) WindowAtRoot(x, y int) (uint64, error) {
	packed := uintptr(uint32(int32(x))) | uintptr(uint32(int32(y)))<<32
	h, _, _ := procWindowFromPoint.Call(packed)
	if h == 0 {
		return 0, errors.New("no window at point")
	}
	root, _, _ := procGetAncestor.Call(h, gaRoot)
	if root == 0 {
		root = h
	}
	return uint64(root), nil
}

func (p *windowsPlatform) VirtualScreen() Rect {
	x, _, _ := procGetSystemMetrics.Call(smXVirtualScreen)
	y, _, _ := procGetSystemMetrics.Call(smYVirtualScreen)
	w, _, _ := procGetSystemMetrics.Call(smCxVirtualScreen)
	h, _, _ := procGetSystemMetrics.Call(smCyVirtualScreen)
	return Rect{X: int(int32(x)), Y: int(int32(y)), W: int(int32(w)), H: int(int32(h))}
}

func (p *windowsPlatform) CaptureScreen() (*image.RGBA, Rect, error) {
	vs := p.VirtualScreen()
	if vs.W <= 0 || vs.H <= 0 || vs.W > 8192 || vs.H > 8192 {
		return nil, Rect{}, errors.New("invalid virtual screen")
	}
	screenDC, _, _ := procGetDC.Call(0)
	if screenDC == 0 {
		return nil, Rect{}, errors.New("screen dc unavailable")
	}
	defer procReleaseDC.Call(0, screenDC)
	memDC, _, _ := procCreateCompatibleDC.Call(screenDC)
	if memDC == 0 {
		return nil, Rect{}, errors.New("memory dc unavailable")
	}
	defer procDeleteDC.Call(memDC)
	bmi := bitmapInfo{Header: bitmapInfoHeader{Size: uint32(unsafe.Sizeof(bitmapInfoHeader{})), Width: int32(vs.W), Height: -int32(vs.H), Planes: 1, BitCount: 32, Compression: 0}}
	var bits unsafe.Pointer
	bmp, _, _ := procCreateDIBSection.Call(screenDC, uintptr(unsafe.Pointer(&bmi)), dibRgbColors, uintptr(unsafe.Pointer(&bits)), 0, 0)
	if bmp == 0 || bits == nil {
		return nil, Rect{}, errors.New("dib section unavailable")
	}
	defer procDeleteObject.Call(bmp)
	old, _, _ := procSelectObject.Call(memDC, bmp)
	blt, _, _ := procBitBlt.Call(memDC, 0, 0, uintptr(vs.W), uintptr(vs.H), screenDC, uintptr(int(vs.X)), uintptr(int(vs.Y)), uintptr(srcCopy|captureBlt))
	_, _, _ = procSelectObject.Call(memDC, old)
	if blt == 0 {
		return nil, Rect{}, errors.New("bitblt failed")
	}
	total := vs.W * vs.H * 4
	raw := unsafe.Slice((*byte)(bits), total)
	img := image.NewRGBA(image.Rect(0, 0, vs.W, vs.H))
	for i := 0; i < vs.W*vs.H; i++ {
		img.Pix[i*4] = raw[i*4+2]
		img.Pix[i*4+1] = raw[i*4+1]
		img.Pix[i*4+2] = raw[i*4]
		img.Pix[i*4+3] = 255
	}
	return img, vs, nil
}

func (p *windowsPlatform) SecureDesktop() bool {
	h, _, _ := procOpenInputDesktop.Call(0, 0, desktopReadObjects|desktopSwitchDesktop)
	if h == 0 {
		return true
	}
	defer procCloseDesktop.Call(h)
	buf := make([]uint16, 128)
	var needed uint32
	ok, _, _ := procGetUserObjectInformationW.Call(h, uoiName, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)*2), uintptr(unsafe.Pointer(&needed)))
	if ok == 0 {
		return true
	}
	name := syscall.UTF16ToString(buf)
	return !strings.EqualFold(name, "Default")
}

func normalizeAbsolute(pos, origin, size int) int32 {
	if size <= 1 {
		return 0
	}
	v := int64(pos-origin) * 65535 / int64(size-1)
	if v < 0 {
		v = 0
	}
	if v > 65535 {
		v = 65535
	}
	return int32(v)
}

func mouseButtonFlags(button string) (uint32, uint32) {
	switch button {
	case "right":
		return mouseEventRightDown, mouseEventRightUp
	case "middle":
		return mouseEventMiddleDown, mouseEventMiddleUp
	default:
		return mouseEventLeftDown, mouseEventLeftUp
	}
}

func sendMouseInput(dx, dy int32, flags uint32) error {
	in := winInputMouse{Type: inputMouse, Mi: winMouseInput{Dx: dx, Dy: dy, Flags: flags}}
	r1, _, _ := procSendInput.Call(1, uintptr(unsafe.Pointer(&in)), unsafe.Sizeof(in))
	if r1 != 1 {
		return errors.New("sendinput mouse failed")
	}
	return nil
}

func (p *windowsPlatform) Click(sx, sy int, button string, count int) error {
	vs := p.VirtualScreen()
	nx := normalizeAbsolute(sx, vs.X, vs.W)
	ny := normalizeAbsolute(sy, vs.Y, vs.H)
	if err := sendMouseInput(nx, ny, mouseEventMove|mouseEventAbsolute|mouseEventVirtualDesk); err != nil {
		return err
	}
	time.Sleep(25 * time.Millisecond)
	down, up := mouseButtonFlags(button)
	for i := 0; i < count; i++ {
		if err := sendMouseInput(0, 0, down); err != nil {
			return err
		}
		time.Sleep(15 * time.Millisecond)
		if err := sendMouseInput(0, 0, up); err != nil {
			return err
		}
		time.Sleep(40 * time.Millisecond)
	}
	return nil
}

func sendKeyInput(unit uint16, flags uint32) error {
	in := winInputKey{Type: inputKeyboard, Ki: winKeybdInput{Scan: unit, Flags: flags}}
	r1, _, _ := procSendInput.Call(1, uintptr(unsafe.Pointer(&in)), unsafe.Sizeof(in))
	if r1 != 1 {
		return errors.New("sendinput keyboard failed")
	}
	return nil
}

func (p *windowsPlatform) TypeText(text string) error {
	units := utf16.Encode([]rune(text))
	for _, u := range units {
		if err := sendKeyInput(u, keyEventUnicode); err != nil {
			return err
		}
		if err := sendKeyInput(u, keyEventUnicode|keyEventKeyUp); err != nil {
			return err
		}
		time.Sleep(3 * time.Millisecond)
	}
	return nil
}

type monitorEnumCtx struct {
	monitors []Rect
}

var (
	enumMonitorMu  sync.Mutex
	enumMonitorAcc monitorEnumCtx
)

var enumMonitorsCB = syscall.NewCallback(func(hmon uintptr, hdc uintptr, lprect uintptr, lparam uintptr) uintptr {
	mi := monitorInfo{Size: uint32(unsafe.Sizeof(monitorInfo{}))}
	ok, _, _ := procGetMonitorInfoW.Call(hmon, uintptr(unsafe.Pointer(&mi)))
	if ok != 0 {
		enumMonitorAcc.monitors = append(enumMonitorAcc.monitors, mi.Monitor.toRect())
	}
	return 1
})

func (p *windowsPlatform) DisplayIndex(r Rect) int {
	if r.Empty() {
		return 0
	}
	enumMonitorMu.Lock()
	enumMonitorAcc = monitorEnumCtx{}
	_, _, _ = procEnumDisplayMonitors.Call(0, 0, enumMonitorsCB, 0)
	monitors := append([]Rect(nil), enumMonitorAcc.monitors...)
	enumMonitorMu.Unlock()
	cx, cy := r.Center()
	for i, m := range monitors {
		if m.Contains(cx, cy) {
			return i + 1
		}
	}
	if len(monitors) > 0 {
		return 1
	}
	return 0
}
