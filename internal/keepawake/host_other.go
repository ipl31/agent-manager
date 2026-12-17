//go:build !darwin && !linux && !windows

package keepawake

import (
	"context"
	"errors"
)

func acquireHost(context.Context) (lease, error) {
	return lease{}, errors.New("idle-sleep assertions are unavailable")
}
