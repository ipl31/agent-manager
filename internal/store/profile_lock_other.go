//go:build !unix && !windows

package store

import (
	"fmt"
	"runtime"
)

func TryProfileLock(string) (func(), bool, error) {
	return nil, false, fmt.Errorf("cannot lock the profile on %s", runtime.GOOS)
}
