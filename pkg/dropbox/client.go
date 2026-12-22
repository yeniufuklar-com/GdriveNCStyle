package dropbox

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
)

const (
	defaultAPIBaseURL     = "https://api.dropboxapi.com"
	defaultContentBaseURL = "https://content.dropboxapi.com"
	maxDropboxAttempts    = 4
	maxAPIResponseBytes   = 64 << 20
	singleUploadMaxBytes  = 8 << 20
	uploadChunkBytes      = 8 << 20
	// maxUnmarkedRetryWait is the longest Retry-After waited out on a context
	// without WithLongRetryWait.
	maxUnmarkedRetryWait = 30 * time.Second
)

type longRetryWaitKey struct{}

// WithLongRetryWait marks ctx as cancellable by the user, so a request may
// wait out any Retry-After. Without the marker a Retry-After above 30 s fails
// the request at once instead of blocking a caller that cannot be stopped.
func WithLongRetryWait(ctx context.Context) context.Context {
	return context.WithValue(ctx, longRetryWaitKey{}, true)
}

// HasLongRetryWait reports whether ctx carries the WithLongRetryWait marker.
func HasLongRetryWait(ctx context.Context) bool {
	marked, _ := ctx.Value(longRetryWaitKey{}).(bool)
	return marked
}

// ClientOptions configures a Dropbox API client. Base URLs are injectable for tests.
type ClientOptions struct {
	HTTPClient     *http.Client
	APIBaseURL     string
	ContentBaseURL string
	Logger         func(string, string)
}

// Client is a thin Dropbox HTTP API client.
type Client struct {
	httpClient     *http.Client
	apiBaseURL     string
	contentBaseURL string
	logger         func(string, string)
}

// NewClient creates a Dropbox API client.
func NewClient(opts ClientOptions) *Client {
	hc := opts.HTTPClient
	if hc == nil {
		hc = http.DefaultClient
	}
	apiBase := strings.TrimRight(strings.TrimSpace(opts.APIBaseURL), "/")
	if apiBase == "" {
		apiBase = defaultAPIBaseURL
	}
	contentBase := strings.TrimRight(strings.TrimSpace(opts.ContentBaseURL), "/")
	if contentBase == "" {
		contentBase = defaultContentBaseURL
	}
	return &Client{
		httpClient:     hc,
		apiBaseURL:     apiBase,
		contentBaseURL: contentBase,
		logger:         opts.Logger,
	}
}

// AccountInfo is the subset of users/get_current_account used by the app.
type AccountInfo struct {
	AccountID string `json:"account_id"`
	Email     string `json:"email"`
	Name      struct {
		DisplayName string `json:"display_name"`
	} `json:"name"`
	AccountType struct {
		Tag string `json:".tag"`
	} `json:"account_type"`
	ProfilePhotoURL string `json:"profile_photo_url"`
}

// SpaceUsage is the Dropbox storage allocation response.
type SpaceUsage struct {
	Used       int64 `json:"used"`
	Allocation struct {
		Tag       string `json:".tag"`
		Allocated int64  `json:"allocated"`
	} `json:"allocation"`
}

// Metadata is a Dropbox file/folder metadata entry.
type Metadata struct {
	Tag            string `json:".tag"`
	Name           string `json:"name"`
	PathLower      string `json:"path_lower"`
	PathDisplay    string `json:"path_display"`
	ID             string `json:"id"`
	Size           int64  `json:"size"`
	ClientModified string `json:"client_modified"`
	ServerModified string `json:"server_modified"`
	ContentHash    string `json:"content_hash"`
}

type listFolderResponse struct {
	Entries []Metadata `json:"entries"`
	Cursor  string     `json:"cursor"`
	HasMore bool       `json:"has_more"`
}

