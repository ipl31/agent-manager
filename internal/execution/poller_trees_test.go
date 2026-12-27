package execution

import (
	"testing"
	"time"

	"github.com/YoanWai/agent-manager/internal/sysstat"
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
