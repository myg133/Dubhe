package builtin

import (
	"runtime"
	"testing"

	"agentos/tool"
)

func TestDesktopGroupRegistrationMatchesPlatform(t *testing.T) {
	want := runtime.GOOS == "windows" || runtime.GOOS == "linux"
	if got := Registered(tool.SourceNameDesktop); got != want {
		t.Fatalf("desktop group registered=%v want %v on %s", got, want, runtime.GOOS)
	}
	if got := tool.BuiltinGroupRegistered(tool.SourceNameDesktop); got != want {
		t.Fatalf("desktop tool group marked registered=%v want %v on %s", got, want, runtime.GOOS)
	}
	if want {
		if !Registered(tool.SourceNameOSOps) && runtime.GOOS == "linux" {
			t.Fatal("osops group must be registered on linux")
		}
		if Registered(tool.SourceNameArmOps) && runtime.GOOS != "linux" {
			t.Fatal("armops group must only be registered on linux")
		}
	}
}
