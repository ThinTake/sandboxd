//go:build !windows

package code

// scriptArg returns the path passed to an interpreter. Unix paths need no
// translation.
func scriptArg(_, scriptPath string) string { return scriptPath }
