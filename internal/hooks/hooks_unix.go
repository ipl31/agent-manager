//go:build !windows

package hooks

import (
	"errors"
	"os"
	"syscall"
)

// installScriptExt names the install script sh runs.
const installScriptExt = ".install.sh"

func installScriptContent(body string) []byte {
	return []byte(body)
}

func readMailbox(path string) ([]byte, error) {
	return os.ReadFile(path)
}

func moveMailbox(from, to string) error {
	return os.Rename(from, to)
}

func removeMailbox(path string) error {
	return os.Remove(path)
}

func lockStatusFile(file *os.File) error {
	for {
		err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX)
		if !errors.Is(err, syscall.EINTR) {
			return err
		}
	}
}
