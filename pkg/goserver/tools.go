package goserver

import "sync"

// nativeToolsDir is set by the Android host before StartServer. Native helper
// executables are packaged as jniLibs so the installer extracts them into
// applicationInfo.nativeLibraryDir, the only app-writable location Android
// allows execve from on recent releases.
var (
	toolsDirMu     sync.Mutex
	nativeToolsDir string
)

func setNativeToolsDir(dir string) {
	toolsDirMu.Lock()
	nativeToolsDir = dir
	toolsDirMu.Unlock()
}

func configuredToolsDir() string {
	toolsDirMu.Lock()
	defer toolsDirMu.Unlock()
	return nativeToolsDir
}

// SetToolsDir sets the directory containing libalass.so, libffmpeg.so and
// libffprobe.so. Call it before StartServer. Exported for gomobile bind.
//
//export SetToolsDir
func SetToolsDir(dir string) {
	setNativeToolsDir(dir)
}
