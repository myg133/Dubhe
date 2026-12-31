package scaffold

const uiDesktopPlatformGo = `package anchor

import (
	"errors"
	"image"
)

type desktopUnsupportedPlatform struct{}

func (desktopUnsupportedPlatform) fail() error {
	return desktopErr(DesktopReasonDesktopUnavailable, "platform desktop adapter unavailable")
}

func (u desktopUnsupportedPlatform) ListWindows() ([]DesktopRawWindow, error) { return nil, u.fail() }
func (u desktopUnsupportedPlatform) Processes() ([]DesktopProcessBasic, error) {
	return nil, u.fail()
}
func (u desktopUnsupportedPlatform) ProcessDetail(int) (DesktopProcessDetail, error) {
	return DesktopProcessDetail{}, u.fail()
}
func (u desktopUnsupportedPlatform) ForegroundWindow() (uint64, error) { return 0, u.fail() }
func (u desktopUnsupportedPlatform) CaptureScreen() (*image.RGBA, DesktopRect, error) {
	return nil, DesktopRect{}, u.fail()
}
func (u desktopUnsupportedPlatform) SecureDesktop() bool         { return false }
func (u desktopUnsupportedPlatform) Displays() []DesktopRect     { return nil }
func (u desktopUnsupportedPlatform) CurrentSessionID() (int, error) { return 0, u.fail() }
func (u desktopUnsupportedPlatform) CurrentSecurity() (DesktopProcessSecurity, error) {
	return DesktopProcessSecurity{}, u.fail()
}
func (u desktopUnsupportedPlatform) VirtualScreen() DesktopRect { return DesktopRect{} }
func (u desktopUnsupportedPlatform) FocusWindow(uint64) error        { return u.fail() }
func (u desktopUnsupportedPlatform) MouseClick(int, int, string, int) error {
	return u.fail()
}
func (u desktopUnsupportedPlatform) MouseDrag(int, int, int, int, string, int) error {
	return u.fail()
}
func (u desktopUnsupportedPlatform) MouseScroll(int, int, int, int) error { return u.fail() }
func (u desktopUnsupportedPlatform) KeyPress([]string) error              { return u.fail() }
func (u desktopUnsupportedPlatform) TypeText(string) error                { return u.fail() }

var desktopPlatformFactory = func() DesktopPlatform { return desktopUnsupportedPlatform{} }

func desktopNewPlatform() DesktopPlatform {
	return desktopPlatformFactory()
}

var desktopDefaultSignatureVerifier = func(path, subject string) error {
	return errors.New("desktop: signature verifier unavailable")
}

func DesktopCheckLeastPrivilege(elevated bool) error {
	if elevated {
		return errors.New("desktop: refusing to run with elevated administrator or root privileges")
	}
	return nil
}

var desktopElevationProbe = func() bool { return false }

func EnsureLeastPrivilege() error {
	return DesktopCheckLeastPrivilege(desktopElevationProbe())
}
`

const uiDesktopPlatformLinuxGo = `package anchor

import "os"

func init() {
	desktopElevationProbe = func() bool { return os.Geteuid() == 0 }
}
`

const uiDesktopPlatformDarwinGo = `package anchor

import "os"

func init() {
	desktopElevationProbe = func() bool { return os.Geteuid() == 0 }
}
`

