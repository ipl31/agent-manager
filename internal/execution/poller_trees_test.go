package execution

import (
	"testing"
	"time"

	"github.com/YoanWai/agent-manager/internal/status"
	"github.com/YoanWai/agent-manager/internal/sysstat"
	"github.com/YoanWai/agent-manager/internal/testenv"
	"github.com/YoanWai/agent-manager/internal/testfixture"
)

func TestProcessTreeSampleCadence(t *testing.T) {
	var sample processTreeSample
	now := time.Now()
	ncpu := sysstat.LogicalCPUs()
	scans := 0
	scan := func(pids []int) map[int]sysstat.ProcStat {
		scans++
		trees := make(map[int]sysstat.ProcStat, len(pids))
		for _, pid := range pids {
			trees[pid] = sysstat.ProcStat{OK: true, CPUSeconds: float64(scans) * 2, PCPU: 10}
		}
		return trees
	}
	roots := map[int]string{7: "first", 8: "second"}
	sample.refresh(now, roots, scan)
	firstCPU := sysstat.HostCPUPercent(10, ncpu)
	if got := sample.trees[7].CPUPercent; scans != 1 || got != firstCPU {
		t.Fatalf("initial sample: %d scans, CPU %v want %v", scans, got, firstCPU)
	}
	for _, elapsed := range []time.Duration{time.Millisecond, time.Second, statsSampleEvery - time.Nanosecond} {
		sample.refresh(now.Add(elapsed), map[int]string{8: "second", 7: "first"}, scan)
		if got := sample.trees[7].CPUPercent; scans != 1 || got != firstCPU || sample.at != now {
			t.Fatalf("cached sample at %v: %d scans, CPU %v, sample time %v", elapsed, scans, got, sample.at)
		}
	}
	now = now.Add(statsSampleEvery)
	sample.refresh(now, roots, scan)
	want := sysstat.HostCPUFromDelta(2, statsSampleEvery.Seconds(), ncpu)
	if got := sample.trees[7].CPUPercent; scans != 2 || got != want {
		t.Fatalf("scheduled sample: %d scans, CPU %v want %v", scans, got, want)
	}

	sample.refresh(now.Add(time.Second), map[int]string{7: "first", 9: "second"}, scan)
	if len(sample.trees) != 2 || sample.trees[8].OK || scans != 3 {
		t.Fatalf("PID change: %d scans, trees %v", scans, sample.trees)
	}
	if got := sample.trees[9].CPUPercent; got != firstCPU {
		t.Fatalf("replacement PID CPU = %v want first-sample CPU %v", got, firstCPU)
	}
	if got, want := sample.trees[7].CPUPercent, sysstat.HostCPUFromDelta(2, 1, ncpu); got != want {
		t.Fatalf("retained PID CPU = %v want %v", got, want)
	}
	sample.refresh(now.Add(2*time.Second), nil, scan)
	if scans != 3 || len(sample.trees) != 0 || !sample.at.IsZero() {
		t.Fatalf("empty sample: %d scans, trees %v, time %v", scans, sample.trees, sample.at)
	}
}

