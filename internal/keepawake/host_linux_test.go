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

func linuxInhibitorFixture(t *testing.T) (ownerPath, logPath string) {
	t.Helper()
	dir := t.TempDir()
	for name, script := range map[string]string{
		"busctl": `
case "$1" in
	--system) printf 's "%s"\n' "$TEST_IDLE_ACTION" ;;
	--address=*) test "$*" = "--address=unix:path=/desktop/bus call org.freedesktop.DBus /org/freedesktop/DBus org.freedesktop.DBus NameHasOwner s org.gnome.SessionManager" || exit 1
		printf 'b %s\n' "$(/bin/cat "$TEST_GNOME_OWNER")" ;;
esac
`,
		"systemd-inhibit": `
test "$1" = --what=idle && test "$2" = --mode=block || exit 1
printf 'logind\n' >> "$TEST_INHIBITORS"
shift 4
exec "$@"
`,
		"gnome-session-inhibit": `
printf 'GNOME\n' >> "$TEST_INHIBITORS"
exit 1
`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+script), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir)
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path=/desktop/bus")
	ownerPath, logPath = filepath.Join(dir, "owner"), filepath.Join(dir, "inhibitors")
	t.Setenv("TEST_GNOME_OWNER", ownerPath)
	t.Setenv("TEST_INHIBITORS", logPath)
	return ownerPath, logPath
}

func TestLinuxKeepsSleepInhibitorsSeparateFromLocking(t *testing.T) {
	for _, test := range []struct {
		action, gnome string
		scope         string
	}{
		{action: "lock", gnome: "true"},
		{action: "ignore", gnome: "false"},
		{action: "poweroff", gnome: "false"},
		{action: "suspend", gnome: "false", scope: "logind only · keeping awake"},
		{action: "hibernate", gnome: "true", scope: "GNOME idle sleep unprotected · logind active"},
	} {
		t.Run(test.action, func(t *testing.T) {
			ownerPath, logPath := linuxInhibitorFixture(t)
			writeGNOMEState(t, ownerPath, test.gnome)
			t.Setenv("TEST_IDLE_ACTION", test.action)
			controller := Controller{acquire: acquireLogind}
			defer controller.Close()
			got := controller.Update(context.Background(), Activity{Working: 1})
			if got.Active != (test.scope != "") || got.Unavailable != (test.scope == "") || got.Scope != test.scope {
				t.Fatalf("state = %+v, want scope %q", got, test.scope)
			}
			want := ""
			if test.scope != "" {
				want = "logind\n"
			}
			assertInhibitors(t, logPath, want)
		})
	}
}

func TestLinuxReportsGNOMELoginWithoutReplacingLogindInhibitor(t *testing.T) {
	ownerPath, logPath := linuxInhibitorFixture(t)
	t.Setenv("TEST_IDLE_ACTION", "suspend")
	writeGNOMEState(t, ownerPath, "false")
	controller := Controller{acquire: acquireLogind}
	defer controller.Close()
	activity := Activity{Working: 1}
	got := controller.Update(context.Background(), activity)
	if !got.Active || got.Scope != "logind only · keeping awake" {
		t.Fatalf("initial state = %+v", got)
	}
	original := controller.lease.ended
	writeGNOMEState(t, ownerPath, "true")
	deadline := time.Now().Add(2*linuxRecheckInterval + time.Second)
	for got.Scope != "GNOME idle sleep unprotected · logind active" && time.Now().Before(deadline) {
		time.Sleep(25 * time.Millisecond)
		got = controller.Update(context.Background(), activity)
	}
	if !got.Active || got.Scope != "GNOME idle sleep unprotected · logind active" || controller.lease.ended != original {
		t.Fatalf("state after desktop login = %+v, same lease = %v", got, controller.lease.ended == original)
	}
	assertInhibitors(t, logPath, "logind\n")
}

func writeGNOMEState(t *testing.T, ownerPath, value string) {
	t.Helper()
	if err := os.WriteFile(ownerPath, []byte(value), 0o600); err != nil {
		t.Fatal(err)
	}
}

func assertInhibitors(t *testing.T, logPath, want string) {
	t.Helper()
	inhibitors, err := os.ReadFile(logPath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if string(inhibitors) != want {
		t.Fatalf("inhibitors = %q, want %q", inhibitors, want)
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
