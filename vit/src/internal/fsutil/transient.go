package fsutil

import (
	"errors"
	"time"
)

// IsTransient reports an error a retry can clear.
func IsTransient(err error) bool {
	for _, t := range transientErrors {
		if errors.Is(err, t) {
			return true
		}
	}
	return false
}

// RetryTransient runs op up to 3 times while it fails with a transient error.
func RetryTransient(op func() error) error {
	var err error
	for attempt := range 3 {
		if attempt > 0 {
			time.Sleep(time.Duration(20*attempt*attempt) * time.Millisecond)
		}
		if err = op(); !IsTransient(err) {
			return err
		}
	}
	return err
}
