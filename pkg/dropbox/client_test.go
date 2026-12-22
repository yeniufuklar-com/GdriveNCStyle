package dropbox

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func testDropboxClient(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return NewClient(ClientOptions{
		HTTPClient:     srv.Client(),
		APIBaseURL:     srv.URL,
		ContentBaseURL: srv.URL,
	})
}

func decodeArg(t *testing.T, r *http.Request, out any) {
	t.Helper()
	raw := r.Header.Get("Dropbox-API-Arg")
	if raw == "" {
		t.Fatal("Dropbox-API-Arg header is missing")
	}
	if err := json.Unmarshal([]byte(raw), out); err != nil {
		t.Fatalf("decode Dropbox-API-Arg: %v (%s)", err, raw)
	}
}

func TestClientCurrentAccountAndSpaceUsage(t *testing.T) {
	client := testDropboxClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("unexpected request: %s %s content-type=%q", r.Method, r.URL.Path, r.Header.Get("Content-Type"))
		}
		switch r.URL.Path {
		case "/2/users/get_current_account":
			_, _ = w.Write([]byte(`{"account_id":"dbid:1","email":"user@example.com","name":{"display_name":"Dropbox User"},"account_type":{".tag":"individual"},"profile_photo_url":"https://example.com/p.png"}`))
		case "/2/users/get_space_usage":
			_, _ = w.Write([]byte(`{"used":1234,"allocation":{".tag":"individual","allocated":9999}}`))
		default:
			http.NotFound(w, r)
		}
	})
	acc, err := client.CurrentAccount(context.Background())
	if err != nil {
		t.Fatalf("CurrentAccount: %v", err)
	}
	if acc.Email != "user@example.com" || acc.Name.DisplayName != "Dropbox User" {
		t.Fatalf("unexpected account: %+v", acc)
	}
	space, err := client.SpaceUsage(context.Background())
	if err != nil {
		t.Fatalf("SpaceUsage: %v", err)
	}
	if space.Used != 1234 || space.Allocation.Allocated != 9999 {
		t.Fatalf("unexpected space usage: %+v", space)
	}
}

func TestClientListFolderPagination(t *testing.T) {
	var requests atomic.Int32
	client := testDropboxClient(t, func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode body: %v", err)
		}
		requests.Add(1)
		switch r.URL.Path {
		case "/2/files/list_folder":
			if got, _ := body["path"].(string); got != "" {
				t.Errorf("root list path = %q, want empty", got)
			}
			_, _ = w.Write([]byte(`{
				"entries":[
					{".tag":"file","name":"a.txt","path_display":"/a.txt","size":5,"server_modified":"2026-01-02T15:04:05Z"},
					{".tag":"folder","name":"sub","path_display":"/sub"}
				],
				"cursor":"cursor-1",
				"has_more":true
			}`))
		case "/2/files/list_folder/continue":
			if got, _ := body["cursor"].(string); got != "cursor-1" {
				t.Errorf("continue cursor = %q, want cursor-1", got)
			}
			_, _ = w.Write([]byte(`{
				"entries":[{".tag":"file","name":"b.bin","path_display":"/b.bin","size":9}],
				"cursor":"cursor-2",
				"has_more":false
			}`))
		default:
			http.NotFound(w, r)
		}
	})
	entries, err := client.ListFolder(context.Background(), "/")
	if err != nil {
		t.Fatalf("ListFolder: %v", err)
	}
	if requests.Load() != 2 {
		t.Fatalf("page requests = %d, want 2", requests.Load())
	}
	if len(entries) != 3 || entries[0].Name != "a.txt" || entries[1].Tag != "folder" || entries[2].Name != "b.bin" {
		t.Fatalf("unexpected entries: %+v", entries)
	}
}

