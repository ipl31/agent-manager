package keepawake

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"testing/synctest"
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

func TestLinuxKeepsSleepInhibitorsSeparateFromLocking(t *testing.T) {
	dir := t.TempDir()
	for name, script := range map[string]string{
		"busctl": `
case "$1" in
	--system) printf 's "%s"\n' "$TEST_IDLE_ACTION" ;;
	--address=*) test "$*" = "--address=unix:path=/desktop/bus call org.freedesktop.DBus /org/freedesktop/DBus org.freedesktop.DBus GetNameOwner s org.gnome.SessionManager" || exit 1
		test "$TEST_GNOME_PRESENT" = true || exit 1
		printf 's ":1.2"\n' ;;
esac
`,
		"systemd-inhibit": `
test "$1" = --what=idle && test "$2" = --mode=block || exit 1
printf 'logind\n' >> "$TEST_INHIBITORS"
shift 4
exec "$@"
`,
		"gnome-session-inhibit": `
test "$1" = --inhibit && test "$2" = suspend || exit 1
if [ "$TEST_GNOME_FAILS" = true ]; then exit 1; fi
printf 'GNOME\n' >> "$TEST_INHIBITORS"
shift 6
exec "$@"
`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+script), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir)
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path=/desktop/bus")

	for _, test := range []struct {
		action, gnome, gnomeFails string
		inhibitors, scope         string
	}{
		{action: "lock", gnome: "false"},
		{action: "ignore", gnome: "false"},
		{action: "poweroff", gnome: "false"},
		{action: "lock", gnome: "true", inhibitors: "GNOME\n", scope: "GNOME only"},
		{action: "suspend", gnome: "false", inhibitors: "logind\n", scope: "logind only"},
		{action: "hibernate", gnome: "true", inhibitors: "GNOME\nlogind\n", scope: "GNOME + logind"},
		{action: "suspend-then-hibernate", gnome: "true", gnomeFails: "true", inhibitors: "logind\n", scope: "logind only"},
		{action: "lock", gnome: "true", gnomeFails: "true"},
	} {
		t.Run(test.action+"/"+test.gnome+"/"+test.gnomeFails, func(t *testing.T) {
			logPath := filepath.Join(t.TempDir(), "inhibitors")
			t.Setenv("TEST_IDLE_ACTION", test.action)
			t.Setenv("TEST_GNOME_PRESENT", test.gnome)
			t.Setenv("TEST_GNOME_FAILS", test.gnomeFails)
			t.Setenv("TEST_INHIBITORS", logPath)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			controller := Controller{acquire: acquireLinux}
			defer controller.Close()
			got := controller.Update(ctx, Activity{Working: 1})
			if got.Active != (test.scope != "") || got.Unavailable != (test.scope == "") || got.Scope != test.scope {
				t.Fatalf("state = %+v, want scope %q", got, test.scope)
			}
			inhibitors, err := os.ReadFile(logPath)
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				t.Fatal(err)
			}
			if string(inhibitors) != test.inhibitors {
				t.Fatalf("inhibitors = %q, want %q", inhibitors, test.inhibitors)
			}
		})
	}
}

func TestLinuxLeaseReleasesWhenPolicyChanges(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		released := make(chan struct{})
		locking := make(chan struct{})
		got := watchLinuxLease(lease{release: func() { close(released) }}, time.Second,
			func(context.Context) bool {
				select {
				case <-locking:
					return false
				default:
					return true
				}
			})
		defer got.release()
		time.Sleep(time.Second)
		synctest.Wait()
		select {
		case <-released:
			t.Fatal("the inhibitor ended while its policy still allowed it")
		default:
		}
		close(locking)
		time.Sleep(time.Second)
		synctest.Wait()
		select {
		case <-got.ended:
		default:
			t.Fatal("the inhibitor stayed active after its policy changed")
		}
	})
}
