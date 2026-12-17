package keepawake

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/YoanWai/agent-manager/internal/wsl"
)

func acquireHost(ctx context.Context) (lease, error) {
	if wsl.Detect() {
		return acquireWSL(ctx)
	}
	return acquireLinux(ctx)
}

const linuxRecheckInterval = 5 * time.Second

const inhibitReason = "Managed sessions have work in flight"
const inhibitorCommand = "printf 'ready\\n'; exec /bin/cat >/dev/null"

func acquireLinux(ctx context.Context) (lease, error) {
	gnome, gnomeErr := acquireGNOME(ctx)
	logind, logindErr := acquireLogind(ctx)
	switch {
	case gnomeErr != nil && logindErr != nil:
		return lease{}, errors.Join(gnomeErr, logindErr)
	case gnomeErr != nil:
		logind.scope = "logind only"
		return logind, nil
	case logindErr != nil:
		gnome.scope = "GNOME only"
		return gnome, nil
	}

	released := make(chan struct{})
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		select {
		case <-gnome.ended:
		case <-logind.ended:
		case <-released:
		}
	}()
	return lease{scope: "GNOME + logind", ended: ended, release: func() {
		close(released)
		gnome.release()
		logind.release()
	}}, nil
}

func acquireGNOME(ctx context.Context) (lease, error) {
	address := os.Getenv("DBUS_SESSION_BUS_ADDRESS")
	if address == "" {
		// An SSH login or a lingering manager can share the desktop user's bus.
		address = fmt.Sprintf("unix:path=/run/user/%d/bus", os.Getuid())
	}
	probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	owner := func(ctx context.Context) (string, error) {
		output, err := exec.CommandContext(ctx, "busctl", "--address="+address,
			"call", "org.freedesktop.DBus", "/org/freedesktop/DBus", "org.freedesktop.DBus",
			"GetNameOwner", "s", "org.gnome.SessionManager").Output()
		return strings.TrimSpace(string(output)), err
	}
	initialOwner, err := owner(probeCtx)
	if err != nil {
		return lease{}, err
	}
	// The suspend flag is separate from GNOME's idle flag, which also
	// inhibits screen locking and blanking.
	cmd := exec.Command("gnome-session-inhibit", "--inhibit", "suspend", "--app-id", "agent-manager",
		"--reason", inhibitReason, "/bin/sh", "-c", inhibitorCommand)
	cmd.Env = append(os.Environ(), "DBUS_SESSION_BUS_ADDRESS="+address)
	acquired, err := acquireCommand(probeCtx, cmd)
	if err != nil {
		return lease{}, err
	}
	return watchLinuxLease(acquired, linuxRecheckInterval, func(ctx context.Context) bool {
		current, err := owner(ctx)
		return err == nil && current == initialOwner
	}), nil
}

func logindSleepsWhenIdle(ctx context.Context) bool {
	action, err := exec.CommandContext(ctx, "busctl", "--system", "get-property", "org.freedesktop.login1",
		"/org/freedesktop/login1", "org.freedesktop.login1.Manager", "IdleAction").Output()
	if err != nil {
		return false
	}
	switch strings.TrimSpace(string(action)) {
	case `s "suspend"`, `s "hibernate"`, `s "hybrid-sleep"`, `s "suspend-then-hibernate"`, `s "sleep"`:
		return true
	default:
		return false
	}
}

func acquireLogind(ctx context.Context) (lease, error) {
	// The idle lock cancels whichever action logind configured, including
	// automatic locking. A sleep lock would also catch explicit suspend.
	if !logindSleepsWhenIdle(ctx) {
		return lease{}, errors.New("logind has no confirmed sleep-related idle action")
	}
	cmd := exec.Command("systemd-inhibit", "--what=idle", "--mode=block",
		"--who=agent-manager", "--why="+inhibitReason,
		"/bin/sh", "-c", inhibitorCommand)
	acquired, err := acquireCommand(ctx, cmd)
	if err != nil {
		return lease{}, err
	}
	return watchLinuxLease(acquired, linuxRecheckInterval, logindSleepsWhenIdle), nil
}

// End the lease when logind reloads a different idle policy or GNOME loses
// its bus name. Neither change necessarily stops the inhibitor helper.
func watchLinuxLease(acquired lease, interval time.Duration, valid func(context.Context) bool) lease {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer acquired.release()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-acquired.ended:
				return
			case <-ticker.C:
				probeCtx, stop := context.WithTimeout(ctx, time.Second)
				stillValid := valid(probeCtx)
				stop()
				if !stillValid {
					return
				}
			}
		}
	}()
	return lease{ended: done, release: func() {
		cancel()
		<-done
	}}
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
