//go:build (linux && (amd64 || arm64)) || darwin

package ai

import (
	"os"
	"runtime"
	"syscall"

	"github.com/ebitengine/purego"
)

func load(file string) (uintptr, error) {
	return purego.Dlopen(file, purego.RTLD_NOW|purego.RTLD_LOCAL)
}

func symbol(lib uintptr, name string) (uintptr, error) { return purego.Dlsym(lib, name) }

func lowPriority() { _ = syscall.Setpriority(syscall.PRIO_PROCESS, 0, 10) } // only a courtesy

// HasGPU reports whether there is a graphics card that AI can use.
func HasGPU() bool {
	if runtime.GOOS == "darwin" {
		return runtime.GOARCH == "arm64"
	}
	_, err := os.Stat("/dev/nvidiactl")
	return err == nil && runtime.GOARCH == "amd64"
}
