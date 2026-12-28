//go:build (linux && (amd64 || arm64)) || darwin || windows

package ai

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unsafe"

	"github.com/ebitengine/purego"
)

const supported = true

// Places in the table of functions of ONNX Runtime, from onnxruntime_c_api.h.
// The table only ever grows at the end.
const (
	apiVersion = 23

	getErrorMessage         = 2
	createEnv               = 3
	createSessionFromArray  = 8
	runSession              = 9
	createSessionOptions    = 10
	setExecutionMode        = 13
	disableMemPattern       = 17
	disableCPUMemArena      = 19
	setIntraOpNumThreads    = 24
	createTensorWithData    = 49
	getTensorMutableData    = 51
	getDimensionsCount      = 61
	getDimensions           = 62
	getTensorTypeAndShape   = 65
	createCPUMemoryInfo     = 69
	releaseStatus           = 93
	releaseValue            = 96
	releaseTensorShape      = 99
	releaseSessionOptions   = 100
	getExecutionProviderAPI = 195
	appendCUDA              = 204
	createCUDAOptions       = 205
	releaseCUDAOptions      = 208
	appendProvider          = 216
)

const (
	typeFloat = 1
	typeInt64 = 7
	logError  = 3
)

type ort struct {
	table, env, memory uintptr
}

func openRuntime(dir string, gpu bool) (*ort, error) {
	lib, err := load(filepath.Join(dir, library(gpu)))
	if err != nil {
		return nil, fmt.Errorf("the AI library does not run on this computer: %w", err)
	}
	base, err := symbol(lib, "OrtGetApiBase")
	if err != nil {
		return nil, err
	}
	b, _, _ := purego.SyscallN(base)
	if b == 0 {
		return nil, errors.New("the AI library did not start")
	}
	o := &ort{}
	o.table, _, _ = purego.SyscallN(at(b, 0), apiVersion)
	if o.table == 0 {
		return nil, errors.New("the AI library is too old")
	}
	name := cstring("photos")
	if err := o.call(createEnv, logError, uintptr(unsafe.Pointer(&name[0])), uintptr(unsafe.Pointer(&o.env))); err != nil {
		return nil, err
	}
	return o, o.call(createCPUMemoryInfo, 1, 0, uintptr(unsafe.Pointer(&o.memory)))
}

func cstring(s string) []byte { return append([]byte(s), 0) }

// native turns an address that C returned into a pointer. C memory never moves.
func native(p uintptr) unsafe.Pointer { return *(*unsafe.Pointer)(unsafe.Pointer(&p)) }

// at reads the pointer in place n of a table that belongs to C.
func at(table uintptr, n int) uintptr {
	return *(*uintptr)(unsafe.Add(native(table), n*int(unsafe.Sizeof(table))))
}

func gostring(p uintptr) string {
	if p == 0 {
		return ""
	}
	start := (*byte)(native(p))
	n := 0
	for n < 4096 && *(*byte)(unsafe.Add(unsafe.Pointer(start), n)) != 0 {
		n++
	}
	return strings.Clone(unsafe.String(start, n))
}

// call runs a function of the table. Nearly all return nothing or an error.
//
//go:uintptrescapes
func (o *ort) call(fn int, args ...uintptr) error {
	status, _, _ := purego.SyscallN(at(o.table, fn), args...)
	return o.check(status)
}

func (o *ort) check(status uintptr) error {
	if status == 0 {
		return nil
	}
	text, _, _ := purego.SyscallN(at(o.table, getErrorMessage), status)
	err := errors.New(gostring(text))
	purego.SyscallN(at(o.table, releaseStatus), status)
	return err
}

func (o *ort) release(fn int, p uintptr) {
	if p != 0 {
		purego.SyscallN(at(o.table, fn), p)
	}
}

type session struct {
	o   *ort
	ptr uintptr
}

// open loads a model, on the graphics card if asked. It falls back to the
// processor when the card cannot run it.
func (o *ort) open(file string, gpu bool) (*session, bool, error) {
	raw, err := os.ReadFile(file)
	if err != nil {
		return nil, false, err
	}
	if gpu {
		if s, err := o.session(raw, true); err == nil {
			return s, true, nil
		} else {
			fmt.Fprintf(os.Stderr, "%s does not run on the graphics card: %v\n", filepath.Base(file), err)
		}
	}
	s, err := o.session(raw, false)
	return s, false, err
}

