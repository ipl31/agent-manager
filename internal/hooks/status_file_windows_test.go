//go:build windows

package hooks

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestStatusFileRetriesSharingViolations(t *testing.T) {
	for _, name := range []string{"read", "remove"} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "session.status")
			if err := os.WriteFile(path, []byte("waiting"), 0o600); err != nil {
				t.Fatal(err)
			}
			widePath, err := windows.UTF16PtrFromString(path)
			if err != nil {
				t.Fatal(err)
			}
			handle, err := windows.CreateFile(widePath, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
			if err != nil {
				t.Fatal(err)
			}
			closed := make(chan error, 1)
			time.AfterFunc(100*time.Millisecond, func() { closed <- windows.CloseHandle(handle) })
			err = WithStatusFile(path, func(file StatusFile) error {
				if name == "remove" {
					return file.Remove()
				}
				data, err := file.Read()
				if err == nil && string(data) != "waiting" {
					t.Errorf("status = %q, want waiting", data)
				}
				return err
			})
			if closeErr := <-closed; closeErr != nil {
				t.Fatal(closeErr)
			}
			if err != nil {
				t.Fatal(err)
			}
			if name == "remove" {
				if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
					t.Fatalf("removed status still exists: %v", err)
				}
			}
		})
	}
}