func TestPollChecksChildExitAndRelaunchUnderSamePanePID(t *testing.T) {
	m := buildModel(t)
	sess := spawnedSession(t, m, "claude-hooked")
	panes, err := m.tmux.Panes()
	testenv.Must(t, err)
	pid := panes[sess.ID].PID
	waitForChild := func(want bool) {
		t.Helper()
		if !testenv.WaitFor(5*time.Second, func() bool {
			stat := sysstat.Trees([]int{pid})[pid]
			return stat.OK && (stat.Procs > 1) == want
		}) {
			t.Fatalf("pane PID %d did not reach child present = %t", pid, want)
		}
	}
	waitForChild(true)
	m.poller.processTrees.at = time.Time{}
	testenv.Must(t, m.poller.Step().Err)
	if stat := m.poller.processTrees.trees[pid]; stat.Procs < 2 {
		t.Fatalf("expected an agent in the cached tree: %+v", stat)
	}

	testenv.Must(t, m.tmux.SendKeys(sess.ID, "C-c"))
	waitForChild(false)
	// Give the cached live-agent path a resting hook and a queued message.
	writeHookStatus(t, m, sess.ID, status.Idle)
	id := queueMessage(t, m, sess.ID, "do not deliver to the shell")
	m.poller.processTrees.at = time.Now()
	sample := m.poller.processTrees.at
	testenv.Must(t, m.poller.Step().Err)
	msg, queued, err := m.store.HeadMessage(sess.ID)
	testenv.Must(t, err)
	if !queued || msg.ID != id || !msg.ClaimedAt.IsZero() {
		t.Fatalf("message was acted on after the child exited: %+v, queued = %t", msg, queued)
	}
	if m.poller.processTrees.at != sample {
		t.Fatal("the delivery gate resampled the gauges")
	}
	testenv.Must(t, m.store.MarkDropped(id, time.Now()))

	m.poller.processTrees.at = time.Time{}
	testenv.Must(t, m.poller.Step().Err)
	if _, ok := m.hooks.Read(sess.ID); ok {
		t.Fatal("the next shell-only sample did not clear the stale hook")
	}
	if stat := m.poller.processTrees.trees[pid]; stat.Procs != 1 {
		t.Fatalf("expected only the shell in the cached tree: %+v", stat)
	}
	testenv.Must(t, m.tmux.RunInPane(sess.ID, nil, m.cfg.CLIs[sess.Tool].Command))
	waitForChild(true)
	writeHookStatus(t, m, sess.ID, status.Working)
	m.poller.processTrees.at = time.Now()
	sample = m.poller.processTrees.at
	testenv.Must(t, m.poller.Step().Err)
	if report, ok := m.hooks.Read(sess.ID); !ok || report.State != status.Working || m.poller.processTrees.at != sample {
		t.Fatalf("new child lost its hook or resampled the gauges: %+v, found = %t", report, ok)
	}
}

func TestPollDefersInboxUntilItAdoptsTheReplacementCLI(t *testing.T) {
	m := buildModel(t)
	sess := spawnedSession(t, m, "claude-hooked")
	panes, err := m.tmux.Panes()
	testenv.Must(t, err)
	pid := panes[sess.ID].PID
	replacement := testfixture.HookedCatProcess()
	if !testenv.WaitFor(5*time.Second, func() bool {
		for _, child := range sysstat.Trees([]int{pid})[pid].Children {
			if executableName(child) == replacement {
				return true
			}
		}
		return false
	}) {
		t.Fatal("the pane never showed the replacement binary")
	}

	// Represent a pane that still has the previous tool on its stored row.
	testenv.Must(t, m.store.UpdateTool(sess.ID, "ready-tool"))
	testenv.Must(t, m.tmux.SendText(sess.ID, "❯ "))
	settledPane(t, m, sess.ID, "❯")
	testenv.Must(t, m.poller.Step().Err)
	m.poller.binaries = ToolBinaries{"ready-tool": "muse", "claude-hooked": replacement}
	id := queueMessage(t, m, sess.ID, "wait for the replacement CLI")
	m.poller.processTrees.at = time.Now()
	sample := m.poller.processTrees.at
	testenv.Must(t, m.poller.Step().Err)
	msg, queued, err := m.store.HeadMessage(sess.ID)
	testenv.Must(t, err)
	if !queued || msg.ID != id || !msg.ClaimedAt.IsZero() {
		t.Fatalf("delivery used the old tool: %+v, queued = %t", msg, queued)
	}
	if m.poller.processTrees.at != sample {
		t.Fatal("the delivery gate resampled the gauges")
	}

	testenv.Must(t, m.store.MarkDropped(id, time.Now()))
	m.poller.processTrees.at = time.Time{}
	testenv.Must(t, m.poller.Step().Err)
	current, err := m.store.Get(sess.ID)
	testenv.Must(t, err)
	if current.Tool != "claude-hooked" {
		t.Fatalf("tool after the next gauge sample = %q, want claude-hooked", current.Tool)
	}
}