// mayWaitRetry reports whether ctx allows waiting retryAfter before a retry.
// A request is never retried earlier than Dropbox asked.
func mayWaitRetry(ctx context.Context, retryAfter time.Duration) bool {
	return retryAfter <= maxUnmarkedRetryWait || HasLongRetryWait(ctx)
}

// retryDelay returns how long to wait before the retry following attempt
// (0-based). A server-supplied Retry-After is honored in full.
func retryDelay(attempt int, retryAfter time.Duration) time.Duration {
	if retryAfter > 0 {
		return retryAfter
	}
	return time.Duration(500*(1<<attempt)) * time.Millisecond
}

func (c *Client) waitRetry(ctx context.Context, attempt int, retryAfter time.Duration) bool {
	timer := time.NewTimer(retryDelay(attempt, retryAfter))
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func parseRetryAfter(resp *http.Response) time.Duration {
	if resp == nil {
		return 0
	}
	raw := strings.TrimSpace(resp.Header.Get("Retry-After"))
	if raw == "" {
		return 0
	}
	// An out-of-range value parses as the int64 limit; clamp it so the
	// multiplication cannot overflow.
	if secs, err := strconv.ParseInt(raw, 10, 64); (err == nil || errors.Is(err, strconv.ErrRange)) && secs > 0 {
		return time.Duration(min(secs, math.MaxInt64/int64(time.Second))) * time.Second
	}
	if when, err := http.ParseTime(raw); err == nil {
		if d := time.Until(when); d > 0 {
			return d
		}
	}
	return 0
}

func (c *Client) doJSON(ctx context.Context, endpoint string, arg any, out any) error {
	var body []byte
	var err error
	if arg == nil {
		body = []byte("null")
	} else {
		body, err = json.Marshal(arg)
		if err != nil {
			return err
		}
	}
	for attempt := 0; attempt < maxDropboxAttempts; attempt++ {
		req, reqErr := http.NewRequestWithContext(ctx, http.MethodPost, c.apiBaseURL+endpoint, bytes.NewReader(body))
		if reqErr != nil {
			return reqErr
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("User-Agent", "GDriveTools")
		resp, doErr := c.httpClient.Do(req)
		if doErr != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			mapped := mapTokenError(doErr)
			if errors.Is(mapped, ErrAuth) {
				return mapped
			}
			if attempt < maxDropboxAttempts-1 && c.waitRetry(ctx, attempt, 0) {
				continue
			}
			return fmt.Errorf("Dropbox isteği başarısız (%s): %w", endpoint, mapped)
		}
		raw, readErr := io.ReadAll(io.LimitReader(resp.Body, maxAPIResponseBytes))
		_ = resp.Body.Close()
		if readErr != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if attempt < maxDropboxAttempts-1 && c.waitRetry(ctx, attempt, 0) {
				continue
			}
			return readErr
		}
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			if out != nil && len(bytes.TrimSpace(raw)) > 0 {
				if err := json.Unmarshal(raw, out); err != nil {
					return fmt.Errorf("Dropbox yanıtı çözümlenemedi (%s): %w", endpoint, err)
				}
			}
			return nil
		}
		apiErr := classifyAPIError(resp.StatusCode, raw, parseRetryAfter(resp))
		if apiErr.retryable() && attempt < maxDropboxAttempts-1 && mayWaitRetry(ctx, apiErr.RetryAfter) {
			if c.waitRetry(ctx, attempt, apiErr.RetryAfter) {
				continue
			}
			return ctx.Err()
		}
		return apiErr
	}
	return fmt.Errorf("Dropbox isteği başarısız (%s)", endpoint)
}

// headerSafeJSON encodes v for the Dropbox-API-Arg header, where Dropbox
// requires 0x7F and all non-ASCII characters as \uXXXX escapes (UTF-16
// surrogate pairs above the BMP). Such characters only occur inside JSON
// strings, so escaping the encoded document keeps its meaning.
func headerSafeJSON(v any) (string, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	for _, r := range string(raw) {
		switch {
		case r < 0x7f:
			b.WriteRune(r)
		case r <= 0xffff:
			fmt.Fprintf(&b, `\u%04x`, r)
		default:
			hi, lo := utf16.EncodeRune(r)
			fmt.Fprintf(&b, `\u%04x\u%04x`, hi, lo)
		}
	}
	return b.String(), nil
}

