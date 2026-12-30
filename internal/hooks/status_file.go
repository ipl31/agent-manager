package hooks

import (
	"errors"
	"io/fs"
	"os"
)

// StatusFile is a status mailbox held exclusively by one hook writer.
type StatusFile struct {
	path string
}

// WithStatusFile serializes hook writers across processes. Keep the lock
// file in place so every waiter locks the same file as the current writer.
func WithStatusFile(path string, update func(StatusFile) error) error {
	lock, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := lockStatusFile(lock); err != nil {
		return err
	}
	return update(StatusFile{path: path})
}

func (file StatusFile) Read() ([]byte, error) {
	return readMailbox(file.path)
}

func (file StatusFile) Write(state string) error {
	return WriteWhole(file.path, state)
}

func (file StatusFile) Remove() error {
	err := removeMailbox(file.path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}
