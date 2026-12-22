package store

import (
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func TestLockWithinWaitsForRelease(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lifecycle.lock")
	release, err := lockWithin(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		time.Sleep(200 * time.Millisecond)
		release()
	}()
	start := time.Now()
	second, err := lockWithin(path, 10*time.Second)
	if err != nil {
		t.Fatalf("second lock = %v, want it to wait for the first", err)
	}
	defer second()
	if waited := time.Since(start); waited < 150*time.Millisecond {
		t.Fatalf("second lock returned after %v, before the first was released", waited)
	}
}

func TestLockWithinGivesUpAfterWait(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lifecycle.lock")
	release, err := lockWithin(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if _, err := lockWithin(path, 150*time.Millisecond); !errors.Is(err, ErrLifecycleBusy) {
		t.Fatalf("lock while held = %v, want %v", err, ErrLifecycleBusy)
	}
}