func (c *Client) doContent(ctx context.Context, endpoint string, arg any, body []byte, out any) error {
	_, err := c.doContentTracked(ctx, endpoint, arg, body, out)
	return err
}

// doContentTracked is doContent that also reports whether any attempt, the
// last one included, had an ambiguous outcome (transport error, unreadable or
// unparseable response, or 5xx): the server may have processed that attempt
// although no usable response arrived.
func (c *Client) doContentTracked(ctx context.Context, endpoint string, arg any, body []byte, out any) (ambiguous bool, err error) {
	argJSON, err := headerSafeJSON(arg)
	if err != nil {
		return false, err
	}
	for attempt := 0; attempt < maxDropboxAttempts; attempt++ {
		req, reqErr := http.NewRequestWithContext(ctx, http.MethodPost, c.contentBaseURL+endpoint, bytes.NewReader(body))
		if reqErr != nil {
			return ambiguous, reqErr
		}
		req.Header.Set("Content-Type", "application/octet-stream")
		req.Header.Set("Dropbox-API-Arg", argJSON)
		req.Header.Set("User-Agent", "GDriveTools")
		req.ContentLength = int64(len(body))
		resp, doErr := c.httpClient.Do(req)
		if doErr != nil {
			if ctx.Err() != nil {
				return ambiguous, ctx.Err()
			}
			mapped := mapTokenError(doErr)
			if errors.Is(mapped, ErrAuth) {
				return ambiguous, mapped
			}
			ambiguous = true
			if attempt < maxDropboxAttempts-1 && c.waitRetry(ctx, attempt, 0) {
				continue
			}
			return ambiguous, fmt.Errorf("Dropbox içerik isteği başarısız (%s): %w", endpoint, mapped)
		}
		raw, readErr := io.ReadAll(io.LimitReader(resp.Body, maxAPIResponseBytes))
		_ = resp.Body.Close()
		if readErr != nil {
			if ctx.Err() != nil {
				return ambiguous, ctx.Err()
			}
			ambiguous = true
			if attempt < maxDropboxAttempts-1 && c.waitRetry(ctx, attempt, 0) {
				continue
			}
			return ambiguous, readErr
		}
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			if out != nil && len(bytes.TrimSpace(raw)) > 0 {
				if err := json.Unmarshal(raw, out); err != nil {
					return true, fmt.Errorf("Dropbox yanıtı çözümlenemedi (%s): %w", endpoint, err)
				}
			}
			return ambiguous, nil
		}
		apiErr := classifyAPIError(resp.StatusCode, raw, parseRetryAfter(resp))
		ambiguous = ambiguous || resp.StatusCode >= 500
		if apiErr.retryable() && attempt < maxDropboxAttempts-1 && mayWaitRetry(ctx, apiErr.RetryAfter) {
			if c.waitRetry(ctx, attempt, apiErr.RetryAfter) {
				continue
			}
			return ambiguous, ctx.Err()
		}
		return ambiguous, apiErr
	}
	return ambiguous, fmt.Errorf("Dropbox içerik isteği başarısız (%s)", endpoint)
}

