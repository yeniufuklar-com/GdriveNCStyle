package cloudrelay

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"time"
)

// ErrTransferNotProven means rclone reported a successful copyfile without
// evidence that it wrote the file. The target may be an older file, so no
// caller may delete the source on this result.
var ErrTransferNotProven = errors.New("aktarım kanıtlanamadı: rclone dosyayı yazdığını bildirmedi (atlanmış olabilir)")

const (
	statsReadAttempts = 3
	statsRetryDelay   = 200 * time.Millisecond
)

var statsGroupSeq atomic.Uint64

// UniqueStatsGroup makes base unique to one copyfile call, so its counters can
// neither be shared with another call nor left over from an earlier attempt.
func UniqueStatsGroup(base string) string {
	return fmt.Sprintf("%s_%x_%x", base, time.Now().UnixNano(), statsGroupSeq.Add(1))
}

// CopyFileConfig is the per-call rclone config of operations/copyfile. Without
// IgnoreTimes rclone skips a target of equal size and mod time and still
// reports success. An rcd without authentication may drop _config, which is why
// ConfirmTransfer is needed as well.
func CopyFileConfig() map[string]any {
	return map[string]any{"IgnoreTimes": true}
}

// ConfirmTransfer reads the finished call's own stats group and succeeds only
// if rclone counted a completed transfer. rclone counts one for every file it
// writes, including empty files and server-side copies; a skipped copy counts
// none. It must run before the group is deleted.
func ConfirmTransfer(ctx context.Context, group string, post func(ctx context.Context, rcPath string, payload, out any) error) error {
	var readErr error
	for attempt := 0; attempt < statsReadAttempts; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(statsRetryDelay):
			}
		}
		var stats struct {
			Transfers *int64 `json:"transfers"`
		}
		if readErr = post(ctx, "core/stats", map[string]any{"group": group, "short": true}, &stats); readErr != nil {
			continue
		}
		if stats.Transfers != nil && *stats.Transfers > 0 {
			return nil
		}
		return ErrTransferNotProven
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return fmt.Errorf("%w: aktarım sayaçları okunamadı: %v", ErrTransferNotProven, readErr)
}
