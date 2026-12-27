package execution

import (
	"maps"
	"os"
	"slices"
	"time"

	"github.com/YoanWai/agent-manager/internal/store"
	"github.com/YoanWai/agent-manager/internal/sysstat"
)

type processTreeSample struct {
	at       time.Time
	roots    map[int]string
	trees    map[int]sysstat.ProcStat
	memTotal uint64
}

func (s *processTreeSample) refresh(now time.Time, roots map[int]string, scan func([]int) map[int]sysstat.ProcStat) bool {
	if now.Sub(s.at) < statsSampleEvery && maps.Equal(roots, s.roots) {
		return false
	}
	if len(roots) == 0 {
		*s = processTreeSample{}
		return false
	}
	trees := scan(slices.Collect(maps.Keys(roots)))
	ncpu := sysstat.LogicalCPUs()
	memTotal, _ := sysstat.MemTotalBytes()
	elapsed := now.Sub(s.at).Seconds()
	for pid, stat := range trees {
		previous := s.trees[pid]
		if previous.OK && roots[pid] == s.roots[pid] && elapsed > 0.05 {
			stat.CPUPercent = sysstat.HostCPUFromDelta(max(stat.CPUSeconds-previous.CPUSeconds, 0), elapsed, ncpu)
		} else {
			stat.CPUPercent = sysstat.HostCPUPercent(stat.PCPU, ncpu)
		}
		stat.RamPercent = sysstat.HostRAMPercent(stat.RSS, memTotal)
		trees[pid] = stat
	}
	*s = processTreeSample{at: now, roots: roots, trees: trees, memTotal: memTotal}
	return true
}

// A shell can lose or gain its agent without changing the pane PID. Probe
// after capture before delivering input or acting on a possible stale hook.
func (p *Runner) paneLiveness(sess store.Session, pid int, cachedAlive, hasInput bool) (alive, canCheckDelivery bool) {
	checkExit := false
	if !cachedAlive && p.clis[sess.Tool].StatusHooks != nil {
		_, err := os.Stat(p.hooks.StatusFile(sess.ID))
		checkExit = !os.IsNotExist(err)
	}
	if !hasInput && !checkExit {
		return true, false
	}
	stat := sysstat.Trees([]int{pid})[pid]
	return !stat.OK || stat.Procs > 1, hasInput && stat.OK
}