func (c *Client) doDownload(ctx context.Context, endpoint string, arg any) (io.ReadCloser, int64, error) {
	argJSON, err := headerSafeJSON(arg)
	if err != nil {
		return nil, 0, err
	}
	for attempt := 0; attempt < maxDropboxAttempts; attempt++ {
		req, reqErr := http.NewRequestWithContext(ctx, http.MethodPost, c.contentBaseURL+endpoint, nil)
		if reqErr != nil {
			return nil, 0, reqErr
		}
		req.Header.Set("Dropbox-API-Arg", argJSON)
		req.Header.Set("User-Agent", "GDriveTools")
		resp, doErr := c.httpClient.Do(req)
		if doErr != nil {
			if ctx.Err() != nil {
				return nil, 0, ctx.Err()
			}
			mapped := mapTokenError(doErr)
			if errors.Is(mapped, ErrAuth) {
				return nil, 0, mapped
			}
			if attempt < maxDropboxAttempts-1 && c.waitRetry(ctx, attempt, 0) {
				continue
			}
			return nil, 0, fmt.Errorf("Dropbox indirme isteği başarısız (%s): %w", endpoint, mapped)
		}
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			return resp.Body, resp.ContentLength, nil
		}
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		_ = resp.Body.Close()
		apiErr := classifyAPIError(resp.StatusCode, raw, parseRetryAfter(resp))
		if apiErr.retryable() && attempt < maxDropboxAttempts-1 && mayWaitRetry(ctx, apiErr.RetryAfter) {
			if c.waitRetry(ctx, attempt, apiErr.RetryAfter) {
				continue
			}
			return nil, 0, ctx.Err()
		}
		return nil, 0, apiErr
	}
	return nil, 0, fmt.Errorf("Dropbox indirme isteği başarısız (%s)", endpoint)
}

