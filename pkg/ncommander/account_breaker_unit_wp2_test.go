package ncommander

import (
	"context"
	"testing"
	"time"

	"gdrive_mirror_wails/test/simulation/testutil"
)

// Unit level: breakers are independent per key and carry the account label;
// SetCircuitBreaker keeps the legacy single-breaker mode for tests.
func TestEngine_BreakersArePerAccount(t *testing.T) {
	rec := newCBRecorder()
	e := NewTransferEngine(nil, rec.emitter(t))
	t.Cleanup(e.CancelAllJobs)

	gA, _ := newMockDriveSource(t, false)
	gA.SetAccountInfo("acc_A", "")
	gB, _ := newMockDriveSource(t, false)
	gB.SetAccountInfo("acc_B", "")
	keyA, labelA := breakerKeyFor(gA)
	keyB, _ := breakerKeyFor(gB)
	keyL, _ := breakerKeyFor(NewLocalFileSource())
	if keyA == keyB || keyA == keyL || keyB == keyL || labelA != "acc_A" {
		t.Fatalf("keys A=%q B=%q local=%q label A=%q", keyA, keyB, keyL, labelA)
	}

	// Throttle identity wins: two sources over services of the same account
	// (default source without ID + per-account source) share one breaker.
	g1, m := newMockDriveSource(t, true)
	srv2, err := m.DriveServiceWithBackoff(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	g2 := NewGDriveFileSourceWithAccount(srv2, "acc_X", "")
	if k1, _ := breakerKeyFor(g1); k1 != func() string { k, _ := breakerKeyFor(g2); return k }() {
		t.Fatal("sources of the same account must share a breaker key")
	}

	cbA := e.breakerFor(keyA, "acc_A")
	cbB := e.breakerFor(keyB, "acc_B")
	if cbA == cbB || e.breakerFor(keyA, "acc_A") != cbA {
		t.Fatal("one breaker per key")
	}
	cbA.OnTransferError(googleErr(testutil.ReasonRateLimitExceeded429))
	if cbA.State() != CircuitOpen || cbB.State() != CircuitClosed {
		t.Fatalf("A=%s B=%s, want OPEN / CLOSED", cbA.State(), cbB.State())
	}
	if st := cbA.GetStatus(); st.Account != "acc_A" {
		t.Fatalf("status account %q", st.Account)
	}
	if e.GetCircuitBreaker() != cbA {
		t.Fatal("GetCircuitBreaker must expose the breaker that is not closed")
	}
	e.ResumeCircuitBreaker()
	if cbA.State() != CircuitHalfOpen {
		t.Fatalf("ResumeCircuitBreaker: A=%s, want HALF_OPEN", cbA.State())
	}
	waitFor(t, func() bool { return rec.openedFor()["acc_A"] == 1 })

	override := NewCircuitBreaker(nil)
	defer override.Close()
	e.SetCircuitBreaker(override)
	if e.breakerFor(keyB, "acc_B") != override || e.GetCircuitBreaker() != override {
		t.Fatal("SetCircuitBreaker must route every key to the given breaker")
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not met in time")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
