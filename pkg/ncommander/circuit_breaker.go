package ncommander

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"

	"google.golang.org/api/googleapi"
)

// CircuitState represents the 3 states of the adaptive circuit breaker
type CircuitState int

const (
	CircuitClosed   CircuitState = 0 // Normal operation
	CircuitOpen     CircuitState = 1 // Cooldown / Wait
	CircuitHalfOpen CircuitState = 2 // Canary trial
)

func (s CircuitState) String() string {
	switch s {
	case CircuitClosed:
		return "CLOSED"
	case CircuitOpen:
		return "OPEN"
	case CircuitHalfOpen:
		return "HALF_OPEN"
	default:
		return "UNKNOWN"
	}
}

// CircuitBreakerEvent is the payload emitted on the "nc:circuit_breaker" event
type CircuitBreakerEvent struct {
	State            string `json:"state"`
	RemainingSeconds int    `json:"remaining_seconds"`
	BackoffSeconds   int    `json:"backoff_seconds"`
	Reason           string `json:"reason"`
}

// CircuitBreakerConfig provides configuration options for CircuitBreaker
type CircuitBreakerConfig struct {
	MaxConsecutiveErrors int
	BackoffLadder        []int
	TickInterval         time.Duration
	OnEvent              func(event CircuitBreakerEvent)
}

// CircuitBreaker implements a 3-state adaptive circuit breaker with canary probing and manual resume
type CircuitBreaker struct {
	mu sync.Mutex

	state                CircuitState
	consecutiveNetErrors int
	maxConsecutiveErrors int
	backoffLadder        []int
	backoffStep          int
	currentBackoff       int
	remainingSec         int
	reason               string

	canaryInFlight bool
	stateChange    chan struct{}

	tickInterval time.Duration
	tickerCancel context.CancelFunc

	onEvent func(event CircuitBreakerEvent)
}

// NewCircuitBreaker creates a new CircuitBreaker with default production settings:
// 5 consecutive errors trigger OPEN, backoff ladder 15s -> 30s -> 60s (max 60s), 1s tick.
func NewCircuitBreaker(onEvent func(CircuitBreakerEvent)) *CircuitBreaker {
	return NewCircuitBreakerWithConfig(CircuitBreakerConfig{
		MaxConsecutiveErrors: 5,
		BackoffLadder:        []int{15, 30, 60},
		TickInterval:         1 * time.Second,
		OnEvent:              onEvent,
	})
}

// NewCircuitBreakerWithConfig creates a CircuitBreaker with customized parameters (used in tests)
func NewCircuitBreakerWithConfig(cfg CircuitBreakerConfig) *CircuitBreaker {
	if cfg.MaxConsecutiveErrors <= 0 {
		cfg.MaxConsecutiveErrors = 5
	}
	if len(cfg.BackoffLadder) == 0 {
		cfg.BackoffLadder = []int{15, 30, 60}
	}
	if cfg.TickInterval <= 0 {
		cfg.TickInterval = 1 * time.Second
	}

	return &CircuitBreaker{
		state:                CircuitClosed,
		maxConsecutiveErrors: cfg.MaxConsecutiveErrors,
		backoffLadder:        cfg.BackoffLadder,
		tickInterval:         cfg.TickInterval,
		onEvent:              cfg.OnEvent,
		stateChange:          make(chan struct{}),
	}
}

// State returns current state of the circuit breaker
func (cb *CircuitBreaker) State() CircuitState {
	cb.mu.Lock()
	defer cb.mu.Unlock()
	return cb.state
}

// GetStatus returns a snapshot of current circuit breaker status
func (cb *CircuitBreaker) GetStatus() CircuitBreakerEvent {
	cb.mu.Lock()
	defer cb.mu.Unlock()
	return CircuitBreakerEvent{
		State:            cb.state.String(),
		RemainingSeconds: cb.remainingSec,
		BackoffSeconds:   cb.currentBackoff,
		Reason:           cb.reason,
	}
}

// ConsecutiveNetErrors returns current consecutive network error count
func (cb *CircuitBreaker) ConsecutiveNetErrors() int {
	cb.mu.Lock()
	defer cb.mu.Unlock()
	return cb.consecutiveNetErrors
}

// BackoffSeconds returns the currently configured backoff duration
func (cb *CircuitBreaker) BackoffSeconds() int {
	cb.mu.Lock()
	defer cb.mu.Unlock()
	return cb.currentBackoff
}

