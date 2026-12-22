//go:build unix

package sessioncmd

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// A command whose own pane closes while it starts a pane dies only once
// that pane has a row or is gone, so the hangup cannot strand it untracked.
func TestHoldTerminationRaisesTheSignalOnceTheSectionEnds(t *testing.T) {
	if marker := os.Getenv("AM_HOLD_TERMINATION_MARKER"); marker != "" {
		_ = holdTermination(func() error {
			if err := syscall.Kill(os.Getpid(), syscall.SIGHUP); err != nil {
				return err
			}
			time.Sleep(200 * time.Millisecond)
			return os.WriteFile(marker, []byte("section"), 0o644)
		})
		time.Sleep(2 * time.Second)
		_ = os.WriteFile(marker, []byte("outlived"), 0o644)
		return
	}
	marker := filepath.Join(t.TempDir(), "marker")
	cmd := exec.Command(os.Args[0], "-test.run=^TestHoldTerminationRaisesTheSignalOnceTheSectionEnds$")
	cmd.Env = append(os.Environ(), "AM_HOLD_TERMINATION_MARKER="+marker)
	err := cmd.Run()
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		t.Fatalf("held process = %v, want it ended by the hangup", err)
	}
	if status, ok := exit.Sys().(syscall.WaitStatus); !ok || !status.Signaled() || status.Signal() != syscall.SIGHUP {
		t.Fatalf("held process ended with %v, want SIGHUP", exit)
	}
	got, err := os.ReadFile(marker)
	if err != nil || string(got) != "section" {
		t.Fatalf("marker = %q, %v; want the section finished and nothing after it", got, err)
	}
}
