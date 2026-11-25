package fsutil

import (
	"errors"
	"fmt"
	"testing"
)

func TestRetryTransientRetriesOnlyTransientErrors(t *testing.T) {
	flaky := errors.New("flaky")
	transientErrors = append(transientErrors, flaky)
	t.Cleanup(func() { transientErrors = transientErrors[:len(transientErrors)-1] })

	calls := 0
	if err := RetryTransient(func() error {
		calls++
		if calls < 3 {
			return fmt.Errorf("read: %w", flaky)
		}
		return nil
	}); err != nil || calls != 3 {
		t.Fatalf("transient: err %v after %d calls", err, calls)
	}

	calls = 0
	hard := errors.New("hard")
	if err := RetryTransient(func() error { calls++; return hard }); !errors.Is(err, hard) || calls != 1 {
		t.Fatalf("hard: err %v after %d calls", err, calls)
	}

	calls = 0
	if err := RetryTransient(func() error { calls++; return flaky }); !errors.Is(err, flaky) || calls != 3 {
		t.Fatalf("persistent transient: err %v after %d calls", err, calls)
	}
}
