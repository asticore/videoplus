package config

import (
	"os"
	"path/filepath"
	"runtime"
)

// HomeEnv names the folder of the installed program, when an update that lives
// in the data folder is what runs.
const HomeEnv = "VIDEOPLUS_HOME"

// Beside finds a program that was installed next to Video Plus.
func Beside(name string) (string, bool) {
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	dirs := []string{}
	if exe, err := os.Executable(); err == nil {
		dirs = append(dirs, filepath.Dir(exe))
	}
	if home := os.Getenv(HomeEnv); home != "" {
		dirs = append(dirs, home)
	}
	for _, dir := range dirs {
		p := filepath.Join(dir, name)
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p, true
		}
	}
	return "", false
}

// Bundled finds a program that a package ships in lib/videoplus next to the
// program's own folder, such as /usr/lib/videoplus for /usr/bin/videoplus.
func Bundled(name string) (string, bool) {
	dirs := []string{}
	if exe, err := os.Executable(); err == nil {
		dirs = append(dirs, filepath.Dir(exe))
	}
	if home := os.Getenv(HomeEnv); home != "" {
		dirs = append(dirs, home)
	}
	for _, dir := range dirs {
		p := filepath.Join(dir, "..", "lib", "videoplus", name)
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p, true
		}
	}
	return "", false
}
