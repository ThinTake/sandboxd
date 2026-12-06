//go:build windows

package code

import (
	"path/filepath"
	"strings"
)

// scriptArg returns the path passed to an interpreter. A WSL bash.exe cannot
// open Windows drive paths, so translate them to their /mnt/<drive> form. Native
// Windows interpreters (python3.exe, node.exe, go.exe, rustc.exe) keep the
// Windows path.
func scriptArg(runtimePath, scriptPath string) string {
	if isWSLBash(runtimePath) {
		return windowsPathToWSL(scriptPath)
	}
	return scriptPath
}

func isWSLBash(path string) bool {
	base := strings.ToLower(filepath.Base(path))
	if base != "bash.exe" && base != "wsl.exe" {
		return false
	}
	slashed := strings.ToLower(filepath.ToSlash(path))
	return strings.Contains(slashed, "/system32/") || strings.Contains(slashed, "/windowsapps/")
}

func windowsPathToWSL(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		return path
	}
	volume := filepath.VolumeName(abs)
	if volume == "" {
		return filepath.ToSlash(abs)
	}
	rest := strings.TrimPrefix(abs, volume)
	rest = strings.ReplaceAll(rest, `\`, "/")
	drive := strings.ToLower(strings.TrimSuffix(volume, ":"))
	return "/mnt/" + drive + rest
}