func TestClientGetMetadataNotFound(t *testing.T) {
	client := testDropboxClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"error_summary":"path/not_found/","error":{".tag":"path"}}`))
	})
	_, err := client.GetMetadata(context.Background(), "/missing.txt")
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetMetadata error = %v, want ErrNotFound", err)
	}
}

func TestClientDownload(t *testing.T) {
	client := testDropboxClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/2/files/download" {
			http.NotFound(w, r)
			return
		}
		var arg struct {
			Path string `json:"path"`
		}
		decodeArg(t, r, &arg)
		if arg.Path != "/file.txt" {
			t.Errorf("download path = %q", arg.Path)
		}
		w.Header().Set("Content-Length", "5")
		_, _ = w.Write([]byte("hello"))
	})
	body, contentLength, err := client.Download(context.Background(), "/file.txt")
	if err != nil {
		t.Fatalf("Download: %v", err)
	}
	defer body.Close()
	data, err := io.ReadAll(body)
	if err != nil {
		t.Fatalf("read download: %v", err)
	}
	if string(data) != "hello" || contentLength != 5 {
		t.Fatalf("download = %q, contentLength=%d", data, contentLength)
	}
}

func TestClientUploadSmall(t *testing.T) {
	var gotPath, gotMode string
	var mu sync.Mutex
	client := testDropboxClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/2/files/upload" {
			http.NotFound(w, r)
			return
		}
		var arg struct {
			Path string `json:"path"`
			Mode string `json:"mode"`
		}
		decodeArg(t, r, &arg)
		mu.Lock()
		gotPath, gotMode = arg.Path, arg.Mode
		mu.Unlock()
		data, _ := io.ReadAll(r.Body)
		if string(data) != "small" {
			t.Errorf("upload body = %q", data)
		}
		_, _ = w.Write([]byte(`{"name":"small.txt","path_display":"/small.txt",".tag":"file","size":5}`))
	})
	var progress [][2]int64
	err := client.Upload(context.Background(), "/small.txt", strings.NewReader("small"), 5, nil, func(done, total int64) {
		progress = append(progress, [2]int64{done, total})
	})
	if err != nil {
		t.Fatalf("Upload: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if gotPath != "/small.txt" || gotMode != "overwrite" {
		t.Fatalf("upload args = path %q mode %q", gotPath, gotMode)
	}
	if len(progress) == 0 || progress[len(progress)-1] != [2]int64{5, 5} {
		t.Fatalf("progress = %v, want final 5/5", progress)
	}
}

func TestClientUploadSession(t *testing.T) {
	size := uploadChunkBytes*2 + (1 << 20)
	data := bytes.Repeat([]byte("A"), size)

	var mu sync.Mutex
	var uploaded bytes.Buffer
	var chunks []int
	var startOffset, finishOffset, appendOffset int64
	var commitPath, commitMode string

	client := testDropboxClient(t, func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/2/files/upload_session/") {
			http.NotFound(w, r)
			return
		}
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		defer mu.Unlock()
		uploaded.Write(body)
		chunks = append(chunks, len(body))
		switch r.URL.Path {
		case "/2/files/upload_session/start":
			var arg struct {
				Close bool `json:"close"`
			}
			decodeArg(t, r, &arg)
			if arg.Close {
				t.Error("session start close must be false")
			}
			_, _ = w.Write([]byte(`{"session_id":"session-1"}`))
		case "/2/files/upload_session/append_v2":
			var arg struct {
				Cursor struct {
					SessionID string `json:"session_id"`
					Offset    int64  `json:"offset"`
				} `json:"cursor"`
			}
			decodeArg(t, r, &arg)
			if arg.Cursor.SessionID != "session-1" {
				t.Errorf("append session = %q", arg.Cursor.SessionID)
			}
			appendOffset = arg.Cursor.Offset
		case "/2/files/upload_session/finish":
			var arg struct {
				Cursor struct {
					SessionID string `json:"session_id"`
					Offset    int64  `json:"offset"`
				} `json:"cursor"`
				Commit struct {
					Path string `json:"path"`
					Mode string `json:"mode"`
				} `json:"commit"`
			}
			decodeArg(t, r, &arg)
			startOffset = arg.Cursor.Offset
			finishOffset = arg.Cursor.Offset
			commitPath = arg.Commit.Path
			commitMode = arg.Commit.Mode
			_, _ = w.Write([]byte(`{"name":"big.bin","path_display":"/big.bin",".tag":"file","size":17825792}`))
		default:
			http.NotFound(w, r)
		}
	})

	var progress [][2]int64
	err := client.Upload(context.Background(), "/big.bin", bytes.NewReader(data), int64(size), nil, func(done, total int64) {
		progress = append(progress, [2]int64{done, total})
	})
	if err != nil {
		t.Fatalf("Upload: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(chunks) != 3 || chunks[0] != uploadChunkBytes || chunks[1] != uploadChunkBytes || chunks[2] != 1<<20 {
		t.Fatalf("session chunk sizes = %v", chunks)
	}
	if appendOffset != int64(uploadChunkBytes) || finishOffset != int64(uploadChunkBytes*2) {
		t.Fatalf("session offsets append=%d finish=%d", appendOffset, finishOffset)
	}
	if startOffset != finishOffset {
		t.Fatalf("cursor offsets changed during finish: %d vs %d", startOffset, finishOffset)
	}
	if commitPath != "/big.bin" || commitMode != "overwrite" {
		t.Fatalf("commit path=%q mode=%q", commitPath, commitMode)
	}
	if !bytes.Equal(uploaded.Bytes(), data) {
		t.Fatalf("uploaded bytes differ: got %d want %d", uploaded.Len(), len(data))
	}
	if len(progress) == 0 || progress[len(progress)-1] != [2]int64{int64(size), int64(size)} {
		t.Fatalf("final progress = %v", progress)
	}
}

func TestClassifyAPIError(t *testing.T) {
	cases := []struct {
		name   string
		status int
		raw    string
		want   error
	}{
		{"rate", http.StatusTooManyRequests, `{"error_summary":"too_many_requests/"}`, ErrRateLimited},
		{"auth", http.StatusUnauthorized, `{"error_summary":"invalid_access_token/"}`, ErrAuth},
		{"notfound", http.StatusConflict, `{"error_summary":"path/not_found/"}`, ErrNotFound},
		{"conflict", http.StatusConflict, `{"error_summary":"path/conflict/"}`, ErrConflict},
		{"space", http.StatusConflict, `{"error_summary":"insufficient_space/"}`, ErrInsufficientSpace},
	}
	for _, tc := range cases {
		err := classifyAPIError(tc.status, []byte(tc.raw), 0)
		if !errors.Is(err, tc.want) {
			t.Errorf("%s: error = %v, want %v", tc.name, err, tc.want)
		}
	}
}

func TestClientRetriesServerError(t *testing.T) {
	var attempts atomic.Int32
	client := testDropboxClient(t, func(w http.ResponseWriter, r *http.Request) {
		if attempts.Add(1) == 1 {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error_summary":"server_error/"}`))
			return
		}
		_, _ = w.Write([]byte(`{"email":"retry@example.com","name":{"display_name":"Retry"}}`))
	})
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	acc, err := client.CurrentAccount(ctx)
	if err != nil {
		t.Fatalf("CurrentAccount: %v", err)
	}
	if attempts.Load() != 2 || acc.Email != "retry@example.com" {
		t.Fatalf("attempts=%d account=%+v", attempts.Load(), acc)
	}
}

