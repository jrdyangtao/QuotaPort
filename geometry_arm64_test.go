//go:build (darwin || linux) && arm64

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/ebitengine/purego"
)

// Exercise the exact variadic call form used by objc.ID.Send on Apple Silicon.
// Cross-testing under an emulator can supply a precompiled testdata/window.c.
func TestNativeWindowArguments(t *testing.T) {
	path := os.Getenv("QUOTAPORT_TEST_FIXTURE")
	if path == "" {
		path = filepath.Join(t.TempDir(), "window.dylib")
		mode := "-dynamiclib"
		if runtime.GOOS == "linux" {
			mode = "-shared"
		}
		out, err := exec.Command("cc", mode, "-fPIC", "-O2", "testdata/window.c", "-o", path).CombinedOutput()
		if err != nil {
			t.Fatalf("compile fixture: %v %s", err, out)
		}
	}
	h, err := purego.Dlopen(path, purego.RTLD_NOW|purego.RTLD_LOCAL)
	if err != nil {
		t.Fatal(err)
	}
	defer purego.Dlclose(h)
	var window, view func(uintptr, uintptr, ...any) uintptr
	purego.RegisterLibFunc(&window, h, "windowInit")
	purego.RegisterLibFunc(&view, h, "webViewInit")
	frame := initialFrame()
	frame.X, frame.Y = 17, 23
	if window(1, 2, frame, 15, 2, false) != 1 {
		t.Error("window frame or style arguments corrupted")
	}
	if view(3, 4, frame, uintptr(0x12345)) != 1 {
		t.Error("web view frame or configuration corrupted")
	}
}
