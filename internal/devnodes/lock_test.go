package devnodes

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestGroupLockPermanentFailureDoesNotRetry(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "service.lock"), 0700); err != nil {
		t.Fatal(err)
	}
	prev := current.Swap(&group{root: root})
	defer current.Store(prev)
	attempts := 0
	_, err := RetryGroup(t.Context(), func() (struct{}, error) {
		attempts++
		if attempts > 1 {
			t.Fatal("permanent group lock error was retried")
		}
		unlock, err := TryLockGroup()
		if err == nil {
			unlock()
		}
		return struct{}{}, err
	})
	if err == nil || errors.Is(err, ErrGroupBusy) {
		t.Fatalf("expected a permanent lock error, got %v", err)
	}
}

func TestRetryGroupRechecksOnlyRefusedAcquisitions(t *testing.T) {
	prev := current.Swap(&group{root: t.TempDir()})
	defer current.Store(prev)
	unlock, err := TryLockGroup()
	if err != nil {
		t.Fatal(err)
	}
	attempts := 0
	saved := errors.New("write failed after acquisition")
	_, err = RetryGroup(t.Context(), func() (struct{}, error) {
		attempts++
		release, err := TryLockGroup()
		if attempts == 1 {
			unlock()
			if err != ErrGroupBusy {
				t.Fatalf("second owner granted: %v", err)
			}
			return struct{}{}, err
		}
		if err != nil {
			t.Fatal(err)
		}
		release()
		return struct{}{}, saved
	})
	if err != saved || attempts != 2 {
		t.Fatalf("unexpected retry: %v after %d attempts", err, attempts)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	_, err = RetryGroup(ctx, func() (struct{}, error) {
		cancel()
		return struct{}{}, ErrGroupBusy
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
