package cloudrelay

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"
)

// RCPost calls one rc method of an rclone daemon.
type RCPost func(ctx context.Context, rcPath string, payload, out any) error

// ControlStatsGroup is the stats group of every call that is not a copy. rclone
// keeps a limited number of groups and evicts the oldest, so calls without a
// group (one job/N group each) would push out a running copy's counters.
const ControlStatsGroup = "gdt_control"

// WithControlGroup adds ControlStatsGroup to a payload that names no group.
func WithControlGroup(payload any) any {
	if payload == nil {
		return map[string]any{"_group": ControlStatsGroup}
	}
	m, ok := payload.(map[string]any)
	if !ok || m["_group"] != nil {
		return payload
	}
	out := make(map[string]any, len(m)+1)
	for k, v := range m {
		out[k] = v
	}
	out["_group"] = ControlStatsGroup
	return out
}

// JobEndTimeout bounds the wait for a stopped job to end. It also bounds how
// long a cancelled copy delays shutdown.
var JobEndTimeout = 15 * time.Second

const (
	jobEndCallTimeout = 3 * time.Second
	jobEndPoll        = 200 * time.Millisecond
	// StatusErrorLimit is how many job/status errors in a row end the watch.
	StatusErrorLimit = 5
)

// ErrJobMayBeRunning means rclone may still be writing the target.
var ErrJobMayBeRunning = errors.New("rclone işinin bittiği doğrulanamadı; hedefe hâlâ yazılıyor olabilir")

// UnconfirmedJobError is a failed copy whose rclone job could not be seen to
// end. Confirm tries again to stop it and returns nil once it has ended.
type UnconfirmedJobError struct {
	Cause   error
	Confirm func(context.Context) error
}

func (e *UnconfirmedJobError) Error() string {
	return fmt.Sprintf("%v (%v)", e.Cause, ErrJobMayBeRunning)
}

func (e *UnconfirmedJobError) Unwrap() []error { return []error{e.Cause, ErrJobMayBeRunning} }

// IsJobNotFound reports rclone's answer for a job it no longer holds.
func IsJobNotFound(err error) bool {
	return err != nil && strings.Contains(strings.ToLower(err.Error()), "job not found")
}

func rcCall(ctx context.Context, post RCPost, rcPath string, payload, out any) error {
	callCtx, cancel := context.WithTimeout(ctx, jobEndCallTimeout)
	defer cancel()
	return post(callCtx, rcPath, payload, out)
}

func pause(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(jobEndPoll):
		return nil
	}
}

// StopJob stops the job of one copy and waits until it has ended. A restarted
// rcd reuses job IDs, so a job under another group means ours is gone.
func StopJob(ctx context.Context, post RCPost, jobID int64, group string) error {
	for {
		var st struct {
			Finished bool   `json:"finished"`
			Group    string `json:"group"`
		}
		err := rcCall(ctx, post, "job/status", map[string]any{"jobid": jobID}, &st)
		if IsJobNotFound(err) || (err == nil && (st.Finished || (st.Group != "" && st.Group != group))) {
			return nil
		}
		// Stop even when the status is unreadable.
		_ = rcCall(ctx, post, "job/stop", map[string]any{"jobid": jobID}, nil)
		if pErr := pause(ctx); pErr != nil {
			return pErr
		}
	}
}

// StopGroupJobs stops every running job whose stats group matches and waits
// until two looks in a row find none. It serves a copy whose job ID is unknown.
func StopGroupJobs(ctx context.Context, post RCPost, match func(group string) bool) error {
	for quiet := 0; ; {
		var list struct {
			JobIDs     []int64  `json:"jobids"`
			RunningIDs *[]int64 `json:"runningIds"`
		}
		clean := rcCall(ctx, post, "job/list", map[string]any{}, &list) == nil
		ids := list.JobIDs
		if list.RunningIDs != nil {
			ids = *list.RunningIDs
		}
		for _, id := range ids {
			var st struct {
				Finished bool   `json:"finished"`
				Group    string `json:"group"`
			}
			switch err := rcCall(ctx, post, "job/status", map[string]any{"jobid": id}, &st); {
			case IsJobNotFound(err):
			case err != nil:
				clean = false
			case !st.Finished && match(st.Group):
				_ = rcCall(ctx, post, "job/stop", map[string]any{"jobid": id}, nil)
				clean = false
			}
		}
		if clean {
			quiet++
		} else {
			quiet = 0
		}
		if quiet >= 2 {
			return nil
		}
		if err := pause(ctx); err != nil {
			return err
		}
	}
}

// endJob runs stop within JobEndTimeout, independent of the caller's context.
func endJob(cause error, stop func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(context.Background(), JobEndTimeout)
	defer cancel()
	if stop(ctx) != nil {
		return &UnconfirmedJobError{Cause: cause, Confirm: stop}
	}
	return cause
}

// AbandonJob is every exit from watching a job that is not known to have
// finished: it returns cause once the job has ended, else an UnconfirmedJobError.
func AbandonJob(post RCPost, jobID int64, group string, cause error) error {
	return endJob(cause, func(ctx context.Context) error { return StopJob(ctx, post, jobID, group) })
}

// AbandonStart handles a start request without a usable reply: the job may be
// running under its unique group.
func AbandonStart(post RCPost, group string, cause error) error {
	var opErr *net.OpError
	if errors.As(cause, &opErr) && opErr.Op == "dial" {
		return cause // the request never left
	}
	return endJob(cause, func(ctx context.Context) error {
		return StopGroupJobs(ctx, post, func(g string) bool { return g == group })
	})
}

// TargetMatches reports whether both files have one size and one MD5. It proves
// a copy whose counters are gone.
func TargetMatches(ctx context.Context, post RCPost, srcFs any, srcRemote string, dstFs any, dstRemote string) bool {
	stat := func(fs any, remote string) (int64, string) {
		var resp struct {
			Item *struct {
				Size   int64             `json:"Size"`
				Hashes map[string]string `json:"Hashes"`
			} `json:"item"`
		}
		err := post(ctx, "operations/stat", map[string]any{"fs": fs, "remote": remote, "opt": map[string]any{"showHash": true}}, &resp)
		if err != nil || resp.Item == nil {
			return -1, ""
		}
		return resp.Item.Size, resp.Item.Hashes["md5"]
	}
	size, sum := stat(srcFs, srcRemote)
	if size < 0 || sum == "" {
		return false
	}
	dstSize, dstSum := stat(dstFs, dstRemote)
	return dstSize == size && strings.EqualFold(sum, dstSum)
}
