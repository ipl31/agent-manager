package store

import "errors"

var ErrLifecycleBusy = errors.New("another archive, restore, or relaunch is in progress; try again")

// LockLifecycle serializes archive and relaunch across processes sharing
// the database without holding a SQLite write lock while a pane starts or stops.
func (s *Store) LockLifecycle() (release func(), err error) {
	release, acquired, err := TryProfileLock(s.path + ".lifecycle.lock")
	if err != nil {
		return nil, err
	}
	if !acquired {
		return nil, ErrLifecycleBusy
	}
	return release, nil
}