// BeforeTransfer blocks until the circuit breaker permits transfer:
// - CLOSED: proceeds immediately
// - OPEN: waits until cooldown timer elapses, manual resume, or context is cancelled
// - HALF_OPEN: permits only 1 worker (canary). Other workers wait for canary result.
func (cb *CircuitBreaker) BeforeTransfer(ctx context.Context) error {
	for {
		cb.mu.Lock()
		if ctx != nil && ctx.Err() != nil {
			cb.mu.Unlock()
			return ctx.Err()
		}

		switch cb.state {
		case CircuitClosed:
			cb.mu.Unlock()
			return nil

		case CircuitHalfOpen:
			if !cb.canaryInFlight {
				// Claim canary execution
				cb.canaryInFlight = true
				cb.mu.Unlock()
				return nil
			}
			// Canary already in-flight; wait until it finishes
			ch := cb.stateChange
			cb.mu.Unlock()

			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-ch:
				// State changed or canary completed; retry loop
			}

		case CircuitOpen:
			ch := cb.stateChange
			cb.mu.Unlock()

			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-ch:
				// State changed; retry loop
			}
		}
	}
}

// OnTransferSuccess signals a successful file transfer:
// - Resets consecutive error counter to 0
// - If in HALF_OPEN (Canary), recovers to CLOSED and resets backoff to initial tier
func (cb *CircuitBreaker) OnTransferSuccess() {
	cb.mu.Lock()
	defer cb.mu.Unlock()

	cb.consecutiveNetErrors = 0

	if cb.state == CircuitHalfOpen {
		cb.state = CircuitClosed
		cb.canaryInFlight = false
		cb.backoffStep = 0
		if len(cb.backoffLadder) > 0 {
			cb.currentBackoff = cb.backoffLadder[0]
		}
		cb.remainingSec = 0
		cb.reason = ""
		cb.notifyStateChangeLocked()
		cb.emitEventLocked()
	}
}

// OnTransferError handles a transfer failure:
// - HTTP 429 ("rateLimitExceeded", "userRateLimitExceeded", "Too Many Requests"): trips immediately to OPEN
// - Network errors (connection reset, broken pipe, i/o timeout, network is unreachable): increments counter; trips at 5
// - In HALF_OPEN (Canary): any failure escalates backoff step (15 -> 30 -> 60) and trips back to OPEN
func (cb *CircuitBreaker) OnTransferError(err error) {
	if err == nil {
		return
	}

	cb.mu.Lock()
	defer cb.mu.Unlock()

	// 1. Canary failure in HALF_OPEN
	if cb.state == CircuitHalfOpen {
		if cb.backoffStep < len(cb.backoffLadder)-1 {
			cb.backoffStep++
		}
		cb.canaryInFlight = false
		reason := fmt.Sprintf("Canary denemesi başarısız oldu: %v", err)
		cb.tripOpenLocked(reason)
		return
	}

	// 2. HTTP 429 Rate Limit Exceeded
	if isHTTP429Error(err) {
		reason := fmt.Sprintf("Google Drive kota aşımı (HTTP 429): %v", err)
		cb.tripOpenLocked(reason)
		return
	}

	// 3. Network connection errors
	if isNetworkError(err) {
		cb.consecutiveNetErrors++
		if cb.consecutiveNetErrors >= cb.maxConsecutiveErrors {
			reason := fmt.Sprintf("Ağ bağlantı hatası (%d ardışık hata): %v", cb.consecutiveNetErrors, err)
			cb.tripOpenLocked(reason)
		}
		return
	}
}

// ResumeCircuitBreaker manually skips remaining cooldown timer and switches immediately to HALF_OPEN (Canary mode)
func (cb *CircuitBreaker) ResumeCircuitBreaker() {
	cb.mu.Lock()
	defer cb.mu.Unlock()

	if cb.state != CircuitOpen {
		return
	}

	if cb.tickerCancel != nil {
		cb.tickerCancel()
		cb.tickerCancel = nil
	}

	cb.remainingSec = 0
	cb.state = CircuitHalfOpen
	cb.canaryInFlight = false
	cb.reason = "Manuel başlatma: Canary denemesi devrede"
	cb.notifyStateChangeLocked()
	cb.emitEventLocked()
}

// TripOpen trips the circuit breaker to OPEN state with the given reason
func (cb *CircuitBreaker) TripOpen(reason string) {
	cb.mu.Lock()
	defer cb.mu.Unlock()
	cb.tripOpenLocked(reason)
}

