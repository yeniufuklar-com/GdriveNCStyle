package dropbox

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

// refContentHash computes the Dropbox content_hash from its definition.
func refContentHash(data []byte) string {
	var sums []byte
	for len(data) > 0 {
		n := min(len(data), 4<<20)
		s := sha256.Sum256(data[:n])
		sums = append(sums, s[:]...)
		data = data[n:]
	}
	total := sha256.Sum256(sums)
	return hex.EncodeToString(total[:])
}

func patternData(n int) []byte {
	d := make([]byte, n)
	for i := range d {
		d[i] = byte(i % 251)
	}
	return d
}

// fakeSession is an in-memory upload session with fault injection.
type fakeSession struct {
	t  *testing.T
	mu sync.Mutex

	data      []byte
	committed bool
	commits   int
	appends   int
	finishes  int
	metaCalls int
	metaHash  string // overrides the get_metadata content_hash

	// onAppend and onFinish may answer a request themselves (true = handled).
	onAppend func(f *fakeSession, w http.ResponseWriter, offset int64, body []byte) bool
	onFinish func(f *fakeSession, w http.ResponseWriter, offset int64, body []byte) bool
}

func writeAPIError(w http.ResponseWriter, body string) {
	w.WriteHeader(http.StatusConflict)
	_, _ = io.WriteString(w, body)
}

func writeFileMeta(w http.ResponseWriter, data []byte, hash string) {
	_ = json.NewEncoder(w).Encode(map[string]any{".tag": "file", "name": "a.bin", "size": len(data), "content_hash": hash})
}

func (f *fakeSession) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	defer f.mu.Unlock()
	var arg struct {
		Cursor struct {
			Offset int64 `json:"offset"`
		} `json:"cursor"`
	}
	switch r.URL.Path {
	case "/2/files/upload_session/start":
		f.data = append(f.data, body...)
		_, _ = io.WriteString(w, `{"session_id":"s"}`)
	case "/2/files/upload_session/append_v2":
		decodeArg(f.t, r, &arg)
		f.appends++
		if f.onAppend != nil && f.onAppend(f, w, arg.Cursor.Offset, body) {
			return
		}
		if arg.Cursor.Offset != int64(len(f.data)) {
			f.t.Errorf("append offset = %d, server has %d", arg.Cursor.Offset, len(f.data))
			writeAPIError(w, `{"error_summary":"other/","error":{".tag":"other"}}`)
			return
		}
		f.data = append(f.data, body...)
		_, _ = io.WriteString(w, `null`)
	case "/2/files/upload_session/finish":
		decodeArg(f.t, r, &arg)
		f.finishes++
		if f.onFinish != nil && f.onFinish(f, w, arg.Cursor.Offset, body) {
			return
		}
		if arg.Cursor.Offset != int64(len(f.data)) {
			f.t.Errorf("finish offset = %d, server has %d", arg.Cursor.Offset, len(f.data))
			writeAPIError(w, `{"error_summary":"other/","error":{".tag":"other"}}`)
			return
		}
		f.data = append(f.data, body...)
		f.committed = true
		f.commits++
		writeFileMeta(w, f.data, refContentHash(f.data))
	case "/2/files/get_metadata":
		f.metaCalls++
		if !f.committed {
			writeAPIError(w, `{"error_summary":"path/not_found/","error":{".tag":"path"}}`)
			return
		}
		hash := f.metaHash
		if hash == "" {
			hash = refContentHash(f.data)
		}
		writeFileMeta(w, f.data, hash)
	default:
		http.NotFound(w, r)
	}
}

func runSessionUpload(t *testing.T, f *fakeSession, data []byte) ([]int64, error) {
	t.Helper()
	f.t = t
	c := testDropboxClient(t, f.serve)
	var progress []int64
	err := c.Upload(context.Background(), "/a.bin", bytes.NewReader(data), int64(len(data)), nil, func(done, _ int64) {
		progress = append(progress, done)
	})
	return progress, err
}

