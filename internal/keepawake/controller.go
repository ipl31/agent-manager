// Package keepawake holds a host idle-sleep assertion while managed work needs it.
package keepawake

import (
	"context"
	"time"
)

type Activity struct {
	Working int
	Queued  int
}

type State struct {
	Activity
	Active      bool
	Unavailable bool
	Scope       string
}

type lease struct {
	release func()
	ended   <-chan struct{}
	scope   func() string
}

type Controller struct {
	acquire func(context.Context) (lease, error)
	lease   lease
	retryAt time.Time
}

func New() *Controller {
	return &Controller{acquire: acquireHost}
}

func (c *Controller) Update(ctx context.Context, activity Activity) State {
	if activity == (Activity{}) {
		c.Close()
		c.retryAt = time.Time{}
		return State{}
	}
	state := State{Activity: activity}
	select {
	case <-c.lease.ended:
		c.Close()
	default:
	}
	if c.lease.release == nil && !time.Now().Before(c.retryAt) {
		acquireCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		acquired, err := c.acquire(acquireCtx)
		cancel()
		if err != nil {
			c.retryAt = time.Now().Add(30 * time.Second)
		} else {
			c.lease = acquired
		}
	}
	state.Active = c.lease.release != nil
	state.Unavailable = !state.Active
	if c.lease.scope != nil {
		state.Scope = c.lease.scope()
	}
	return state
}

func (c *Controller) Close() {
	if c.lease.release != nil {
		c.lease.release()
		c.lease = lease{}
	}
}