func (o *ort) session(model []byte, gpu bool) (*session, error) {
	var opts uintptr
	if err := o.call(createSessionOptions, uintptr(unsafe.Pointer(&opts))); err != nil {
		return nil, err
	}
	defer o.release(releaseSessionOptions, opts)
	// Half of the processor, so the computer stays usable.
	if err := errors.Join(o.call(setIntraOpNumThreads, opts, uintptr(max(1, runtime.NumCPU()/2))), o.call(disableCPUMemArena, opts)); err != nil {
		return nil, err
	}
	if gpu {
		if err := o.useGPU(opts); err != nil {
			return nil, err
		}
	}
	s := &session{o: o}
	err := o.call(createSessionFromArray, o.env, uintptr(unsafe.Pointer(&model[0])), uintptr(len(model)), opts, uintptr(unsafe.Pointer(&s.ptr)))
	return s, err
}

func (o *ort) useGPU(opts uintptr) error {
	switch runtime.GOOS {
	case "darwin":
		name := cstring("CoreML")
		return o.call(appendProvider, opts, uintptr(unsafe.Pointer(&name[0])), 0, 0, 0)
	case "windows": // DirectML works with every maker's cards
		if err := errors.Join(o.call(disableMemPattern, opts), o.call(setExecutionMode, opts, 0)); err != nil {
			return err
		}
		name := cstring("DML")
		var dml uintptr
		if err := o.call(getExecutionProviderAPI, uintptr(unsafe.Pointer(&name[0])), 0, uintptr(unsafe.Pointer(&dml))); err != nil {
			return err
		}
		status, _, _ := purego.SyscallN(at(dml, 0), opts, 0)
		return o.check(status)
	default:
		var cuda uintptr
		if err := o.call(createCUDAOptions, uintptr(unsafe.Pointer(&cuda))); err != nil {
			return err
		}
		defer o.release(releaseCUDAOptions, cuda)
		return o.call(appendCUDA, opts, cuda)
	}
}

type tensor struct {
	shape []int64
	data  []float32
}

// run gives a model one input of floats or whole numbers, and copies out the
// outputs that are named.
func (s *session) run(input string, shape []int64, floats []float32, ints []int64, outputs ...string) ([]tensor, error) {
	o := s.o
	var p unsafe.Pointer
	var size, kind uintptr
	if ints != nil {
		p, size, kind = unsafe.Pointer(&ints[0]), uintptr(len(ints)*8), typeInt64
	} else {
		p, size, kind = unsafe.Pointer(&floats[0]), uintptr(len(floats)*4), typeFloat
	}
	// C holds on to these until the call to runSession has ended.
	var pin runtime.Pinner
	defer pin.Unpin()
	pin.Pin(p)
	var in uintptr
	if err := o.call(createTensorWithData, o.memory, uintptr(p), size, uintptr(unsafe.Pointer(&shape[0])), uintptr(len(shape)), kind, uintptr(unsafe.Pointer(&in))); err != nil {
		return nil, err
	}
	defer o.release(releaseValue, in)
	name := cstring(input)
	pin.Pin(&name[0])
	inNames := []unsafe.Pointer{unsafe.Pointer(&name[0])}
	outNames := make([]unsafe.Pointer, len(outputs))
	for i, n := range outputs {
		c := cstring(n)
		pin.Pin(&c[0])
		outNames[i] = unsafe.Pointer(&c[0])
	}
	outs := make([]uintptr, len(outputs))
	defer func() {
		for _, v := range outs {
			o.release(releaseValue, v)
		}
	}()
	if err := o.call(runSession, s.ptr, 0, uintptr(unsafe.Pointer(&inNames[0])), uintptr(unsafe.Pointer(&in)), 1, uintptr(unsafe.Pointer(&outNames[0])), uintptr(len(outNames)), uintptr(unsafe.Pointer(&outs[0]))); err != nil {
		return nil, err
	}
	res := make([]tensor, len(outs))
	for i, v := range outs {
		var info, dims, data uintptr
		if err := o.call(getTensorTypeAndShape, v, uintptr(unsafe.Pointer(&info))); err != nil {
			return nil, err
		}
		err := o.call(getDimensionsCount, info, uintptr(unsafe.Pointer(&dims)))
		if err == nil && dims > 0 {
			res[i].shape = make([]int64, dims)
			err = o.call(getDimensions, info, uintptr(unsafe.Pointer(&res[i].shape[0])), dims)
		}
		o.release(releaseTensorShape, info)
		if err == nil {
			err = o.call(getTensorMutableData, v, uintptr(unsafe.Pointer(&data)))
		}
		if err != nil {
			return nil, err
		}
		n := int64(1)
		for _, d := range res[i].shape {
			n *= d
		}
		res[i].data = append([]float32{}, unsafe.Slice((*float32)(native(data)), n)...)
	}
	return res, nil
}