const uiDesktopPlatformWindowsGo = `package anchor

import (
	"errors"
	"image"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"
)

const (
	desktopSmXVirtualScreen  = 76
	desktopSmYVirtualScreen  = 77
	desktopSmCxVirtualScreen = 78
	desktopSmCyVirtualScreen = 79
	desktopGwHwndNext        = 2
	desktopDwmwaFrameBounds  = 9
	desktopDwmwaCloaked      = 14
	desktopTh32csSnapProcess = 0x00000002
	desktopProcessQueryInfo  = 0x1000
	desktopTokenQuery        = 0x0008
	desktopTokenUser         = 1
	desktopTokenElevation    = 20
	desktopTokenIntegrity    = 25
	desktopReadObjects       = 0x0001
	desktopSwitchDesktop     = 0x0100
	desktopUoiName           = 2
	desktopSrcCopy           = 0x00CC0020
	desktopCaptureBlt        = 0x40000000
	desktopDibRgbColors      = 0
)

var (
	desktopUser32   = syscall.NewLazyDLL("user32.dll")
	desktopGdi32    = syscall.NewLazyDLL("gdi32.dll")
	desktopKernel32 = syscall.NewLazyDLL("kernel32.dll")
	desktopDwmapi   = syscall.NewLazyDLL("dwmapi.dll")
	desktopAdvapi32 = syscall.NewLazyDLL("advapi32.dll")
	desktopWintrust = syscall.NewLazyDLL("wintrust.dll")
	desktopCrypt32  = syscall.NewLazyDLL("crypt32.dll")

	desktopProcSetDPIAwarenessContext = desktopUser32.NewProc("SetProcessDpiAwarenessContext")
	desktopProcSetDPIAware            = desktopUser32.NewProc("SetProcessDPIAware")
	desktopProcGetTopWindow           = desktopUser32.NewProc("GetTopWindow")
	desktopProcGetWindow              = desktopUser32.NewProc("GetWindow")
	desktopProcIsWindowVisible        = desktopUser32.NewProc("IsWindowVisible")
	desktopProcIsIconic               = desktopUser32.NewProc("IsIconic")
	desktopProcGetWindowTextLengthW   = desktopUser32.NewProc("GetWindowTextLengthW")
	desktopProcGetWindowTextW         = desktopUser32.NewProc("GetWindowTextW")
	desktopProcGetWindowThreadPID     = desktopUser32.NewProc("GetWindowThreadProcessId")
	desktopProcGetWindowRect          = desktopUser32.NewProc("GetWindowRect")
	desktopProcGetClientRect          = desktopUser32.NewProc("GetClientRect")
	desktopProcClientToScreen         = desktopUser32.NewProc("ClientToScreen")
	desktopProcGetForegroundWindow    = desktopUser32.NewProc("GetForegroundWindow")
	desktopProcSetForegroundWindow    = desktopUser32.NewProc("SetForegroundWindow")
	desktopProcSendInput              = desktopUser32.NewProc("SendInput")
	desktopProcMapVirtualKeyW         = desktopUser32.NewProc("MapVirtualKeyW")
	desktopProcGetSystemMetrics       = desktopUser32.NewProc("GetSystemMetrics")
	desktopProcGetDC                  = desktopUser32.NewProc("GetDC")
	desktopProcReleaseDC              = desktopUser32.NewProc("ReleaseDC")
	desktopProcEnumDisplayMonitors    = desktopUser32.NewProc("EnumDisplayMonitors")
	desktopProcGetMonitorInfoW        = desktopUser32.NewProc("GetMonitorInfoW")
	desktopProcOpenInputDesktop       = desktopUser32.NewProc("OpenInputDesktop")
	desktopProcCloseDesktop           = desktopUser32.NewProc("CloseDesktop")
	desktopProcGetUserObjectInfoW     = desktopUser32.NewProc("GetUserObjectInformationW")
	desktopProcDwmGetWindowAttribute  = desktopDwmapi.NewProc("DwmGetWindowAttribute")
	desktopProcCreateCompatibleDC     = desktopGdi32.NewProc("CreateCompatibleDC")
	desktopProcCreateDIBSection       = desktopGdi32.NewProc("CreateDIBSection")
	desktopProcSelectObject           = desktopGdi32.NewProc("SelectObject")
	desktopProcBitBlt                 = desktopGdi32.NewProc("BitBlt")
	desktopProcDeleteObject           = desktopGdi32.NewProc("DeleteObject")
	desktopProcDeleteDC               = desktopGdi32.NewProc("DeleteDC")
	desktopProcCreateToolhelpSnapshot = desktopKernel32.NewProc("CreateToolhelp32Snapshot")
	desktopProcProcess32FirstW        = desktopKernel32.NewProc("Process32FirstW")
	desktopProcProcess32NextW         = desktopKernel32.NewProc("Process32NextW")
	desktopProcOpenProcess            = desktopKernel32.NewProc("OpenProcess")
	desktopProcQueryFullImageNameW    = desktopKernel32.NewProc("QueryFullProcessImageNameW")
	desktopProcGetProcessTimes        = desktopKernel32.NewProc("GetProcessTimes")
	desktopProcProcessIDToSessionID   = desktopKernel32.NewProc("ProcessIdToSessionId")
	desktopProcCloseHandle            = desktopKernel32.NewProc("CloseHandle")
	desktopProcOpenProcessToken       = desktopAdvapi32.NewProc("OpenProcessToken")
	desktopProcGetTokenInformation    = desktopAdvapi32.NewProc("GetTokenInformation")
	desktopProcConvertSIDToStringW    = desktopAdvapi32.NewProc("ConvertSidToStringSidW")
	desktopProcLocalFree              = desktopKernel32.NewProc("LocalFree")
	desktopProcWinVerifyTrust         = desktopWintrust.NewProc("WinVerifyTrust")
	desktopProcProvDataFromStateData  = desktopWintrust.NewProc("WTHelperProvDataFromStateData")
	desktopProcProvSignerFromChain    = desktopWintrust.NewProc("WTHelperGetProvSignerFromChain")
	desktopProcProvCertFromChain      = desktopWintrust.NewProc("WTHelperGetProvCertFromChain")
	desktopProcCertGetNameStringW     = desktopCrypt32.NewProc("CertGetNameStringW")
)

type desktopGUID struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

type desktopWinTrustFileInfo struct {
	StructSize     uint32
	FilePath       *uint16
	FileHandle     uintptr
	KnownSubject   *desktopGUID
}

type desktopWinTrustData struct {
	StructSize          uint32
	PolicyCallbackData  uintptr
	SIPClientData       uintptr
	UIChoice            uint32
	RevocationChecks    uint32
	UnionChoice         uint32
	FileInfo            uintptr
	StateAction         uint32
	StateData           uintptr
	URLReference        *uint16
	ProviderFlags       uint32
	UIContext           uint32
	SignatureSettings   uintptr
}

type desktopWinRect struct {
	Left   int32
	Top    int32
	Right  int32
	Bottom int32
}

func (r desktopWinRect) toRect() DesktopRect {
	return DesktopRect{X: int(r.Left), Y: int(r.Top), W: int(r.Right - r.Left), H: int(r.Bottom - r.Top)}
}

type desktopWinPoint struct {
	X int32
	Y int32
}

type desktopWinFiletime struct {
	Low  uint32
	High uint32
}

type desktopProcessEntry32W struct {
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

type desktopBitmapInfoHeader struct {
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

type desktopMonitorInfo struct {
	Size    uint32
	Monitor desktopWinRect
	Work    desktopWinRect
	Flags   uint32
}

type desktopBitmapInfo struct {
	Header desktopBitmapInfoHeader
	Colors [1]uint32
}

type desktopWindowsPlatform struct{}

func newDesktopWindowsPlatform() DesktopPlatform {
	desktopSetDPIAwareness()
	return &desktopWindowsPlatform{}
}

func init() {
	desktopPlatformFactory = func() DesktopPlatform { return newDesktopWindowsPlatform() }
	desktopElevationProbe = desktopWindowsElevated
	desktopDefaultSignatureVerifier = desktopVerifyAuthenticode
}

func desktopVerifyAuthenticode(path, subject string) error {
	pathPtr, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return errors.New("invalid authenticode path")
	}
	fileInfo := desktopWinTrustFileInfo{StructSize: uint32(unsafe.Sizeof(desktopWinTrustFileInfo{})), FilePath: pathPtr}
	data := desktopWinTrustData{
		StructSize: uint32(unsafe.Sizeof(desktopWinTrustData{})),
		UIChoice: 2, RevocationChecks: 0, UnionChoice: 1,
		FileInfo: uintptr(unsafe.Pointer(&fileInfo)), StateAction: 1,
	}
	action := desktopGUID{Data1: 0x00aac56b, Data2: 0xcd44, Data3: 0x11d0, Data4: [8]byte{0x8c, 0xc2, 0x00, 0xc0, 0x4f, 0xc2, 0x95, 0xee}}
	r1, _, _ := desktopProcWinVerifyTrust.Call(0, uintptr(unsafe.Pointer(&action)), uintptr(unsafe.Pointer(&data)))
	stateData := data.StateData
	var verifyErr error
	if int32(r1) != 0 {
		verifyErr = errors.New("embedded authenticode signature required or verification failed")
	} else if strings.TrimSpace(subject) != "" {
		if err := desktopCheckSignerSubject(stateData, subject); err != nil {
			verifyErr = err
		}
	}
	data.StateAction = 2
	_, _, _ = desktopProcWinVerifyTrust.Call(0, uintptr(unsafe.Pointer(&action)), uintptr(unsafe.Pointer(&data)))
	return verifyErr
}

func desktopCheckSignerSubject(stateData uintptr, want string) error {
	attrs, err := desktopParseSubjectRequirement(want)
	if err != nil {
		return err
	}
	if stateData == 0 {
		return errors.New("authenticode signer state missing")
	}
	prov, _, _ := desktopProcProvDataFromStateData.Call(stateData)
	if prov == 0 {
		return errors.New("authenticode provider data missing")
	}
	sgnr, _, _ := desktopProcProvSignerFromChain.Call(prov, 0, 0, 0)
	if sgnr == 0 {
		return errors.New("authenticode signer missing")
	}
	provCert, _, _ := desktopProcProvCertFromChain.Call(sgnr, 0)
	if provCert == 0 {
		return errors.New("authenticode certificate missing")
	}
	certBase := *(*unsafe.Pointer)(unsafe.Pointer(&provCert))
	certContext := *(*uintptr)(unsafe.Add(certBase, unsafe.Sizeof(uintptr(0))))
	if certContext == 0 {
		return errors.New("authenticode certificate context missing")
	}
	for _, attr := range attrs {
		oid := "2.5.4.3"
		if attr.Key == "O" {
			oid = "2.5.4.10"
		}
		oidPtr, berr := syscall.BytePtrFromString(oid)
		if berr != nil {
			return errors.New("authenticode subject oid invalid")
		}
		n, _, _ := desktopProcCertGetNameStringW.Call(certContext, 3, 0, uintptr(unsafe.Pointer(oidPtr)), 0, 0)
		runtime.KeepAlive(oidPtr)
		if n <= 1 {
			return errors.New("authenticode subject attribute missing")
		}
		buf := make([]uint16, n)
		written, _, _ := desktopProcCertGetNameStringW.Call(certContext, 3, 0, uintptr(unsafe.Pointer(oidPtr)), uintptr(unsafe.Pointer(&buf[0])), uintptr(n))
		runtime.KeepAlive(oidPtr)
		runtime.KeepAlive(buf)
		if written <= 1 {
			return errors.New("authenticode subject attribute unavailable")
		}
		value := syscall.UTF16ToString(buf[:written-1])
		if value != attr.Value {
			return errors.New("authenticode subject mismatch")
		}
	}
	return nil
}

func desktopUTF16PtrToString(p *uint16) string {
	if p == nil {
		return ""
	}
	out := make([]uint16, 0, 64)
	for i := 0; i < 512; i++ {
		ch := *(*uint16)(unsafe.Add(unsafe.Pointer(p), uintptr(i)*2))
		if ch == 0 {
			break
		}
		out = append(out, ch)
	}
	return syscall.UTF16ToString(out)
}

func desktopSIDToString(sid uintptr) (string, error) {
	if sid == 0 {
		return "", errors.New("sid missing")
	}
	var strPtr *uint16
	r, _, _ := desktopProcConvertSIDToStringW.Call(sid, uintptr(unsafe.Pointer(&strPtr)))
	if r == 0 || strPtr == nil {
		return "", errors.New("sid conversion failed")
	}
	defer desktopProcLocalFree.Call(uintptr(unsafe.Pointer(strPtr)))
	return desktopUTF16PtrToString(strPtr), nil
}

func desktopIntegrityFromSID(sid string) string {
	idx := strings.LastIndex(sid, "-")
	if idx < 0 || idx+1 >= len(sid) {
		return ""
	}
	rid, err := strconv.Atoi(sid[idx+1:])
	if err != nil {
		return ""
	}
	switch {
	case rid >= 0x4000:
		return "system"
	case rid >= 0x3000:
		return "high"
	case rid >= 0x2000:
		return "medium"
	case rid >= 0x1000:
		return "low"
	default:
		return "untrusted"
	}
}

func desktopTokenSecurity(tok uintptr) (DesktopProcessSecurity, error) {
	var out DesktopProcessSecurity
	var needed uint32
	_, _, _ = desktopProcGetTokenInformation.Call(tok, desktopTokenUser, 0, 0, uintptr(unsafe.Pointer(&needed)))
	if needed == 0 {
		return out, errors.New("token user size unavailable")
	}
	userBuf := make([]byte, needed)
	r1, _, _ := desktopProcGetTokenInformation.Call(tok, desktopTokenUser, uintptr(unsafe.Pointer(&userBuf[0])), uintptr(needed), uintptr(unsafe.Pointer(&needed)))
	if r1 == 0 {
		return out, errors.New("token user unavailable")
	}
	userSID := *(*uintptr)(unsafe.Pointer(&userBuf[0]))
	sid, err := desktopSIDToString(userSID)
	if err != nil {
		return out, err
	}
	out.UserSID = sid
	var elev uint32
	var retLen uint32
	r2, _, _ := desktopProcGetTokenInformation.Call(tok, desktopTokenElevation, uintptr(unsafe.Pointer(&elev)), 4, uintptr(unsafe.Pointer(&retLen)))
	if r2 == 0 {
		return out, errors.New("token elevation unavailable")
	}
	out.Elevated = elev != 0
	needed = 0
	_, _, _ = desktopProcGetTokenInformation.Call(tok, desktopTokenIntegrity, 0, 0, uintptr(unsafe.Pointer(&needed)))
	if needed == 0 {
		return out, errors.New("token integrity size unavailable")
	}
	integBuf := make([]byte, needed)
	r3, _, _ := desktopProcGetTokenInformation.Call(tok, desktopTokenIntegrity, uintptr(unsafe.Pointer(&integBuf[0])), uintptr(needed), uintptr(unsafe.Pointer(&needed)))
	if r3 == 0 {
		return out, errors.New("token integrity unavailable")
	}
	integSID := *(*uintptr)(unsafe.Pointer(&integBuf[0]))
	integStr, err := desktopSIDToString(integSID)
	if err != nil {
		return out, err
	}
	out.IntegrityLevel = desktopIntegrityFromSID(integStr)
	if out.IntegrityLevel == "" {
		return out, errors.New("token integrity unknown")
	}
	return out, nil
}

func desktopSetDPIAwareness() {
	r1, _, _ := desktopProcSetDPIAwarenessContext.Call(^uintptr(3))
	if r1 != 0 {
		return
	}
	_, _, _ = desktopProcSetDPIAware.Call()
}

func desktopWindowsElevated() bool {
	proc, _ := syscall.GetCurrentProcess()
	var tok uintptr
	r1, _, _ := desktopProcOpenProcessToken.Call(uintptr(proc), desktopTokenQuery, uintptr(unsafe.Pointer(&tok)))
	if r1 == 0 {
		return true
	}
	defer desktopProcCloseHandle.Call(tok)
	var elev uint32
	var retLen uint32
	r2, _, _ := desktopProcGetTokenInformation.Call(tok, desktopTokenElevation, uintptr(unsafe.Pointer(&elev)), 4, uintptr(unsafe.Pointer(&retLen)))
	if r2 == 0 {
		return true
	}
	return elev != 0
}

func desktopReadWindowTitle(hwnd uintptr) string {
	n, _, _ := desktopProcGetWindowTextLengthW.Call(hwnd)
	if n == 0 || n > 1024 {
		return ""
	}
	buf := make([]uint16, n+1)
	copied, _, _ := desktopProcGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if copied == 0 {
		return ""
	}
	return syscall.UTF16ToString(buf[:copied])
}

func desktopIsWindowCloaked(hwnd uintptr) bool {
	var cloaked uint32
	r1, _, _ := desktopProcDwmGetWindowAttribute.Call(hwnd, desktopDwmwaCloaked, uintptr(unsafe.Pointer(&cloaked)), 4)
	return r1 == 0 && cloaked != 0
}

func desktopWindowFrameRect(hwnd uintptr) desktopWinRect {
	var r desktopWinRect
	r1, _, _ := desktopProcDwmGetWindowAttribute.Call(hwnd, desktopDwmwaFrameBounds, uintptr(unsafe.Pointer(&r)), uintptr(unsafe.Sizeof(r)))
	if r1 == 0 && r.Right > r.Left && r.Bottom > r.Top {
		return r
	}
	_, _, _ = desktopProcGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&r)))
	return r
}

func desktopWindowClientRect(hwnd uintptr) desktopWinRect {
	var r desktopWinRect
	ok, _, _ := desktopProcGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&r)))
	if ok == 0 {
		return desktopWinRect{}
	}
	pt := desktopWinPoint{}
	sc, _, _ := desktopProcClientToScreen.Call(hwnd, uintptr(unsafe.Pointer(&pt)))
	if sc == 0 {
		return desktopWinRect{}
	}
	return desktopWinRect{Left: pt.X, Top: pt.Y, Right: pt.X + (r.Right - r.Left), Bottom: pt.Y + (r.Bottom - r.Top)}
}

func desktopRawWindowFromHandle(hwnd uintptr) (DesktopRawWindow, bool) {
	vis, _, _ := desktopProcIsWindowVisible.Call(hwnd)
	visible := vis != 0
	ico, _, _ := desktopProcIsIconic.Call(hwnd)
	minimized := ico != 0
	title := desktopReadWindowTitle(hwnd)
	if !visible && !minimized && title == "" {
		return DesktopRawWindow{}, false
	}
	var pid uint32
	_, _, _ = desktopProcGetWindowThreadPID.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	frame := desktopWindowFrameRect(hwnd)
	client := desktopWindowClientRect(hwnd)
	return DesktopRawWindow{
		Handle: uint64(hwnd), PID: int(pid), Title: title, Rect: frame.toRect(), ClientRect: client.toRect(),
		Visible: visible, Minimized: minimized, Cloaked: desktopIsWindowCloaked(hwnd),
	}, true
}

func (p *desktopWindowsPlatform) ListWindows() ([]DesktopRawWindow, error) {
	out := make([]DesktopRawWindow, 0, 32)
	h, _, _ := desktopProcGetTopWindow.Call(0)
	for steps := 0; h != 0 && steps < 4096; steps++ {
		if rw, ok := desktopRawWindowFromHandle(h); ok {
			out = append(out, rw)
		}
		h, _, _ = desktopProcGetWindow.Call(h, desktopGwHwndNext)
	}
	return out, nil
}

func (p *desktopWindowsPlatform) Processes() ([]DesktopProcessBasic, error) {
	snap, _, _ := desktopProcCreateToolhelpSnapshot.Call(desktopTh32csSnapProcess, 0)
	if snap == 0 {
		return nil, errors.New("process snapshot failed")
	}
	defer desktopProcCloseHandle.Call(snap)
	var pe desktopProcessEntry32W
	pe.Size = uint32(unsafe.Sizeof(pe))
	ok, _, _ := desktopProcProcess32FirstW.Call(snap, uintptr(unsafe.Pointer(&pe)))
	if ok == 0 {
		return nil, errors.New("process snapshot iterate failed")
	}
	out := make([]DesktopProcessBasic, 0, 128)
	for {
		out = append(out, DesktopProcessBasic{
			PID: int(pe.ProcessID), ParentPID: int(pe.ParentProcessID), Name: syscall.UTF16ToString(pe.ExeFile[:]),
		})
		pe.Size = uint32(unsafe.Sizeof(pe))
		next, _, _ := desktopProcProcess32NextW.Call(snap, uintptr(unsafe.Pointer(&pe)))
		if next == 0 {
			break
		}
	}
	return out, nil
}

func desktopFiletimeToUnixMs(ft desktopWinFiletime) int64 {
	ticks := int64(ft.High)<<32 | int64(ft.Low)
	return ticks/10000 - 11644473600000
}

func (p *desktopWindowsPlatform) ProcessDetail(pid int) (DesktopProcessDetail, error) {
	if pid <= 0 {
		return DesktopProcessDetail{}, errors.New("invalid pid")
	}
	h, _, _ := desktopProcOpenProcess.Call(desktopProcessQueryInfo, 0, uintptr(uint32(pid)))
	if h == 0 {
		return DesktopProcessDetail{}, errors.New("open process failed")
	}
	defer desktopProcCloseHandle.Call(h)
	buf := make([]uint16, 1024)
	size := uint32(len(buf))
	ok, _, _ := desktopProcQueryFullImageNameW.Call(h, 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)))
	if ok == 0 || size == 0 || size > uint32(len(buf)) {
		return DesktopProcessDetail{}, errors.New("process image path unavailable")
	}
	var creation, exitTime, kernelTime, userTime desktopWinFiletime
	tok, _, _ := desktopProcGetProcessTimes.Call(h, uintptr(unsafe.Pointer(&creation)), uintptr(unsafe.Pointer(&exitTime)), uintptr(unsafe.Pointer(&kernelTime)), uintptr(unsafe.Pointer(&userTime)))
	if tok == 0 {
		return DesktopProcessDetail{}, errors.New("process times unavailable")
	}
	var sid uint32
	sidOK, _, _ := desktopProcProcessIDToSessionID.Call(uintptr(uint32(pid)), uintptr(unsafe.Pointer(&sid)))
	if sidOK == 0 || sid == 0 {
		return DesktopProcessDetail{}, errors.New("process session unavailable")
	}
	var procTok uintptr
	tokOK, _, _ := desktopProcOpenProcessToken.Call(h, desktopTokenQuery, uintptr(unsafe.Pointer(&procTok)))
	if tokOK == 0 || procTok == 0 {
		return DesktopProcessDetail{}, errors.New("process token unavailable")
	}
	defer desktopProcCloseHandle.Call(procTok)
	sec, err := desktopTokenSecurity(procTok)
	if err != nil {
		return DesktopProcessDetail{}, err
	}
	return DesktopProcessDetail{
		ExePath: syscall.UTF16ToString(buf[:size]), StartTimeMs: desktopFiletimeToUnixMs(creation), SessionID: int(sid),
		UserSID: sec.UserSID, IntegrityLevel: sec.IntegrityLevel, Elevated: sec.Elevated,
	}, nil
}

func (p *desktopWindowsPlatform) CurrentSessionID() (int, error) {
	var sid uint32
	r, _, _ := desktopProcProcessIDToSessionID.Call(uintptr(uint32(syscall.Getpid())), uintptr(unsafe.Pointer(&sid)))
	if r == 0 || sid == 0 {
		return 0, errors.New("current session unavailable")
	}
	return int(sid), nil
}

func (p *desktopWindowsPlatform) CurrentSecurity() (DesktopProcessSecurity, error) {
	proc, _ := syscall.GetCurrentProcess()
	var tok uintptr
	r, _, _ := desktopProcOpenProcessToken.Call(uintptr(proc), desktopTokenQuery, uintptr(unsafe.Pointer(&tok)))
	if r == 0 || tok == 0 {
		return DesktopProcessSecurity{}, errors.New("current token unavailable")
	}
	defer desktopProcCloseHandle.Call(tok)
	return desktopTokenSecurity(tok)
}

func (p *desktopWindowsPlatform) ForegroundWindow() (uint64, error) {
	h, _, _ := desktopProcGetForegroundWindow.Call()
	return uint64(h), nil
}

func (p *desktopWindowsPlatform) VirtualScreen() DesktopRect {
	x, _, _ := desktopProcGetSystemMetrics.Call(desktopSmXVirtualScreen)
	y, _, _ := desktopProcGetSystemMetrics.Call(desktopSmYVirtualScreen)
	w, _, _ := desktopProcGetSystemMetrics.Call(desktopSmCxVirtualScreen)
	h, _, _ := desktopProcGetSystemMetrics.Call(desktopSmCyVirtualScreen)
	return DesktopRect{X: int(int32(x)), Y: int(int32(y)), W: int(int32(w)), H: int(int32(h))}
}

func (p *desktopWindowsPlatform) CaptureScreen() (*image.RGBA, DesktopRect, error) {
	vs := p.VirtualScreen()
	if vs.W <= 0 || vs.H <= 0 || vs.W > 8192 || vs.H > 8192 {
		return nil, DesktopRect{}, errors.New("invalid virtual screen")
	}
	screenDC, _, _ := desktopProcGetDC.Call(0)
	if screenDC == 0 {
		return nil, DesktopRect{}, errors.New("screen dc unavailable")
	}
	defer desktopProcReleaseDC.Call(0, screenDC)
	memDC, _, _ := desktopProcCreateCompatibleDC.Call(screenDC)
	if memDC == 0 {
		return nil, DesktopRect{}, errors.New("memory dc unavailable")
	}
	defer desktopProcDeleteDC.Call(memDC)
	bmi := desktopBitmapInfo{Header: desktopBitmapInfoHeader{Size: uint32(unsafe.Sizeof(desktopBitmapInfoHeader{})), Width: int32(vs.W), Height: -int32(vs.H), Planes: 1, BitCount: 32, Compression: 0}}
	var bits unsafe.Pointer
	bmp, _, _ := desktopProcCreateDIBSection.Call(screenDC, uintptr(unsafe.Pointer(&bmi)), desktopDibRgbColors, uintptr(unsafe.Pointer(&bits)), 0, 0)
	if bmp == 0 || bits == nil {
		return nil, DesktopRect{}, errors.New("dib section unavailable")
	}
	defer desktopProcDeleteObject.Call(bmp)
	old, _, _ := desktopProcSelectObject.Call(memDC, bmp)
	blt, _, _ := desktopProcBitBlt.Call(memDC, 0, 0, uintptr(vs.W), uintptr(vs.H), screenDC, uintptr(int(vs.X)), uintptr(int(vs.Y)), uintptr(desktopSrcCopy|desktopCaptureBlt))
	_, _, _ = desktopProcSelectObject.Call(memDC, old)
	if blt == 0 {
		return nil, DesktopRect{}, errors.New("bitblt failed")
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

func (p *desktopWindowsPlatform) SecureDesktop() bool {
	h, _, _ := desktopProcOpenInputDesktop.Call(0, 0, desktopReadObjects|desktopSwitchDesktop)
	if h == 0 {
		return true
	}
	defer desktopProcCloseDesktop.Call(h)
	buf := make([]uint16, 128)
	var needed uint32
	ok, _, _ := desktopProcGetUserObjectInfoW.Call(h, desktopUoiName, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)*2), uintptr(unsafe.Pointer(&needed)))
	if ok == 0 {
		return true
	}
	name := syscall.UTF16ToString(buf)
	return !strings.EqualFold(name, "Default")
}

type desktopMonitorEntry struct {
	rect    DesktopRect
	primary bool
}

type desktopMonitorEnumCtx struct {
	monitors []desktopMonitorEntry
}

var (
	desktopEnumMonitorMu  sync.Mutex
	desktopEnumMonitorAcc desktopMonitorEnumCtx
)

var desktopEnumMonitorsCB = syscall.NewCallback(func(hmon uintptr, hdc uintptr, lprect uintptr, lparam uintptr) uintptr {
	mi := desktopMonitorInfo{Size: uint32(unsafe.Sizeof(desktopMonitorInfo{}))}
	ok, _, _ := desktopProcGetMonitorInfoW.Call(hmon, uintptr(unsafe.Pointer(&mi)))
	if ok != 0 {
		desktopEnumMonitorAcc.monitors = append(desktopEnumMonitorAcc.monitors, desktopMonitorEntry{rect: mi.Monitor.toRect(), primary: mi.Flags&1 != 0})
	}
	return 1
})

const (
	desktopInputTypeMouse    = 0
	desktopInputTypeKeyboard = 1
	desktopMouseMove         = 0x0001
	desktopMouseLeftDown     = 0x0002
	desktopMouseLeftUp       = 0x0004
	desktopMouseRightDown    = 0x0008
	desktopMouseRightUp      = 0x0010
	desktopMouseMiddleDown   = 0x0020
	desktopMouseMiddleUp     = 0x0040
	desktopMouseWheel        = 0x0800
	desktopMouseHWheel       = 0x1000
	desktopMouseAbsolute     = 0x8000
	desktopMouseVirtualDesk  = 0x4000
	desktopKeyUp             = 0x0002
	desktopKeyUnicode        = 0x0004
	desktopKeyExtended       = 0x0001
)

type desktopWinMouseInput struct {
	Dx        int32
	Dy        int32
	MouseData uint32
	Flags     uint32
	Time      uint32
	ExtraInfo uintptr
}

type desktopWinKeyboardInput struct {
	Vk        uint16
	Scan      uint16
	Flags     uint32
	Time      uint32
	ExtraInfo uintptr
}

type desktopWinInput struct {
	Type uint32
	Pad  uint32
	Data [32]byte
}

func desktopWinSendInputs(inputs []desktopWinInput) error {
	if len(inputs) == 0 {
		return errors.New("no input events")
	}
	r, _, _ := desktopProcSendInput.Call(uintptr(len(inputs)), uintptr(unsafe.Pointer(&inputs[0])), uintptr(unsafe.Sizeof(inputs[0])))
	runtime.KeepAlive(inputs)
	if int(r) != len(inputs) {
		return errors.New("sendinput failed")
	}
	return nil
}

func desktopWinMouseEvent(flags uint32, dx, dy, data int32) desktopWinInput {
	ev := desktopWinInput{Type: desktopInputTypeMouse}
	mi := desktopWinMouseInput{Dx: dx, Dy: dy, MouseData: uint32(data), Flags: flags}
	*(*desktopWinMouseInput)(unsafe.Pointer(&ev.Data[0])) = mi
	return ev
}

func desktopWinKeyEvent(vk, scan uint16, flags uint32) desktopWinInput {
	ev := desktopWinInput{Type: desktopInputTypeKeyboard}
	ki := desktopWinKeyboardInput{Vk: vk, Scan: scan, Flags: flags}
	*(*desktopWinKeyboardInput)(unsafe.Pointer(&ev.Data[0])) = ki
	return ev
}

func desktopWinNormalizedPoint(vs DesktopRect, x, y int) (int32, int32, error) {
	if vs.W <= 1 || vs.H <= 1 {
		return 0, 0, errors.New("invalid virtual screen")
	}
	if x < vs.X || y < vs.Y || x >= vs.X+vs.W || y >= vs.Y+vs.H {
		return 0, 0, errors.New("point outside virtual screen")
	}
	nx := int32(int64(x-vs.X) * 65535 / int64(vs.W-1))
	ny := int32(int64(y-vs.Y) * 65535 / int64(vs.H-1))
	return nx, ny, nil
}

func desktopWinMouseFlags(button string, down bool) uint32 {
	switch button {
	case "right":
		if down {
			return desktopMouseRightDown
		}
		return desktopMouseRightUp
	case "middle":
		if down {
			return desktopMouseMiddleDown
		}
		return desktopMouseMiddleUp
	default:
		if down {
			return desktopMouseLeftDown
		}
		return desktopMouseLeftUp
	}
}

func desktopWinMoveEvents(vs DesktopRect, x, y int) (desktopWinInput, error) {
	nx, ny, err := desktopWinNormalizedPoint(vs, x, y)
	if err != nil {
		return desktopWinInput{}, err
	}
	return desktopWinMouseEvent(desktopMouseMove|desktopMouseAbsolute|desktopMouseVirtualDesk, nx, ny, 0), nil
}

func desktopWinVK(name string) (uint16, bool, bool) {
	switch name {
	case "ctrl":
		return 0x11, false, true
	case "alt":
		return 0x12, false, true
	case "shift":
		return 0x10, false, true
	case "enter":
		return 0x0D, false, true
	case "escape":
		return 0x1B, false, true
	case "tab":
		return 0x09, false, true
	case "backspace":
		return 0x08, false, true
	case "delete":
		return 0x2E, true, true
	case "insert":
		return 0x2D, true, true
	case "home":
		return 0x24, true, true
	case "end":
		return 0x23, true, true
	case "pageup":
		return 0x21, true, true
	case "pagedown":
		return 0x22, true, true
	case "space":
		return 0x20, false, true
	case "up":
		return 0x26, true, true
	case "down":
		return 0x28, true, true
	case "left":
		return 0x25, true, true
	case "right":
		return 0x27, true, true
	}
	if len(name) == 1 && ((name[0] >= 'a' && name[0] <= 'z') || (name[0] >= '0' && name[0] <= '9')) {
		return uint16(strings.ToUpper(name)[0]), false, true
	}
	if len(name) >= 2 && name[0] == 'f' {
		n, err := strconv.Atoi(name[1:])
		if err == nil && n >= 1 && n <= 12 {
			return uint16(0x70 + n - 1), false, true
		}
	}
	return 0, false, false
}

func (p *desktopWindowsPlatform) FocusWindow(handle uint64) error {
	if handle == 0 {
		return errors.New("invalid window handle")
	}
	r, _, _ := desktopProcSetForegroundWindow.Call(uintptr(handle))
	if r == 0 {
		return errors.New("set foreground failed")
	}
	return nil
}

func (p *desktopWindowsPlatform) MouseClick(x, y int, button string, count int) error {
	vs := p.VirtualScreen()
	move, err := desktopWinMoveEvents(vs, x, y)
	if err != nil {
		return err
	}
	if count < 1 || count > 2 {
		return errors.New("invalid click count")
	}
	events := []desktopWinInput{move}
	for i := 0; i < count; i++ {
		events = append(events, desktopWinMouseEvent(desktopWinMouseFlags(button, true), 0, 0, 0))
		events = append(events, desktopWinMouseEvent(desktopWinMouseFlags(button, false), 0, 0, 0))
	}
	return desktopWinSendInputs(events)
}

func (p *desktopWindowsPlatform) MouseDrag(x1, y1, x2, y2 int, button string, durationMs int) error {
	vs := p.VirtualScreen()
	start, err := desktopWinMoveEvents(vs, x1, y1)
	if err != nil {
		return err
	}
	if durationMs < 1 || durationMs > DesktopMaxDragDurationMs {
		return errors.New("invalid drag duration")
	}
	steps := 16
	stepDelay := time.Duration(durationMs) * time.Millisecond / time.Duration(steps)
	events := []desktopWinInput{start, desktopWinMouseEvent(desktopWinMouseFlags(button, true), 0, 0, 0)}
	for i := 1; i <= steps; i++ {
		sx := x1 + (x2-x1)*i/steps
		sy := y1 + (y2-y1)*i/steps
		ev, merr := desktopWinMoveEvents(vs, sx, sy)
		if merr != nil {
			events = append(events, desktopWinMouseEvent(desktopWinMouseFlags(button, false), 0, 0, 0))
			_ = desktopWinSendInputs(events)
			return merr
		}
		events = append(events, ev)
		if stepDelay > 0 {
			if err := desktopWinSendInputs(events); err != nil {
				return err
			}
			events = events[:0]
			time.Sleep(stepDelay)
		}
	}
	events = append(events, desktopWinMouseEvent(desktopWinMouseFlags(button, false), 0, 0, 0))
	return desktopWinSendInputs(events)
}

func (p *desktopWindowsPlatform) MouseScroll(x, y int, deltaX, deltaY int) error {
	if deltaX < -DesktopMaxScrollDelta || deltaX > DesktopMaxScrollDelta || deltaY < -DesktopMaxScrollDelta || deltaY > DesktopMaxScrollDelta {
		return errors.New("invalid scroll delta")
	}
	vs := p.VirtualScreen()
	move, err := desktopWinMoveEvents(vs, x, y)
	if err != nil {
		return err
	}
	events := []desktopWinInput{move}
	if deltaY != 0 {
		events = append(events, desktopWinMouseEvent(desktopMouseWheel, 0, 0, int32(-deltaY*120)))
	}
	if deltaX != 0 {
		events = append(events, desktopWinMouseEvent(desktopMouseHWheel, 0, 0, int32(deltaX*120)))
	}
	return desktopWinSendInputs(events)
}

func (p *desktopWindowsPlatform) KeyPress(keys []string) error {
	if len(keys) == 0 || len(keys) > DesktopMaxKeyCombo {
		return errors.New("invalid key combo")
	}
	events := make([]desktopWinInput, 0, len(keys)*2)
	for _, name := range keys {
		vk, extended, ok := desktopWinVK(name)
		if !ok {
			return errors.New("unsupported key")
		}
		scan, _, _ := desktopProcMapVirtualKeyW.Call(uintptr(vk), 0)
		flags := uint32(0)
		if extended {
			flags |= desktopKeyExtended
		}
		events = append(events, desktopWinKeyEvent(vk, uint16(scan), flags))
	}
	for i := len(keys) - 1; i >= 0; i-- {
		vk, extended, _ := desktopWinVK(keys[i])
		scan, _, _ := desktopProcMapVirtualKeyW.Call(uintptr(vk), 0)
		flags := uint32(desktopKeyUp)
		if extended {
			flags |= desktopKeyExtended
		}
		events = append(events, desktopWinKeyEvent(vk, uint16(scan), flags))
	}
	return desktopWinSendInputs(events)
}

func (p *desktopWindowsPlatform) TypeText(text string) error {
	units := utf16.Encode([]rune(text))
	if len(units) == 0 || len(units) > DesktopMaxTypeTextRunes*2 {
		return errors.New("invalid text length")
	}
	events := make([]desktopWinInput, 0, len(units)*2)
	for _, unit := range units {
		events = append(events, desktopWinKeyEvent(0, unit, desktopKeyUnicode))
		events = append(events, desktopWinKeyEvent(0, unit, desktopKeyUnicode|desktopKeyUp))
	}
	return desktopWinSendInputs(events)
}

func (p *desktopWindowsPlatform) Displays() []DesktopRect {
	desktopEnumMonitorMu.Lock()
	desktopEnumMonitorAcc = desktopMonitorEnumCtx{}
	_, _, _ = desktopProcEnumDisplayMonitors.Call(0, 0, desktopEnumMonitorsCB, 0)
	monitors := append([]desktopMonitorEntry(nil), desktopEnumMonitorAcc.monitors...)
	desktopEnumMonitorMu.Unlock()
	out := make([]DesktopRect, 0, len(monitors))
	for _, m := range monitors {
		if m.primary {
			out = append(out, m.rect)
		}
	}
	for _, m := range monitors {
		if !m.primary {
			out = append(out, m.rect)
		}
	}
	return out
}
`
