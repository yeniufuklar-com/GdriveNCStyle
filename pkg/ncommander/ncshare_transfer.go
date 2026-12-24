package ncommander

import (
	"context"
	"crypto/tls"
	"net"
	"net/http"
	"slices"
	"time"
)

// ncShareAbortGrace is how long an aborted transfer may take to return before
// its connection is closed.
var ncShareAbortGrace = 2 * time.Second

type ncShareConnKey struct{}

// ncShareTransfer is one running download or upload of a share.
type ncShareTransfer struct {
	sessionID string // empty for web link downloads
	path      string
	cancel    context.CancelFunc
	interrupt func() // ends a blocked network read or write
	conn      net.Conn
	aborted   bool
	closer    *time.Timer
}

// beginTransfer registers a running transfer. It reports false when the share
// was stopped or the session revoked after the request passed those checks.
func (inst *NCShareHostInstance) beginTransfer(w http.ResponseWriter, r *http.Request, sessID, relPath string, upload bool) (context.Context, *ncShareTransfer, bool) {
	ctx, cancel := context.WithCancel(r.Context())
	rc := http.NewResponseController(w)
	deadline := rc.SetWriteDeadline
	if upload {
		deadline = rc.SetReadDeadline
	}
	conn, _ := r.Context().Value(ncShareConnKey{}).(net.Conn)
	t := &ncShareTransfer{
		sessionID: sessID,
		path:      relPath,
		cancel:    cancel,
		interrupt: func() { _ = deadline(time.Unix(1, 0)) },
		conn:      conn,
	}

	inst.mu.Lock()
	defer inst.mu.Unlock()
	sess := inst.Sessions[sessID]
	if inst.stopped || (sess != nil && sess.Revoked) {
		cancel()
		return nil, nil, false
	}
	inst.transfers = append(inst.transfers, t)
	if sess != nil {
		sess.ActiveTransfer = relPath
	}
	return ctx, t, true
}

// endTransfer removes the transfer and reports whether the host aborted it.
func (inst *NCShareHostInstance) endTransfer(t *ncShareTransfer) bool {
	inst.mu.Lock()
	defer inst.mu.Unlock()
	t.cancel()
	if t.closer != nil {
		t.closer.Stop()
	}
	inst.transfers = slices.DeleteFunc(inst.transfers, func(o *ncShareTransfer) bool { return o == t })
	if sess := inst.Sessions[t.sessionID]; sess != nil {
		sess.ActiveTransfer = ""
		for _, o := range inst.transfers {
			if o.sessionID == t.sessionID {
				sess.ActiveTransfer = o.path
			}
		}
	}
	return t.aborted
}

func (inst *NCShareHostInstance) abortTransferLocked(t *ncShareTransfer) {
	if t.aborted {
		return
	}
	t.aborted = true
	t.cancel()
	t.interrupt()
	if t.conn == nil {
		return
	}
	// A peer that stopped reading the socket can still hold the handler: an
	// HTTP/2 stream reset cannot be sent to it, and after a failed HTTP/1.1
	// write tls.Conn.Close waits 5 seconds to say goodbye.
	t.closer = time.AfterFunc(ncShareAbortGrace, func() {
		inst.mu.RLock()
		running := slices.Contains(inst.transfers, t)
		inst.mu.RUnlock()
		if !running {
			return
		}
		conn := t.conn
		if tc, ok := conn.(*tls.Conn); ok {
			conn = tc.NetConn() // tls.Conn.Close may wait for the blocked write
		}
		_ = conn.Close()
	})
}

// stopTransfers aborts every transfer and refuses new ones.
func (inst *NCShareHostInstance) stopTransfers() {
	inst.mu.Lock()
	defer inst.mu.Unlock()
	inst.stopped = true
	for _, t := range inst.transfers {
		inst.abortTransferLocked(t)
	}
}
