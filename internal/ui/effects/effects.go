// Package effects is the UI's ordered work queue: FIFO lanes of jobs that
// run off the Bubble Tea update path, the lifetime that admits and drains
// them, and the bookkeeping a quit reads. It knows no request type; the root
// names each request, picks its lane and says which jobs may not overlap.
package effects

import (
	"cmp"
	"errors"
	"slices"
	"sync"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// ErrStopped is the completion of a job that reached the worker after the
// queue stopped admitting work.
var ErrStopped = errors.New("UI effects have stopped")

// Request is the work a job carries. It names itself for a quit notice.
type Request interface{ EffectName() string }

// Copier is a request holding maps or slices its caller still owns; Copy
// gives the queue its own before the job is pushed.
type Copier interface{ EffectCopy() Request }

// Copy is request as the queue keeps it.
func Copy(request Request) Request {
	if copier, ok := request.(Copier); ok {
		return copier.EffectCopy()
	}
	return request
}

// Runner is a request that runs against S, the services its package declares.
// The package never sees the manager that captures them.
type Runner[S any] interface {
	Request
	Run(S) (Result, error)
}

// Binder captures services for a request that runs against S, false for
// any other request.
func Binder[S any](services func() S) func(Request) (func() (Result, error), bool) {
	return func(request Request) (func() (Result, error), bool) {
		runner, ok := request.(Runner[S])
		if !ok {
			return nil, false
		}
		captured := services()
		return func() (Result, error) { return runner.Run(captured) }, true
	}
}

// Result is what a job's work returns; the root applies it by request type.
type Result = any

// Completed is the message a job's command returns.
type Completed struct {
	ID         uint64
	Result     Result
	Err        error
	FinishedAt time.Time
}

// Job is one queued unit of work. Chain groups jobs that one decision
// queued, so a failure can drop the rest of its chain.
type Job struct {
	ID, Chain uint64
	Request   Request
	Command   tea.Cmd
}

// Lane runs one job at a time, in order.
type Lane struct {
	Active  *Job
	Pending []*Job
}

// Lifetime admits work until the queue stops, and counts what is running.
type Lifetime struct {
	mu      sync.Mutex
	closed  bool
	running sync.WaitGroup
}

// Begin admits one job, false once the queue has stopped.
func (l *Lifetime) Begin() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return false
	}
	l.running.Add(1)
	return true
}

// Done ends a job Begin admitted.
func (l *Lifetime) Done() { l.running.Done() }

// CloseAndWait refuses new work and waits up to limit for running work,
// reporting whether it all finished.
func (l *Lifetime) CloseAndWait(limit time.Duration) bool {
	l.mu.Lock()
	l.closed = true
	l.mu.Unlock()
	finished := make(chan struct{})
	go func() {
		l.running.Wait()
		close(finished)
	}()
	select {
	case <-finished:
		return true
	case <-time.After(limit):
		return false
	}
}

// Command wraps work as the job's tea.Cmd. The work runs at most once; a
// second call returns the first completion, so a command batched twice
// never repeats a write.
func Command(id uint64, lifetime *Lifetime, work func() (Result, error)) tea.Cmd {
	var once sync.Once
	var completed Completed
	return func() tea.Msg {
		once.Do(func() {
			completed.ID = id
			if !lifetime.Begin() {
				completed.Err = ErrStopped
				return
			}
			defer lifetime.Done()
			completed.Result, completed.Err = work()
			completed.FinishedAt = time.Now()
		})
		return completed
	}
}

// Queue runs general work, focus input and remote calls on separate lanes,
// with one additional FIFO lane per quick-send destination.
type Queue struct {
	NextID, NextChain   uint64
	Main, Input, Remote Lane
	panes               map[PaneKey]*Lane
	Lifetime            *Lifetime
	// Quitting refuses new work while the accepted work drains.
	Quitting  bool
	Abandoned []string
}

type PaneKey struct{ Host, ID string }

func (q *Queue) Pane(key PaneKey) *Lane {
	lane := q.panes[key]
	if lane == nil {
		if q.panes == nil {
			q.panes = make(map[PaneKey]*Lane)
		}
		lane = &Lane{}
		q.panes[key] = lane
	}
	return lane
}

