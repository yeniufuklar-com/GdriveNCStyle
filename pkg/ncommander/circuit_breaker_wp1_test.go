package ncommander

// WP1: only RateLimited (immediately) and Network (after N consecutive)
// errors open the breaker. Permanent Google errors (Drive full, daily limit,
// permission) never do: they stop the job instead (see halt_wp1_test.go).

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"gdrive_mirror_wails/test/simulation/testutil"
	"google.golang.org/api/googleapi"
)

// googleErr builds the *googleapi.Error the Drive client returns for a
// catalogued reason.
func googleErr(reason string) *googleapi.Error {
	s := testutil.MustError(reason)
	return &googleapi.Error{
		Code:    s.Code,
		Message: s.Message,
		Body:    string(s.Body()),
		Errors:  []googleapi.ErrorItem{{Reason: s.Reason, Message: s.Message}},
	}
}

func newTestBreaker(t *testing.T) *CircuitBreaker {
	t.Helper()
	cb := NewCircuitBreakerWithConfig(CircuitBreakerConfig{BackoffLadder: []int{60}, TickInterval: time.Hour})
	t.Cleanup(cb.Close)
	return cb
}

func TestCircuitBreaker_PermanentClassesDoNotTrip(t *testing.T) {
	for _, reason := range []string{
		testutil.ReasonStorageQuotaExceeded,
		testutil.ReasonDailyLimitExceeded,
		testutil.ReasonForbidden,
		testutil.ReasonInsufficientFilePermissions,
		testutil.ReasonAuthError,
		testutil.ReasonNotFound,
	} {
		gErr := googleErr(reason)
		variants := map[string]error{
			"typed":        gErr,
			"wrapped_w":    fmt.Errorf("hedef yazılamadı: %w", gErr),
			"flattened_v":  fmt.Errorf("hedef yazılamadı: %v", gErr), // type lost, text only
			"plain_string": errors.New(gErr.Error()),
		}
		for name, err := range variants {
			cb := newTestBreaker(t)
			for i := 0; i < 10; i++ {
				cb.OnTransferError(err)
			}
			if cb.State() != CircuitClosed {
				t.Errorf("%s/%s: breaker %s after 10 errors, want CLOSED (err: %v)", reason, name, cb.State(), err)
			}
		}
	}
}

func TestCircuitBreaker_RateLimitedTripsImmediately(t *testing.T) {
	for _, reason := range []string{
		testutil.ReasonRateLimitExceeded,
		testutil.ReasonRateLimitExceeded429,
		testutil.ReasonUserRateLimitExceeded,
	} {
		for name, err := range map[string]error{
			"typed":       googleErr(reason),
			"flattened_v": fmt.Errorf("upload: %v", googleErr(reason)),
		} {
			cb := newTestBreaker(t)
			cb.OnTransferError(err)
			if cb.State() != CircuitOpen {
				t.Errorf("%s/%s: breaker %s after one error, want OPEN", reason, name, cb.State())
			}
		}
	}
}

func TestCircuitBreaker_PermanentErrorDuringCanaryClosesBreaker(t *testing.T) {
	cb := newTestBreaker(t)
	cb.OnTransferError(googleErr(testutil.ReasonUserRateLimitExceeded))
	cb.ResumeCircuitBreaker() // -> HALF_OPEN
	if cb.State() != CircuitHalfOpen {
		t.Fatalf("state %s, want HALF_OPEN", cb.State())
	}
	// The canary now hits "Drive full": the rate limit is no longer what
	// blocks the job, so the breaker must not keep cycling OPEN/HALF_OPEN.
	cb.OnTransferError(googleErr(testutil.ReasonStorageQuotaExceeded))
	if cb.State() != CircuitClosed {
		t.Fatalf("state %s after permanent canary failure, want CLOSED", cb.State())
	}
}