// CurrentAccount returns the authorized user's profile.
func (c *Client) CurrentAccount(ctx context.Context) (*AccountInfo, error) {
	var out AccountInfo
	if err := c.doJSON(ctx, "/2/users/get_current_account", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// SpaceUsage returns the account's Dropbox storage usage.
func (c *Client) SpaceUsage(ctx context.Context) (*SpaceUsage, error) {
	var out SpaceUsage
	if err := c.doJSON(ctx, "/2/users/get_space_usage", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ListFolder lists all entries (all pages) below path.
func (c *Client) ListFolder(ctx context.Context, path string) ([]Metadata, error) {
	apiPath := NormalizePath(path)
	var page listFolderResponse
	if err := c.doJSON(ctx, "/2/files/list_folder", map[string]any{
		"path":            apiPath,
		"recursive":       false,
		"include_deleted": false,
		"limit":           1000,
	}, &page); err != nil {
		return nil, err
	}
	entries := append([]Metadata(nil), page.Entries...)
	for page.HasMore {
		// Decode into a fresh struct: omitted JSON fields must not keep the
		// previous page's values.
		var next listFolderResponse
		if err := c.doJSON(ctx, "/2/files/list_folder/continue", map[string]any{"cursor": page.Cursor}, &next); err != nil {
			return nil, err
		}
		page = next
		entries = append(entries, page.Entries...)
	}
	return entries, nil
}

// GetMetadata returns Dropbox metadata for path.
func (c *Client) GetMetadata(ctx context.Context, path string) (*Metadata, error) {
	var out Metadata
	if err := c.doJSON(ctx, "/2/files/get_metadata", map[string]any{"path": NormalizePath(path)}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// CreateFolder creates one folder. The caller is responsible for creating parents.
func (c *Client) CreateFolder(ctx context.Context, path string) error {
	return c.doJSON(ctx, "/2/files/create_folder_v2", map[string]any{
		"path":       NormalizePath(path),
		"autorename": false,
	}, nil)
}

// Delete moves a path to Dropbox's deleted files.
func (c *Client) Delete(ctx context.Context, path string) error {
	return c.doJSON(ctx, "/2/files/delete_v2", map[string]any{"path": NormalizePath(path)}, nil)
}

// Move renames or moves a path.
func (c *Client) Move(ctx context.Context, fromPath, toPath string) error {
	return c.doJSON(ctx, "/2/files/move_v2", map[string]any{
		"from_path":           NormalizePath(fromPath),
		"to_path":             NormalizePath(toPath),
		"allow_shared_folder": true,
		"autorename":          false,
	}, nil)
}

// Download streams a file. The caller must close the returned reader.
func (c *Client) Download(ctx context.Context, path string) (io.ReadCloser, int64, error) {
	return c.doDownload(ctx, "/2/files/download", map[string]any{"path": NormalizePath(path)})
}

func dropboxCommit(path string, modTime *time.Time) map[string]any {
	commit := map[string]any{
		"path":            NormalizePath(path),
		"mode":            "overwrite",
		"autorename":      false,
		"mute":            false,
		"strict_conflict": false,
	}
	if modTime != nil {
		commit["client_modified"] = modTime.UTC().Format(time.RFC3339)
	}
	return commit
}

func (c *Client) uploadSingle(ctx context.Context, path string, data []byte, modTime *time.Time) error {
	var meta Metadata
	if err := c.doContent(ctx, "/2/files/upload", dropboxCommit(path, modTime), data, &meta); err != nil {
		return err
	}
	hasher := NewContentHasher()
	hasher.Write(data)
	return verifyContentHash(path, hasher, meta.ContentHash)
}

// verifyContentHash compares the hash of the sent bytes with the one Dropbox
// reported. A response without content_hash cannot be checked and passes.
func verifyContentHash(path string, sent hash.Hash, remote string) error {
	if remote == "" || strings.EqualFold(remote, hex.EncodeToString(sent.Sum(nil))) {
		return nil
	}
	return fmt.Errorf("Dropbox yükleme doğrulaması başarısız: %s dosyasının içeriği gönderilen veriyle uyuşmuyor (content_hash)", path)
}

// committed reports whether path provably holds the size bytes hashed by sent.
func (c *Client) committed(ctx context.Context, path string, size int64, sent hash.Hash) bool {
	meta, err := c.GetMetadata(ctx, path)
	return err == nil && meta.Tag == "file" && meta.Size == size &&
		strings.EqualFold(meta.ContentHash, hex.EncodeToString(sent.Sum(nil)))
}

// Upload writes reader to path, using an upload session for larger files.
func (c *Client) Upload(ctx context.Context, path string, reader io.Reader, size int64, modTime *time.Time, progress func(int64, int64)) error {
	apiPath := NormalizePath(path)
	if apiPath == "" {
		return fmt.Errorf("Dropbox kök dizinine dosya yüklenemez")
	}
	total := size
	if total < 0 {
		total = -1
	}
	if size <= singleUploadMaxBytes {
		data, err := io.ReadAll(io.LimitReader(reader, singleUploadMaxBytes+1))
		if err != nil {
			return err
		}
		if len(data) <= singleUploadMaxBytes {
			if err := c.uploadSingle(ctx, apiPath, data, modTime); err != nil {
				return err
			}
			if progress != nil {
				progress(int64(len(data)), int64(len(data)))
			}
			return nil
		}
		return c.uploadSession(ctx, apiPath, io.MultiReader(bytes.NewReader(data), reader), total, modTime, progress)
	}
	return c.uploadSession(ctx, apiPath, reader, total, modTime, progress)
}

func (c *Client) uploadSession(ctx context.Context, path string, reader io.Reader, total int64, modTime *time.Time, progress func(int64, int64)) error {
	// Hash while streaming; the source is read only once.
	hasher := NewContentHasher()
	reader = io.TeeReader(reader, hasher)
	buf := make([]byte, uploadChunkBytes)
	readChunk := func() ([]byte, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		n, err := io.ReadFull(reader, buf)
		if err == nil {
			out := make([]byte, n)
			copy(out, buf[:n])
			return out, nil
		}
		if errors.Is(err, io.EOF) {
			return nil, io.EOF
		}
		if errors.Is(err, io.ErrUnexpectedEOF) {
			out := make([]byte, n)
			copy(out, buf[:n])
			return out, io.ErrUnexpectedEOF
		}
		return nil, err
	}

	first, firstErr := readChunk()
	if firstErr != nil && !errors.Is(firstErr, io.EOF) && !errors.Is(firstErr, io.ErrUnexpectedEOF) {
		return firstErr
	}
	if len(first) == 0 {
		if err := c.uploadSingle(ctx, path, nil, modTime); err != nil {
			return err
		}
		if progress != nil {
			progress(0, 0)
		}
		return nil
	}
	if errors.Is(firstErr, io.ErrUnexpectedEOF) || (errors.Is(firstErr, io.EOF) && len(first) < uploadChunkBytes) {
		if err := c.uploadSingle(ctx, path, first, modTime); err != nil {
			return err
		}
		if progress != nil {
			progress(int64(len(first)), int64(len(first)))
		}
		return nil
	}

	var startOut struct {
		SessionID string `json:"session_id"`
	}
	if err := c.doContent(ctx, "/2/files/upload_session/start", map[string]any{"close": false}, first, &startOut); err != nil {
		return err
	}
	if startOut.SessionID == "" {
		return fmt.Errorf("Dropbox yükleme oturumu başlatılamadı")
	}
	offset := int64(len(first))
	if progress != nil {
		progress(offset, total)
	}

	// resume handles an incorrect_offset error for the chunk data sent at
	// offset: it drops the bytes Dropbox already holds. It reports false when
	// the expected offset is not inside (offset, offset+len(data)].
	resume := func(err error, data []byte) ([]byte, bool) {
		var apiErr *APIError
		if !errors.As(err, &apiErr) || apiErr.CorrectOffset == nil {
			return data, false
		}
		received := *apiErr.CorrectOffset - offset
		if received <= 0 || received > int64(len(data)) {
			return data, false
		}
		offset += received
		return data[received:], true
	}
	report := func() {
		if progress != nil {
			progress(offset, total)
		}
	}
	appendChunk := func(data []byte) error {
		for len(data) > 0 {
			err := c.doContent(ctx, "/2/files/upload_session/append_v2", map[string]any{
				"cursor": map[string]any{"session_id": startOut.SessionID, "offset": offset},
			}, data, nil)
			if err == nil {
				offset += int64(len(data))
				data = nil
			} else if rest, ok := resume(err, data); ok {
				data = rest
			} else {
				return err
			}
			report()
		}
		return nil
	}
	finish := func(data []byte) error {
		ambiguous := false
		for {
			var out Metadata
			retried, err := c.doContentTracked(ctx, "/2/files/upload_session/finish", map[string]any{
				"cursor": map[string]any{"session_id": startOut.SessionID, "offset": offset},
				"commit": dropboxCommit(path, modTime),
			}, data, &out)
			ambiguous = ambiguous || retried
			if err == nil {
				if err := verifyContentHash(path, hasher, out.ContentHash); err != nil {
					return err
				}
				offset += int64(len(data))
				report()
				return nil
			}
			if rest, ok := resume(err, data); ok {
				data = rest
				report()
				continue
			}
			// A lost response may hide a commit (and a retry then fails on the
			// closed session). Succeed only if the file is provably in place.
			size := offset + int64(len(data))
			if ambiguous && ctx.Err() == nil && c.committed(ctx, path, size, hasher) {
				offset = size
				report()
				return nil
			}
			return err
		}
	}

	var pending []byte
	for {
		next, readErr := readChunk()
		if errors.Is(readErr, io.EOF) {
			if pending != nil {
				return finish(pending)
			}
			return finish(nil)
		}
		if readErr != nil && !errors.Is(readErr, io.ErrUnexpectedEOF) {
			return readErr
		}
		if pending != nil {
			if err := appendChunk(pending); err != nil {
				return err
			}
		}
		pending = next
		if errors.Is(readErr, io.ErrUnexpectedEOF) {
			return finish(pending)
		}
	}
}
