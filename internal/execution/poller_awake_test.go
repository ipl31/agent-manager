package execution

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/YoanWai/agent-manager/internal/keepawake"
	"github.com/YoanWai/agent-manager/internal/status"
	"github.com/YoanWai/agent-manager/internal/store"
	"github.com/YoanWai/agent-manager/internal/sysstat"
	"github.com/YoanWai/agent-manager/internal/testenv"
	"github.com/YoanWai/agent-manager/internal/tmux"
)

type recordedAwake struct {
	closed bool
}

func (r *recordedAwake) Update(_ context.Context, activity keepawake.Activity) keepawake.State {
	return keepawake.State{Activity: activity, Active: activity != (keepawake.Activity{})}
}

func (r *recordedAwake) Close() { r.closed = true }

func TestWorkInFlightAcrossWorkspace(t *testing.T) {
	sessions := []store.Session{
		{ID: "a", Status: status.Working, TmuxSocket: "ours"},
		{ID: "b", Status: status.Working, TmuxSocket: "ours"},
		{ID: "c", Status: status.Waiting, TmuxSocket: "ours"},
		{ID: "launch", TmuxSocket: "ours"},
		{ID: "other", Status: status.Working, TmuxSocket: "theirs"},
		{ID: "archived", Status: status.Working, Archived: true},
		{ID: "stale", Status: status.Working, TmuxSocket: "ours"},
		{ID: "legacy"},
	}
	panes := map[string]tmux.Pane{"a": {PID: 1}, "b": {PID: 2}, "c": {PID: 3}, "launch": {PID: 4}}
	queued := map[string]int{"c": 2, "other": 1, "archived": 1, "legacy": 1}
	if got := workInFlight(sessions, panes, queued, nil, 1, "ours", true); got != (keepawake.Activity{Working: 2, Queued: 4}) {
		t.Fatalf("workspace activity = %+v", got)
	}
	sessions[0].Status, sessions[1].Status = status.Finished, status.Idle
	if got := workInFlight(sessions, panes, queued, nil, 1, "ours", false); got != (keepawake.Activity{Queued: 3}) {
		t.Fatalf("queued-only activity = %+v", got)
	}
	if got := workInFlight(sessions, panes, nil, map[string]bool{"launch": true}, 0, "ours", false); got != (keepawake.Activity{Working: 1}) {
		t.Fatalf("launch handoff activity = %+v", got)
	}
	if got := workInFlight(sessions, panes, nil, nil, 0, "ours", false); got != (keepawake.Activity{}) {
		t.Fatalf("resting workspace activity = %+v", got)
	}
}

func TestFailedLaunchLeavesShellWithoutInhibitingSleep(t *testing.T) {
	m := buildModel(t)
	sess := store.Session{
		ID: "failed-launch", Name: "failed-launch", Tool: "codex", Cwd: t.TempDir(),
		Status: status.Starting, TmuxSocket: m.tmux.SocketPath(), PendingInputs: []string{"queued launch prompt"},
	}
	command := "false"
	if runtime.GOOS == "windows" {
		command = "cmd.exe /c exit 1"
	}
	testenv.Must(t, m.store.CreateSession(sess))
	testenv.Must(t, m.tmux.Create(sess.ID, sess.Cwd, command, nil, 100, 25))
	if !testenv.WaitFor(10*time.Second, func() bool {
		pane, err := m.tmux.CapturePane(sess.ID)
		return err == nil && strings.Contains(pane, "agent exited")
	}) {
		t.Fatal("failed launch did not leave its shell open")
	}
	if !testenv.WaitFor(5*time.Second, func() bool {
		pid, err := m.tmux.PanePID(sess.ID)
		if err != nil {
			return false
		}
		stat := sysstat.Trees([]int{pid})[pid]
		return stat.OK && stat.Procs == 1
	}) {
		t.Fatal("pane still has a child after the failed launch")
	}
	result := m.poller.Step()
	testenv.Must(t, result.Err)
	if len(result.Snapshot.Sessions) != 1 {
		t.Fatalf("poll listed %d sessions, want 1", len(result.Snapshot.Sessions))
	}
	if result.Snapshot.Panes[sess.ID].PID == 0 || len(result.Snapshot.Sessions[0].PendingInputs) != 1 {
		t.Fatal("expected the shell and its unconsumed launch prompt to remain")
	}
	if got := result.Snapshot.workInFlight; got != (keepawake.Activity{}) {
		t.Fatalf("exited agent with a pending launch prompt counted as work: %+v", got)
	}
}

func TestPollerKeepAwakeFollowsStoredSettingAndCloses(t *testing.T) {
	p, _ := newTestPollerWithSession(t)
	host := &recordedAwake{}
	p.keepAwake, p.interval, p.poke = host, time.Hour, make(chan struct{}, 1)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	steps := make(chan Result, 1)
	results := p.run(ctx, p.awakeStep(ctx, func(ctx context.Context) Result {
		select {
		case result := <-steps:
			return result
		case <-ctx.Done():
			return Result{}
		}
	}))
	defer func() {
		cancel()
		for range results {
		}
		if !host.closed {
			t.Error("poller exited without releasing the inhibitor")
		}
	}()
	poll := func(result Result) Result {
		t.Helper()
		steps <- result
		p.RequestRefresh()
		select {
		case result := <-results:
			return result
		case <-time.After(5 * time.Second):
			t.Fatal("poller did not publish its result")
			return Result{}
		}
	}
	working := Result{Snapshot: Snapshot{workInFlight: keepawake.Activity{Working: 1}}}
	if got := poll(working); got.Snapshot.KeepAwake == nil || !got.Snapshot.KeepAwake.Active {
		t.Fatalf("missing setting should default on: %+v", got.Snapshot.KeepAwake)
	}
	testenv.Must(t, p.store.SetSetting(keepAwakeSetting, "off"))
	failed := errors.New("poll could not refresh")
	if got := poll(Result{Err: failed}); !errors.Is(got.Err, failed) || got.Snapshot.KeepAwake.Active {
		t.Fatalf("disabling during a failed poll should release: %+v", got)
	}
	testenv.Must(t, p.store.SetSetting(keepAwakeSetting, "on"))
	if got := poll(working); !got.Snapshot.KeepAwake.Active {
		t.Fatalf("enable did not take effect: %+v", got.Snapshot.KeepAwake)
	}
}
