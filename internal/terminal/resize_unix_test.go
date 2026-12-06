//go:build !windows

package terminal

import (
	"strings"
	"testing"
	"time"
)

// TestUnixPTYResizeAppliesToTerminal verifies the real PTY path: after
// Resize, tput reads the new dimensions from the kernel terminal driver.
// This test is compile-checked on Windows but only runs on Unix.
func TestUnixPTYResizeAppliesToTerminal(t *testing.T) {
	manager := newTestManager(t, 1)
	session, err := manager.Start("", "")
	if err != nil {
		t.Fatalf("Start() error = %v", err)
	}
	defer manager.Delete(session.ID)

	sub, _ := session.Subscribe()
	defer sub.Close()

	colsMarker := "resize-cols-" + time.Now().Format("150405.000000")
	rowsMarker := "resize-rows-" + time.Now().Format("150405.000000")
	// tput output is not uniquely tagged, so print markers around the values.
	command := "printf '" + colsMarker + ":%s\\n' \"$(tput cols)\"; printf '" + rowsMarker + ":%s\\n' \"$(tput lines)\"\n"

	if err := session.Resize(132, 43); err != nil {
		t.Fatalf("Resize() error = %v", err)
	}
	if _, err := session.Write([]byte(command)); err != nil {
		t.Fatalf("Write() error = %v", err)
	}

	// Wait for the tagged value, not just the marker: a real PTY echoes the
	// command text, which also contains the marker names.
	output := waitForOutput(t, sub, rowsMarker+":43")
	for _, want := range []string{colsMarker + ":132", rowsMarker + ":43"} {
		if !strings.Contains(output, want) {
			t.Fatalf("output = %q, want %q", output, want)
		}
	}
}
