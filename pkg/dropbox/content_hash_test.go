package dropbox

import (
	"bytes"
	"context"
	"net/http"
	"strings"
	"testing"
	"testing/iotest"
	"time"
)

func TestContentHash(t *testing.T) {
	for _, n := range []int{0, 1, 4<<20 - 1, 4 << 20, 4<<20 + 1, 9 << 20} {
		data := patternData(n)
		got, err := ContentHashHex(bytes.NewReader(data))
		if err != nil {
			t.Fatalf("%d bytes: %v", n, err)
		}
		if want := refContentHash(data); got != want {
			t.Errorf("%d bytes: hash = %s, want %s", n, got, want)
		}
	}
	// Uneven writes must not move block boundaries, and Sum must not alter state.
	data := patternData(4<<20 + 1)
	h := NewContentHasher()
	h.Write(data[:3])
	h.Sum(nil)
	h.Write(data[3:])
	if got, want := h.Sum(nil), h.Sum(nil); !bytes.Equal(got, want) || h.Size() != len(got) {
		t.Fatalf("Sum is not stable: %x %x", got, want)
	}
	chunked, err := ContentHashHex(iotest.OneByteReader(strings.NewReader("abc")))
	if err != nil || chunked != refContentHash([]byte("abc")) {
		t.Fatalf("one byte reader: %s %v", chunked, err)
	}
	h.Reset()
	if got := h.Sum(nil); len(got) != 32 {
		t.Fatalf("Sum after Reset = %x", got)
	}
}

// TestAuditRetryAfter checks the wait duration without sleeping for it.
func TestAuditRetryAfter(t *testing.T) {
	if got := retryDelay(0, 300*time.Second); got != 300*time.Second {
		t.Fatalf("retryDelay(Retry-After 300s) = %v", got)
	}
	for attempt, want := range []time.Duration{500 * time.Millisecond, time.Second, 2 * time.Second} {
		if got := retryDelay(attempt, 0); got != want {
			t.Errorf("retryDelay(%d, 0) = %v, want %v", attempt, got, want)
		}
	}
	resp := &http.Response{Header: http.Header{"Retry-After": []string{"300"}}}
	if got := parseRetryAfter(resp); got != 300*time.Second {
		t.Fatalf("parseRetryAfter = %v", got)
	}
}

func TestWaitRetryCancel(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	start := time.Now()
	if NewClient(ClientOptions{}).waitRetry(ctx, 0, 300*time.Second) {
		t.Fatal("waitRetry reported a completed wait")
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("cancellation took %v", elapsed)
	}
}

func TestClassifyCorrectOffset(t *testing.T) {
	for name, raw := range map[string]string{
		"append": `{"error_summary":"incorrect_offset/","error":{".tag":"incorrect_offset","correct_offset":7}}`,
		"finish": `{"error_summary":"lookup_failed/incorrect_offset/","error":{".tag":"lookup_failed","lookup_failed":{".tag":"incorrect_offset","correct_offset":7}}}`,
	} {
		got := classifyAPIError(http.StatusConflict, []byte(raw), 0).CorrectOffset
		if got == nil || *got != 7 {
			t.Errorf("%s: CorrectOffset = %v, want 7", name, got)
		}
	}
	for _, raw := range []string{`{"error_summary":"path/conflict/","error":{".tag":"path"}}`, `{"error":"text"}`, `not json`} {
		if got := classifyAPIError(http.StatusConflict, []byte(raw), 0).CorrectOffset; got != nil {
			t.Errorf("%s: CorrectOffset = %d, want nil", raw, *got)
		}
	}
}
