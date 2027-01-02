package desktop

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"image"
	"io"
	"os"
	"path/filepath"
	"strings"
)

type unsupportedPlatform struct{}

func (unsupportedPlatform) fail() error {
	return Err(ReasonDesktopUnavailable, "platform desktop adapter unavailable")
}

func (u unsupportedPlatform) ListWindows() ([]RawWindow, error)  { return nil, u.fail() }
func (u unsupportedPlatform) Processes() ([]ProcessBasic, error) { return nil, u.fail() }
func (u unsupportedPlatform) ProcessDetail(int) (ProcessDetail, error) {
	return ProcessDetail{}, u.fail()
}
func (u unsupportedPlatform) ForegroundWindow() (uint64, error)         { return 0, u.fail() }
func (u unsupportedPlatform) WindowAtRoot(int, int) (uint64, error)     { return 0, u.fail() }
func (u unsupportedPlatform) CaptureScreen() (*image.RGBA, Rect, error) { return nil, Rect{}, u.fail() }
func (u unsupportedPlatform) SecureDesktop() bool                       { return true }
func (u unsupportedPlatform) Click(int, int, string, int) error         { return u.fail() }
func (u unsupportedPlatform) TypeText(string) error                     { return u.fail() }
func (u unsupportedPlatform) DisplayIndex(Rect) int                     { return 0 }
func (u unsupportedPlatform) VirtualScreen() Rect                       { return Rect{} }

var platformFactory = func() Platform { return unsupportedPlatform{} }

var platformValidateExePath = func(p string) error {
	if !strings.EqualFold(filepath.Ext(p), ".exe") {
		return errors.New("exe_path must end with .exe")
	}
	return nil
}

func NewPlatform() Platform {
	return platformFactory()
}

func DefaultHashFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil)), nil
}

func CheckLeastPrivilege(elevated bool) error {
	if elevated {
		return errors.New("desktop: refusing to run with elevated administrator or root privileges")
	}
	return nil
}

var elevationProbe = func() bool { return false }

func EnsureLeastPrivilege() error {
	return CheckLeastPrivilege(elevationProbe())
}
