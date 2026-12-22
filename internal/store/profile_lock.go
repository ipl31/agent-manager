package store

import (
	"errors"
	"time"
)

var ErrLifecycleBusy = errors.New("another archive, restore, or relaunch is still in progress; try again")

// lifecycleLockWait covers a relaunch, which holds the lock while its pane
// starts, so a second command queues behind it instead of failing.
const (
	lifecycleLockWait = 30 * time.Second
	lifecycleLockPoll = 50 * time.Millisecond
)

// LockLifecycle serializes archive and relaunch across processes sharing
// the database without holding a SQLite write lock while a pane starts or stops.
func (s *Store) LockLifecycle() (release func(), err error) {
	return lockWithin(s.path+".lifecycle.lock", lifecycleLockWait)
}

// lockWithin polls instead of blocking in flock or LockFileEx, so the wait
// is bounded the same way on every platform.
func lockWithin(path string, wait time.Duration) (func(), error) {
	deadline := time.Now().Add(wait)
	for {
		release, acquired, err := TryProfileLock(path)
		if err != nil {
			return nil, err
		}
		if acquired {
			return release, nil
		}
		if !time.Now().Before(deadline) {
			return nil, ErrLifecycleBusy
		}
		time.Sleep(lifecycleLockPoll)
	}
}
