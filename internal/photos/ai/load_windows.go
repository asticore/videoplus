package ai

import "golang.org/x/sys/windows"

func load(file string) (uintptr, error) {
	// Files that the library needs are looked for next to it.
	h, err := windows.LoadLibraryEx(file, 0, windows.LOAD_WITH_ALTERED_SEARCH_PATH)
	return uintptr(h), err
}

func symbol(lib uintptr, name string) (uintptr, error) {
	return windows.GetProcAddress(windows.Handle(lib), name)
}

func lowPriority() {
	_ = windows.SetPriorityClass(windows.CurrentProcess(), windows.BELOW_NORMAL_PRIORITY_CLASS) // only a courtesy
}

// HasGPU reports whether there is a graphics card that AI can use. Windows
// needs a large extra download for it, so there it is a choice.
func HasGPU() bool { return false }
