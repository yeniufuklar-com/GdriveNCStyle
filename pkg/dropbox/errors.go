package dropbox

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

var (
	ErrNotFound          = errors.New("dropbox: not found")
	ErrConflict          = errors.New("dropbox: conflict")
	ErrAuth              = errors.New("dropbox: authentication failed")
	ErrInsufficientSpace = errors.New("dropbox: insufficient space")
	ErrRateLimited       = errors.New("dropbox: rate limited")
	ErrNotConfigured     = errors.New("dropbox: app key not configured")
	ErrInvalidMode       = errors.New("dropbox: invalid access mode")
)

// APIError is a Dropbox HTTP/API error with its mapped sentinel in Err.
type APIError struct {
	StatusCode int
	Tag        string
	Summary    string
	RetryAfter time.Duration
	Err        error
}

func (e *APIError) Error() string {
	if e == nil {
		return "dropbox API error"
	}
	detail := e.Summary
	if detail == "" {
		detail = e.Tag
	}
	if detail == "" {
		detail = "bilinmeyen hata"
	}
	return fmt.Sprintf("Dropbox API hatası (HTTP %d): %s", e.StatusCode, detail)
}

func (e *APIError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Err
}

func (e *APIError) retryable() bool {
	if e == nil {
		return false
	}
	if e.Err != nil && errors.Is(e.Err, ErrRateLimited) {
		return true
	}
	return e.StatusCode >= 500
}

func classifyAPIError(status int, raw []byte, retryAfter time.Duration) *APIError {
	var body struct {
		ErrorSummary string `json:"error_summary"`
		Error        any    `json:"error"`
	}
	_ = json.Unmarshal(raw, &body)
	summary := strings.TrimSpace(body.ErrorSummary)
	if summary == "" {
		summary = strings.TrimSpace(string(raw))
	}
	lower := strings.ToLower(summary)
	err := &APIError{
		StatusCode: status,
		Summary:    summary,
		RetryAfter: retryAfter,
	}
	switch {
	case status == 401 || status == 403:
		err.Err = ErrAuth
	case status == 429 || strings.Contains(lower, "too_many_requests") || strings.Contains(lower, "too_many_write_operations"):
		err.Err = ErrRateLimited
	case strings.Contains(lower, "insufficient_space"):
		err.Err = ErrInsufficientSpace
	case strings.Contains(lower, "not_found") || strings.Contains(lower, "not found"):
		err.Err = ErrNotFound
	case status == 409 || strings.Contains(lower, "conflict") || strings.Contains(lower, "already_exists") || strings.Contains(lower, "already exists"):
		err.Err = ErrConflict
	}
	return err
}