func assertUploaded(t *testing.T, f *fakeSession, data []byte, progress []int64) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.commits != 1 {
		t.Fatalf("commits = %d, want 1", f.commits)
	}
	if !bytes.Equal(f.data, data) {
		t.Fatalf("content differs: got %d bytes want %d", len(f.data), len(data))
	}
	for i := 1; i < len(progress); i++ {
		if progress[i] < progress[i-1] {
			t.Fatalf("progress not monotonic: %v", progress)
		}
	}
	if len(progress) == 0 || progress[len(progress)-1] != int64(len(data)) {
		t.Fatalf("final progress = %v, want %d", progress, len(data))
	}
}

// lostFinish commits the first finish but answers 503; later ones get retryBody.
func lostFinish(retryBody string) func(*fakeSession, http.ResponseWriter, int64, []byte) bool {
	return func(f *fakeSession, w http.ResponseWriter, _ int64, body []byte) bool {
		if !f.committed {
			f.data = append(f.data, body...)
			f.committed = true
			f.commits++
			w.WriteHeader(http.StatusServiceUnavailable)
			return true
		}
		writeAPIError(w, retryBody)
		return true
	}
}

func TestUploadFinishLostResponse(t *testing.T) {
	data := patternData(20 << 20)
	cases := map[string]string{
		"incorrect_offset": `{"error_summary":"lookup_failed/incorrect_offset/","error":{".tag":"lookup_failed","lookup_failed":{".tag":"incorrect_offset","correct_offset":20971520}}}`,
		"closed":           `{"error_summary":"lookup_failed/closed/","error":{".tag":"lookup_failed","lookup_failed":{".tag":"closed"}}}`,
		"not_found":        `{"error_summary":"lookup_failed/not_found/","error":{".tag":"lookup_failed","lookup_failed":{".tag":"not_found"}}}`,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			f := &fakeSession{onFinish: lostFinish(body)}
			progress, err := runSessionUpload(t, f, data)
			if err != nil {
				t.Fatalf("Upload: %v", err)
			}
			assertUploaded(t, f, data, progress)
		})
	}
}

func TestUploadFinishLostResponseUnproven(t *testing.T) {
	data := patternData(20 << 20)
	f := &fakeSession{
		metaHash: strings.Repeat("0", 64),
		onFinish: lostFinish(`{"error_summary":"lookup_failed/closed/","error":{".tag":"lookup_failed","lookup_failed":{".tag":"closed"}}}`),
	}
	_, err := runSessionUpload(t, f, data)
	if err == nil || !strings.Contains(err.Error(), "lookup_failed/closed") {
		t.Fatalf("error = %v, want the original finish error", err)
	}
	if f.metaCalls == 0 {
		t.Fatal("get_metadata was not consulted")
	}
}

func TestUploadFinishErrorWithoutAmbiguity(t *testing.T) {
	f := &fakeSession{onFinish: func(_ *fakeSession, w http.ResponseWriter, _ int64, _ []byte) bool {
		writeAPIError(w, `{"error_summary":"lookup_failed/closed/","error":{".tag":"lookup_failed","lookup_failed":{".tag":"closed"}}}`)
		return true
	}}
	_, err := runSessionUpload(t, f, patternData(20<<20))
	if err == nil {
		t.Fatal("Upload succeeded, want error")
	}
	if f.metaCalls != 0 {
		t.Fatalf("get_metadata calls = %d, want 0", f.metaCalls)
	}
}

