package desktop

import (
	"testing"
	"unsafe"
)

func TestWindowsInputStructLayout(t *testing.T) {
	if unsafe.Sizeof(winInputMouse{}) != 40 {
		t.Fatalf("winInputMouse size=%d want 40", unsafe.Sizeof(winInputMouse{}))
	}
	if unsafe.Sizeof(winInputKey{}) != 40 {
		t.Fatalf("winInputKey size=%d want 40", unsafe.Sizeof(winInputKey{}))
	}
	if unsafe.Sizeof(processEntry32W{}) != 568 {
		t.Fatalf("processEntry32W size=%d want 568", unsafe.Sizeof(processEntry32W{}))
	}
	if inputMouse != 0 || inputKeyboard != 1 {
		t.Fatalf("INPUT type constants wrong: mouse=%d keyboard=%d", inputMouse, inputKeyboard)
	}
	if unsafe.Sizeof(winMouseInput{}) != 32 || unsafe.Sizeof(winKeybdInput{}) != 24 {
		t.Fatalf("input union member sizes wrong")
	}
}