func assertASCIIHeader(t *testing.T, h string) {
	t.Helper()
	if h == "" {
		t.Fatal("Dropbox-API-Arg header is missing")
	}
	for i := 0; i < len(h); i++ {
		if h[i] >= 0x7f {
			t.Fatalf("NON-ASCII header sent: %q", h)
		}
	}
}

func TestAuditHeaderASCII(t *testing.T) {
	var h string
	c := testDropboxClient(t, func(w http.ResponseWriter, r *http.Request) {
		h = r.Header.Get("Dropbox-API-Arg")
		io.WriteString(w, `{}`)
	})
	p := "/Yeni Klasör/Şirket ğüı.txt"
	if err := c.Upload(context.Background(), p, bytes.NewReader([]byte("x")), 1, nil, nil); err != nil {
		t.Fatal(err)
	}
	assertASCIIHeader(t, h)
}

func TestDownloadHeaderASCII(t *testing.T) {
	var h string
	c := testDropboxClient(t, func(w http.ResponseWriter, r *http.Request) {
		h = r.Header.Get("Dropbox-API-Arg")
	})
	body, _, err := c.Download(context.Background(), "/Yeni Klasör/Şirket ğüı.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer body.Close()
	assertASCIIHeader(t, h)
}

func TestHeaderSafeJSON(t *testing.T) {
	p := "/Klasör/😀 a\x7fb.txt"
	got, err := headerSafeJSON(map[string]any{"path": p})
	if err != nil {
		t.Fatal(err)
	}
	assertASCIIHeader(t, got)
	for _, want := range []string{`\u00f6`, `\ud83d\ude00`, `\u007f`} {
		if !strings.Contains(got, want) {
			t.Errorf("headerSafeJSON = %s, missing %s", got, want)
		}
	}
	var back struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal([]byte(got), &back); err != nil {
		t.Fatalf("decode: %v (%s)", err, got)
	}
	if back.Path != p {
		t.Fatalf("round trip = %q, want %q", back.Path, p)
	}
}