// Lanes is every lane, in the order a quit drain waits on them.
func (q *Queue) Lanes() []*Lane {
	lanes := []*Lane{&q.Main, &q.Input, &q.Remote}
	for _, lane := range q.panes {
		lanes = append(lanes, lane)
	}
	slices.SortFunc(lanes[3:], func(a, b *Lane) int {
		first := func(lane *Lane) uint64 {
			if lane.Active != nil {
				return lane.Active.ID
			}
			if len(lane.Pending) > 0 {
				return lane.Pending[0].ID
			}
			return 0
		}
		return cmp.Compare(first(a), first(b))
	})
	return lanes
}

// Push queues work on lane, at the front when first is set: a follow-up
// runs before what was queued after the job that asked for it.
func (q *Queue) Push(lane *Lane, request Request, chain uint64, first bool, work func() (Result, error)) {
	if q.Lifetime == nil {
		q.Lifetime = &Lifetime{}
	}
	q.NextID++
	job := &Job{ID: q.NextID, Chain: chain, Request: request, Command: Command(q.NextID, q.Lifetime, work)}
	if first {
		lane.Pending = append([]*Job{job}, lane.Pending...)
	} else {
		lane.Pending = append(lane.Pending, job)
	}
}

// Next starts each idle lane unless a conflicting job is running or was
// accepted earlier. Focus input can skip a blocked pane; the other lanes
// keep their own FIFO order.
func (q *Queue) Next(conflict func(a, b *Job) bool) tea.Cmd {
	var commands []tea.Cmd
	lanes := q.Lanes()
	for _, lane := range lanes {
		if lane.Active != nil {
			continue
		}
		for i, job := range lane.Pending {
			if blocked(lanes, lane, job, conflict) {
				if lane == &q.Input {
					continue
				}
				break
			}
			lane.Active = job
			lane.Pending = slices.Delete(lane.Pending, i, i+1)
			commands = append(commands, job.Command)
			break
		}
	}
	if q.Quitting {
		if _, busy := q.FirstUnfinished(); !busy {
			return tea.Quit
		}
	}
	return tea.Batch(commands...)
}

func blocked(lanes []*Lane, own *Lane, job *Job, conflict func(a, b *Job) bool) bool {
	for _, lane := range lanes {
		if lane == own {
			continue
		}
		if lane.Active != nil && conflict(job, lane.Active) {
			return true
		}
		for _, pending := range lane.Pending {
			if pending.ID < job.ID && conflict(job, pending) {
				return true
			}
		}
	}
	return false
}

// Finish takes the job a completion names off its lane; nil when no lane
// is running it.
func (q *Queue) Finish(id uint64) *Job {
	finish := func(lane *Lane) *Job {
		job := lane.Active
		if job == nil || job.ID != id {
			return nil
		}
		lane.Active = nil
		return job
	}
	for _, lane := range []*Lane{&q.Main, &q.Input, &q.Remote} {
		if job := finish(lane); job != nil {
			return job
		}
	}
	for key, lane := range q.panes {
		if job := finish(lane); job != nil {
			if len(lane.Pending) == 0 {
				delete(q.panes, key)
			}
			return job
		}
	}
	return nil
}

// FirstUnfinished is the job a quit drain waits on first: the running
// main-lane job, then its queue, then the other lanes.
func (q *Queue) FirstUnfinished() (*Job, bool) {
	for _, lane := range q.Lanes() {
		if lane.Active != nil {
			return lane.Active, true
		}
		if len(lane.Pending) > 0 {
			return lane.Pending[0], true
		}
	}
	return nil, false
}

// Abandon answers a second quit while the drain waits: it drops the queues
// and records what may or may not have happened, rather than leaving a stuck
// effect as the only way out being kill -9.
func (q *Queue) Abandon(name func(Request) string) tea.Cmd {
	for _, lane := range q.Lanes() {
		if lane.Active != nil {
			q.Abandoned = append(q.Abandoned, name(lane.Active.Request)+" was still running")
		}
		for _, job := range lane.Pending {
			q.Abandoned = append(q.Abandoned, name(job.Request)+" never started")
		}
		lane.Pending = nil
	}
	return tea.Quit
}

// Stop refuses new work and waits up to limit for running work; a quit the
// user forced waits for nothing. Work that outlives the wait is recorded in
// Abandoned.
func (q *Queue) Stop(limit time.Duration, name func(Request) string) {
	if q.Lifetime == nil {
		return
	}
	if len(q.Abandoned) > 0 {
		limit = 0
	}
	if !q.Lifetime.CloseAndWait(limit) && len(q.Abandoned) == 0 {
		for _, lane := range q.Lanes() {
			if lane.Active != nil {
				q.Abandoned = append(q.Abandoned, name(lane.Active.Request)+" was still running")
			}
		}
	}
}