func TestUploadFinishChunkReceivedNotCommitted(t *testing.T) {
	data := patternData(20 << 20)
	for name, keep := range map[string]int{"whole": 4 << 20, "part": 1 << 20} {
		t.Run(name, func(t *testing.T) {
			var first atomic.Bool
			f := &fakeSession{onFinish: func(f *fakeSession, w http.ResponseWriter, _ int64, body []byte) bool {
				if first.Swap(true) {
					return false
				}
				f.data = append(f.data, body[:keep]...)
				_ = json.NewEncoder(&statusWriter{w, http.StatusConflict}).Encode(map[string]any{
					"error_summary": "lookup_failed/incorrect_offset/",
					"error": map[string]any{".tag": "lookup_failed", "lookup_failed": map[string]any{
						".tag": "incorrect_offset", "correct_offset": len(f.data)}},
				})
				return true
			}}
			progress, err := runSessionUpload(t, f, data)
			if err != nil {
				t.Fatalf("Upload: %v", err)
			}
			assertUploaded(t, f, data, progress)
		})
	}
}

type statusWriter struct {
	w      http.ResponseWriter
	status int
}

func (s *statusWriter) Write(p []byte) (int, error) {
	s.w.WriteHeader(s.status)
	return s.w.Write(p)
}

// appendOffsetError keeps the first keep bytes of the first append and reports
// correct as the offset the server wants.
func appendOffsetError(keep int, correct func(have int) int) func(*fakeSession, http.ResponseWriter, int64, []byte) bool {
	var done bool
	return func(f *fakeSession, w http.ResponseWriter, _ int64, body []byte) bool {
		if done {
			return false
		}
		done = true
		f.data = append(f.data, body[:keep]...)
		_ = json.NewEncoder(&statusWriter{w, http.StatusConflict}).Encode(map[string]any{
			"error_summary": "incorrect_offset/",
			"error":         map[string]any{".tag": "incorrect_offset", "correct_offset": correct(len(f.data))},
		})
		return true
	}
}

func TestUploadAppendResumesMidChunk(t *testing.T) {
	data := patternData(20 << 20)
	f := &fakeSession{onAppend: appendOffsetError(3<<20, func(have int) int { return have })}
	progress, err := runSessionUpload(t, f, data)
	if err != nil {
		t.Fatalf("Upload: %v", err)
	}
	assertUploaded(t, f, data, progress)
	if f.appends != 2 {
		t.Fatalf("appends = %d, want 2", f.appends)
	}
}

func TestUploadAppendBadOffset(t *testing.T) {
	for name, correct := range map[string]int{"behind": 1, "unchanged": 8 << 20, "ahead": 16<<20 + 1} {
		t.Run(name, func(t *testing.T) {
			f := &fakeSession{onAppend: appendOffsetError(0, func(int) int { return correct })}
			if _, err := runSessionUpload(t, f, patternData(20<<20)); err == nil {
				t.Fatal("Upload succeeded, want error")
			}
			if f.appends != 1 || f.commits != 0 {
				t.Fatalf("appends=%d commits=%d, want 1 and 0", f.appends, f.commits)
			}
		})
	}
}

func TestUploadHashMismatch(t *testing.T) {
	for name, size := range map[string]int{"session": 20 << 20, "single": 1 << 10, "empty": 0} {
		t.Run(name, func(t *testing.T) {
			var deletes atomic.Int32
			c := testDropboxClient(t, func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/2/files/upload_session/start":
					_, _ = io.WriteString(w, `{"session_id":"s"}`)
				case "/2/files/upload", "/2/files/upload_session/finish":
					writeFileMeta(w, nil, strings.Repeat("0", 64))
				case "/2/files/delete_v2":
					deletes.Add(1)
				default:
					_, _ = io.WriteString(w, `null`)
				}
			})
			err := c.Upload(context.Background(), "/a.bin", bytes.NewReader(patternData(size)), int64(size), nil, nil)
			if err == nil || !strings.Contains(err.Error(), "doğrulaması başarısız") {
				t.Fatalf("Upload error = %v, want hash mismatch", err)
			}
			if deletes.Load() != 0 {
				t.Fatal("remote file was deleted")
			}
		})
	}
}

