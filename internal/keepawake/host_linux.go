package keepawake

import (
	"bufio"
	"context"
	"errors"
	"os/exec"
	"time"

	"github.com/YoanWai/agent-manager/internal/wsl"
)

func acquireHost(ctx context.Context) (lease, error) {
	if wsl.Detect() {
		return acquireWSL(ctx)
	}
	// A sleep inhibitor can change the effect of the lid or suspend key.
	// The idle lock applies only to logind's automatic idle action.
	cmd := exec.Command("systemd-inhibit", "--what=idle", "--mode=block",
		"--who=agent-manager", "--why=Managed sessions have work in flight",
		"/bin/sh", "-c", "printf 'ready\\n'; exec /bin/cat >/dev/null")
	return acquireCommand(ctx, cmd)
}

// acquireCommand waits for the child to confirm acquisition. The pipe ties
// its lifetime to ours, including when the manager dies without cleanup.
func acquireCommand(ctx context.Context, cmd *exec.Cmd) (lease, error) {
	input, err := cmd.StdinPipe()
	if err != nil {
		return lease{}, err
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		input.Close()
		return lease{}, err
	}
	if err := cmd.Start(); err != nil {
		input.Close()
		output.Close()
		return lease{}, err
	}

	ready := make(chan bool, 1)
	ended := make(chan struct{})
	go func() {
		line, _ := bufio.NewReader(output).ReadString('\n')
		ready <- line == "ready\n" || line == "ready\r\n"
		_ = cmd.Wait()
		close(ended)
	}()
	release := func() {
		_ = input.Close()
		select {
		case <-ended:
		case <-time.After(time.Second):
			_ = output.Close()
			_ = cmd.Process.Kill()
			<-ended
		}
	}
	select {
	case ok := <-ready:
		if ok {
			return lease{release: release, ended: ended}, nil
		}
	case <-ctx.Done():
		release()
		return lease{}, ctx.Err()
	}
	release()
	return lease{}, errors.New("idle-sleep helper could not acquire an assertion")
}