// Reset resets the circuit breaker to clean CLOSED state
func (cb *CircuitBreaker) Reset() {
	cb.mu.Lock()
	defer cb.mu.Unlock()

	if cb.tickerCancel != nil {
		cb.tickerCancel()
		cb.tickerCancel = nil
	}

	cb.state = CircuitClosed
	cb.consecutiveNetErrors = 0
	cb.backoffStep = 0
	if len(cb.backoffLadder) > 0 {
		cb.currentBackoff = cb.backoffLadder[0]
	}
	cb.remainingSec = 0
	cb.reason = ""
	cb.canaryInFlight = false
	cb.notifyStateChangeLocked()
	cb.emitEventLocked()
}

// Close stops background tickers
func (cb *CircuitBreaker) Close() {
	cb.mu.Lock()
	defer cb.mu.Unlock()

	if cb.tickerCancel != nil {
		cb.tickerCancel()
		cb.tickerCancel = nil
	}
}

func (cb *CircuitBreaker) tripOpenLocked(reason string) {
	if cb.tickerCancel != nil {
		cb.tickerCancel()
		cb.tickerCancel = nil
	}

	if cb.backoffStep < 0 {
		cb.backoffStep = 0
	}
	if cb.backoffStep >= len(cb.backoffLadder) {
		cb.backoffStep = len(cb.backoffLadder) - 1
	}

	cb.currentBackoff = cb.backoffLadder[cb.backoffStep]
	cb.remainingSec = cb.currentBackoff
	cb.state = CircuitOpen
	cb.canaryInFlight = false
	cb.reason = reason

	cb.notifyStateChangeLocked()
	cb.emitEventLocked()

	tickerCtx, cancel := context.WithCancel(context.Background())
	cb.tickerCancel = cancel

	go cb.runTicker(tickerCtx)
}

func (cb *CircuitBreaker) runTicker(ctx context.Context) {
	ticker := time.NewTicker(cb.tickInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			cb.mu.Lock()
			if cb.state != CircuitOpen {
				cb.mu.Unlock()
				return
			}
			cb.remainingSec--
			if cb.remainingSec <= 0 {
				cb.remainingSec = 0
				cb.state = CircuitHalfOpen
				cb.canaryInFlight = false
				cb.reason = "Canary denemesi (Bekleme süresi doldu)"
				cb.notifyStateChangeLocked()
				cb.emitEventLocked()
				cb.mu.Unlock()
				return
			}
			cb.emitEventLocked()
			cb.mu.Unlock()
		}
	}
}

func (cb *CircuitBreaker) notifyStateChangeLocked() {
	if cb.stateChange != nil {
		close(cb.stateChange)
	}
	cb.stateChange = make(chan struct{})
}

func (cb *CircuitBreaker) emitEventLocked() {
	if cb.onEvent != nil {
		evt := CircuitBreakerEvent{
			State:            cb.state.String(),
			RemainingSeconds: cb.remainingSec,
			BackoffSeconds:   cb.currentBackoff,
			Reason:           cb.reason,
		}
		go cb.onEvent(evt)
	}
}

// isHTTP429Error checks if the error indicates rate limiting or quota exhaustion
func isHTTP429Error(err error) bool {
	if err == nil {
		return false
	}

	var gErr *googleapi.Error
	if errors.As(err, &gErr) {
		if gErr.Code == 429 {
			return true
		}
		for _, item := range gErr.Errors {
			if strings.EqualFold(item.Reason, "rateLimitExceeded") ||
				strings.EqualFold(item.Reason, "userRateLimitExceeded") {
				return true
			}
		}
	}

	msg := strings.ToLower(err.Error())
	if strings.Contains(msg, "ratelimitexceeded") ||
		strings.Contains(msg, "userratelimitexceeded") ||
		strings.Contains(msg, "too many requests") ||
		strings.Contains(msg, "quotaexceeded") ||
		strings.Contains(msg, "status: 429") ||
		strings.Contains(msg, "code 429") ||
		strings.Contains(msg, "http 429") ||
		strings.Contains(msg, "429 too many") {
		return true
	}
	return false
}

// isNetworkError checks if the error indicates a network / connection failure
func isNetworkError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) {
		return false
	}

	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return true
	}

	msg := strings.ToLower(err.Error())
	networkKeywords := []string{
		"connection reset",
		"broken pipe",
		"i/o timeout",
		"network is unreachable",
		"no route to host",
		"connection refused",
		"connection closed",
		"unexpected eof",
		"transport connection broken",
	}
	for _, kw := range networkKeywords {
		if strings.Contains(msg, kw) {
			return true
		}
	}
	return false
}