func TestAuditAppendLostResponse(t *testing.T) {
	var got int64
	var n atomic.Int32
	c := testDropboxClient(t, func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		switch r.URL.Path {
		case "/2/files/upload_session/start":
			got = int64(len(b))
			io.WriteString(w, `{"session_id":"s"}`)
		case "/2/files/upload_session/append_v2":
			var a struct {
				Cursor struct {
					Offset int64 `json:"offset"`
				} `json:"cursor"`
			}
			decodeArg(t, r, &a)
			if a.Cursor.Offset != got {
				w.WriteHeader(409)
				io.WriteString(w, `{"error_summary":"incorrect_offset/..","error":{".tag":"incorrect_offset","correct_offset":16777216}}`)
				return
			}
			got += int64(len(b))
			if n.Add(1) == 1 {
				w.WriteHeader(503)
				return
			}
			io.WriteString(w, `null`)
		default:
			io.WriteString(w, `{}`)
		}
	})
	d := make([]byte, 20<<20)
	if err := c.Upload(context.Background(), "/a.bin", bytes.NewReader(d), int64(len(d)), nil, nil); err != nil {
		t.Fatalf("upload aborted though server had the chunk: %v", err)
	}
}

func TestAuditPagingStale(t *testing.T) {
	c := testDropboxClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/2/files/list_folder" {
			io.WriteString(w, `{"entries":[{".tag":"file","name":"a","path_display":"/a","size":999,"content_hash":"HH","server_modified":"2020-01-01T00:00:00Z"}],"cursor":"c","has_more":true}`)
			return
		}
		io.WriteString(w, `{"entries":[{".tag":"folder","name":"dir","path_display":"/dir"}],"cursor":"d","has_more":false}`)
	})
	e, err := c.ListFolder(context.Background(), "/")
	if err != nil {
		t.Fatal(err)
	}
	if e[1].Size != 0 || e[1].ServerModified != "" {
		t.Fatalf("folder on page 2 inherited stale fields: %+v", e[1])
	}
}

// dropConnection closes the client connection without answering.
func dropConnection(t *testing.T, w http.ResponseWriter) {
	conn, _, err := w.(http.Hijacker).Hijack()
	if err != nil {
		t.Errorf("hijack: %v", err)
		return
	}
	_ = conn.Close()
}

// Every finish attempt commits or follows a commit, and none gets an answer
// that settles the outcome.
func TestUploadFinishNeverAnswered(t *testing.T) {
	data := patternData(20 << 20)
	cases := map[string]func(*testing.T, http.ResponseWriter){
		"dropped":     dropConnection,
		"server_5xx":  func(_ *testing.T, w http.ResponseWriter) { w.WriteHeader(http.StatusServiceUnavailable) },
		"unparseable": func(_ *testing.T, w http.ResponseWriter) { _, _ = io.WriteString(w, `<html>`) },
		"short_body": func(_ *testing.T, w http.ResponseWriter) {
			w.Header().Set("Content-Length", "100")
			_, _ = io.WriteString(w, `{`)
		},
	}
	for name, answer := range cases {
		for proven, hash := range map[string]string{"proven": "", "unproven": strings.Repeat("0", 64)} {
			t.Run(name+"/"+proven, func(t *testing.T) {
				t.Parallel()
				f := &fakeSession{metaHash: hash, onFinish: func(f *fakeSession, w http.ResponseWriter, _ int64, body []byte) bool {
					if !f.committed {
						f.data = append(f.data, body...)
						f.committed = true
						f.commits++
					}
					answer(f.t, w)
					return true
				}}
				progress, err := runSessionUpload(t, f, data)
				if hash == "" {
					if err != nil {
						t.Fatalf("Upload: %v", err)
					}
					assertUploaded(t, f, data, progress)
					return
				}
				if err == nil {
					t.Fatal("Upload succeeded without proof")
				}
				if f.metaCalls == 0 {
					t.Fatal("get_metadata was not consulted")
				}
			})
		}
	}
}
