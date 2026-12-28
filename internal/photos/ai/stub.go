//go:build !((linux && (amd64 || arm64)) || darwin || windows)

package ai

import "errors"

// ONNX Runtime has no version for this kind of computer. AI can still run on
// another one.
const supported = false

type ort struct{}

type session struct{}

type tensor struct {
	shape []int64
	data  []float32
}

var errKind = errors.New("AI does not run on this kind of computer")

func openRuntime(string, bool) (*ort, error) { return nil, errKind }

func (*ort) open(string, bool) (*session, bool, error) { return nil, false, errKind }

func (*session) run(string, []int64, []float32, []int64, ...string) ([]tensor, error) {
	return nil, errKind
}

func lowPriority() {}

// HasGPU reports whether there is a graphics card that AI can use.
func HasGPU() bool { return false }
