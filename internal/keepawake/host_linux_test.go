package keepawake

import (
	"context"
	"errors"
	"os/exec"
	"testing"
	"time"
)

func TestCommandLeaseWaitsForReadinessAndEndsOnPipeClose(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	cmd := exec.Command("/bin/sh", "-c", "printf 'ready\\r\\n'; read -r line; exit 0")
	got, err := acquireCommand(ctx, cmd)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-got.ended:
		t.Fatal("helper exited before release")
	default:
	}
	got.release()
	if !cmd.ProcessState.Success() {
		t.Fatalf("helper was not released by EOF: %v", cmd.ProcessState)
	}
}

func TestCommandLeaseCleansUpFailedStarts(t *testing.T) {
	t.Run("failure before ready", func(t *testing.T) {
		cmd := exec.Command("/bin/sh", "-c", "exit 1")
		if _, err := acquireCommand(context.Background(), cmd); err == nil {
			t.Fatal("helper exited without acquiring an assertion")
		}
	})
	t.Run("canceled before ready", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		cmd := exec.Command("/bin/sh", "-c", "read -r line; exit 0")
		if _, err := acquireCommand(ctx, cmd); !errors.Is(err, context.Canceled) || !cmd.ProcessState.Success() {
			t.Fatalf("canceled helper: err %v, process %v", err, cmd.ProcessState)
		}
	})
}
