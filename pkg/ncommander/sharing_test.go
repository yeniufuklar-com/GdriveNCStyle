package ncommander

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	drive "google.golang.org/api/drive/v3"
	"google.golang.org/api/option"
)

// shareReq is one recorded request to the fake Drive server.
type shareReq struct {
	Method string
	Path   string
	Query  url.Values
	Body   map[string]any
}

// fakeShareDrive is a tiny in-memory Drive v3 server for the sharing tests.
type fakeShareDrive struct {
	t     *testing.T
	srv   *httptest.Server
	mu    sync.Mutex
	files map[string]map[string]any
	perms map[string][]map[string]any
	// children maps a parent ID to child file IDs (for list queries).
	children map[string][]string
	reqs     []shareReq
	// failures: "METHOD path" -> queue of {status, reason}
	failures map[string][]fakeFail
	aboutErr bool
	seq      int
	// permPageSize > 0 paginates permissions.list.
	permPageSize int
}

type fakeFail struct {
	status int
	reason string
}

func newFakeShareDrive(t *testing.T) *fakeShareDrive {
	t.Helper()
	old := shareRetryInterval
	shareRetryInterval = time.Millisecond
	t.Cleanup(func() { shareRetryInterval = old })

	f := &fakeShareDrive{
		t:        t,
		files:    map[string]map[string]any{},
		perms:    map[string][]map[string]any{},
		children: map[string][]string{},
		failures: map[string][]fakeFail{},
	}
	f.srv = httptest.NewServer(http.HandlerFunc(f.handle))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeShareDrive) addFile(id, name, mime, parent string, canShare bool) map[string]any {
	file := map[string]any{
		"id": id, "name": name, "mimeType": mime,
		"webViewLink":  "https://drive.google.com/file/d/" + id + "/view",
		"capabilities": map[string]any{"canShare": canShare},
	}
	f.files[id] = file
	f.children[parent] = append(f.children[parent], id)
	return file
}

func (f *fakeShareDrive) fail(key string, status int, reason string, times int) {
	for i := 0; i < times; i++ {
		f.failures[key] = append(f.failures[key], fakeFail{status, reason})
	}
}

func (f *fakeShareDrive) source(t *testing.T, email string) *GDriveFileSource {
	t.Helper()
	svc, err := drive.NewService(context.Background(),
		option.WithHTTPClient(f.srv.Client()),
		option.WithEndpoint(f.srv.URL+"/"),
		option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}
	return NewGDriveFileSourceWithAccount(svc, "acc1", email)
}

func (f *fakeShareDrive) requests() []shareReq {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]shareReq(nil), f.reqs...)
}

// count returns the number of recorded requests for "METHOD suffix-of-path".
func (f *fakeShareDrive) count(method, pathSuffix string) int {
	n := 0
	for _, r := range f.requests() {
		if r.Method == method && strings.HasSuffix(r.Path, pathSuffix) {
			n++
		}
	}
	return n
}

func (f *fakeShareDrive) find(method, pathSuffix string) []shareReq {
	var out []shareReq
	for _, r := range f.requests() {
		if r.Method == method && strings.HasSuffix(r.Path, pathSuffix) {
			out = append(out, r)
		}
	}
	return out
}

func shareWriteJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (f *fakeShareDrive) handle(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()

	rec := shareReq{Method: r.Method, Path: strings.TrimPrefix(r.URL.Path, "/drive/v3"), Query: r.URL.Query()}
	if r.Body != nil {
		b, _ := io.ReadAll(r.Body)
		if len(b) > 0 {
			_ = json.Unmarshal(b, &rec.Body)
		}
	}
	f.reqs = append(f.reqs, rec)

	key := r.Method + " " + rec.Path
	if q := f.failures[key]; len(q) > 0 {
		fl := q[0]
		f.failures[key] = q[1:]
		shareWriteJSON(w, fl.status, map[string]any{"error": map[string]any{
			"code": fl.status, "message": "fake " + fl.reason,
			"errors": []map[string]any{{"reason": fl.reason, "message": "fake"}},
		}})
		return
	}

	parts := strings.Split(strings.Trim(rec.Path, "/"), "/")
	switch {
	case rec.Path == "/about":
		if f.aboutErr {
			shareWriteJSON(w, 500, map[string]any{"error": map[string]any{"code": 500, "message": "x"}})
			return
		}
		shareWriteJSON(w, 200, map[string]any{"user": map[string]any{"emailAddress": "me@example.org", "permissionId": "perm-me"}})
	case rec.Path == "/files" && r.Method == http.MethodGet:
		q := rec.Query.Get("q")
		var parent string
		if i := strings.Index(q, "' in parents"); i > 0 {
			parent = q[1:i]
		}
		var out []map[string]any
		for _, id := range f.children[parent] {
			fl := f.files[id]
			if strings.Contains(q, "name = '") {
				nm := q[strings.Index(q, "name = '")+8:]
				nm = nm[:strings.Index(nm, "'")]
				if fl["name"] != nm {
					continue
				}
			}
			if strings.Contains(q, "mimeType = '"+FolderMimeType+"'") && fl["mimeType"] != FolderMimeType {
				continue
			}
			out = append(out, fl)
		}
		shareWriteJSON(w, 200, map[string]any{"files": out})
	case len(parts) == 2 && parts[0] == "files" && r.Method == http.MethodGet:
		fl, ok := f.files[parts[1]]
		if !ok {
			shareWriteJSON(w, 404, map[string]any{"error": map[string]any{"code": 404, "message": "nf", "errors": []map[string]any{{"reason": "notFound"}}}})
			return
		}
		shareWriteJSON(w, 200, fl)
	case len(parts) == 3 && parts[0] == "files" && parts[2] == "permissions":
		if r.Method == http.MethodGet {
			all := f.perms[parts[1]]
			if f.permPageSize > 0 {
				start := 0
				if tok := rec.Query.Get("pageToken"); tok != "" {
					fmt.Sscanf(tok, "t%d", &start)
				}
				end := start + f.permPageSize
				resp := map[string]any{}
				if end < len(all) {
					resp["nextPageToken"] = fmt.Sprintf("t%d", end)
				} else {
					end = len(all)
				}
				resp["permissions"] = all[start:end]
				shareWriteJSON(w, 200, resp)
				return
			}
			shareWriteJSON(w, 200, map[string]any{"permissions": all})
			return
		}
		f.seq++
		p := map[string]any{"id": fmt.Sprintf("newperm%d", f.seq)}
		for k, v := range rec.Body {
			p[k] = v
		}
		f.perms[parts[1]] = append(f.perms[parts[1]], p)
		shareWriteJSON(w, 200, p)
	case len(parts) == 4 && parts[0] == "files" && parts[2] == "permissions":
		var found map[string]any
		idx := -1
		for i, p := range f.perms[parts[1]] {
			if p["id"] == parts[3] {
				found, idx = p, i
			}
		}
		if found == nil {
			shareWriteJSON(w, 404, map[string]any{"error": map[string]any{"code": 404, "message": "nf", "errors": []map[string]any{{"reason": "notFound"}}}})
			return
		}
		switch r.Method {
		case http.MethodGet:
			shareWriteJSON(w, 200, found)
		case http.MethodPatch, http.MethodPut:
			for k, v := range rec.Body {
				found[k] = v
			}
			shareWriteJSON(w, 200, found)
		case http.MethodDelete:
			f.perms[parts[1]] = append(f.perms[parts[1]][:idx], f.perms[parts[1]][idx+1:]...)
			w.WriteHeader(204)
		}
	default:
		shareWriteJSON(w, 404, map[string]any{"error": map[string]any{"code": 404, "message": "route " + key}})
	}
}

func shareCode(err error) string {
	code, _ := shareErrParts(err)
	return code
}

type shareLogCapture struct {
	mu    sync.Mutex
	lines []string
}

func (l *shareLogCapture) log(level, msg string) {
	l.mu.Lock()
	l.lines = append(l.lines, level+" "+msg)
	l.mu.Unlock()
}
func (l *shareLogCapture) all() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.lines, "\n")
}

var shareCtx = context.Background()

func TestShareLinkFromWebViewLinkAndIDPath(t *testing.T) {
	f := newFakeShareDrive(t)
	f.addFile("F1", "a.txt", "text/plain", "root", true)
	src := f.source(t, "me@example.org")
	res, err := src.ShareGetLinks(shareCtx, []string{"id:F1"}, nil)
	if err != nil || len(res) != 1 {
		t.Fatalf("err=%v res=%v", err, res)
	}
	if res[0].Link != "https://drive.google.com/file/d/F1/view" || res[0].Name != "a.txt" || res[0].Error != "" {
		t.Fatalf("unexpected: %+v", res[0])
	}
}

func TestShareVirtualPathResolution(t *testing.T) {
	f := newFakeShareDrive(t)
	f.addFile("D1", "Docs", FolderMimeType, "root", true)
	f.addFile("F2", "b.txt", "text/plain", "D1", true)
	src := f.source(t, "me@example.org")
	res, err := src.ShareGetLinks(shareCtx, []string{"/Docs/b.txt", "/Docs", "/Docs/missing.txt"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res[0].Link == "" || res[0].Name != "b.txt" {
		t.Fatalf("file path: %+v", res[0])
	}
	if res[1].Link == "" || res[1].Name != "Docs" {
		t.Fatalf("folder path: %+v", res[1])
	}
	if res[2].ErrorCode != ShareErrNotFound {
		t.Fatalf("missing: %+v", res[2])
	}
}

func TestShareRootNotShareable(t *testing.T) {
	f := newFakeShareDrive(t)
	src := f.source(t, "me@example.org")
	for _, p := range []string{"/", "root", "id:root"} {
		_, err := src.ShareGetInfo(shareCtx, p, nil)
		if shareCode(err) != ShareErrNotAllowed {
			t.Fatalf("%q: want not_allowed, got %v", p, err)
		}
	}
	if n := len(f.requests()); n != 0 {
		t.Fatalf("root must not hit Drive, got %d requests", n)
	}
}

func TestShareInfoPermissionsAndGeneralAccess(t *testing.T) {
	f := newFakeShareDrive(t)
	f.addFile("F1", "a.txt", "text/plain", "root", true)
	f.perms["F1"] = []map[string]any{
		{"id": "p-reader", "type": "user", "role": "reader", "emailAddress": "bob@x.com", "displayName": "Bob"},
		{"id": "perm-me", "type": "user", "role": "owner", "emailAddress": "me@example.org"},
		{"id": "p-inh", "type": "user", "role": "writer", "emailAddress": "inh@x.com",
			"permissionDetails": []map[string]any{{"inherited": true, "permissionType": "member"}}},
		{"id": "p-any", "type": "anyone", "role": "reader"},
	}
	src := f.source(t, "me@example.org")
	info, err := src.ShareGetInfo(shareCtx, "id:F1", nil)
	if err != nil {
		t.Fatal(err)
	}
	if !info.CanShare || !info.AccountIsWorkspace || info.AccountDomain != "example.org" {
		t.Fatalf("info: %+v", info)
	}
	if len(info.Permissions) != 3 || !info.Permissions[0].IsOwner || !info.Permissions[0].IsMe || info.Permissions[0].Editable {
		t.Fatalf("owner first / not editable: %+v", info.Permissions)
	}
	byID := map[string]SharePermission{}
	for _, p := range info.Permissions {
		byID[p.ID] = p
	}
	if !byID["p-reader"].Editable || byID["p-inh"].Editable || !byID["p-inh"].Inherited {
		t.Fatalf("editable/inherited wrong: %+v", byID)
	}
	if info.GeneralAccess.Type != "anyone" || info.GeneralAccess.Role != "reader" || info.GeneralAccess.PermissionID != "p-any" {
		t.Fatalf("general access: %+v", info.GeneralAccess)
	}
	for _, r := range f.requests() {
		if r.Query.Get("supportsAllDrives") != "true" && r.Path != "/about" {
			t.Fatalf("supportsAllDrives missing on %s %s", r.Method, r.Path)
		}
	}
}

func TestShareCanShareFalse(t *testing.T) {
	f := newFakeShareDrive(t)
	f.addFile("F1", "a.txt", "text/plain", "root", false)
	f.perms["F1"] = []map[string]any{{"id": "p1", "type": "user", "role": "reader", "emailAddress": "bob@x.com"}}
	src := f.source(t, "me@example.org")

	info, err := src.ShareGetInfo(shareCtx, "id:F1", nil)
	if err != nil || info.CanShare || info.Permissions[0].Editable {
		t.Fatalf("info=%+v err=%v", info, err)
	}
	res, err := src.ShareAddPeople(shareCtx, []string{"id:F1"}, ShareAddRequest{Emails: []string{"a@b.com"}, Role: "reader"}, nil)
	if err != nil || res[0].OK || res[0].ErrorCode != ShareErrNotAllowed {
		t.Fatalf("add: %+v err=%v", res, err)
	}
	if shareCode(src.ShareUpdateRole(shareCtx, "id:F1", "p1", "writer", nil)) != ShareErrNotAllowed {
		t.Fatal("update should be not_allowed")
	}
	if shareCode(src.ShareRemove(shareCtx, "id:F1", "p1", nil)) != ShareErrNotAllowed {
		t.Fatal("remove should be not_allowed")
	}
	if f.count("POST", "/permissions")+f.count("PATCH", "/permissions/p1")+f.count("DELETE", "/permissions/p1") != 0 {
		t.Fatal("no write call expected")
	}
}

func TestShareAddPeopleParams(t *testing.T) {
	f := newFakeShareDrive(t)
	f.addFile("F1", "a.txt", "text/plain", "root", true)
	src := f.source(t, "me@example.org")
	req := ShareAddRequest{Emails: []string{" Alice@Example.com ", "alice@example.com", "bob@x.org"}, Role: "commenter", Notify: true, Message: "hello there"}
	res, err := src.ShareAddPeople(shareCtx, []string{"id:F1"}, req, nil)
	if err != nil || !res[0].OK {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	creates := f.find("POST", "/files/F1/permissions")
	if len(creates) != 2 {
		t.Fatalf("want 2 creates (deduped), got %d", len(creates))
	}
	c := creates[0]
	if c.Body["type"] != "user" || c.Body["role"] != "commenter" || c.Body["emailAddress"] != "alice@example.com" {
		t.Fatalf("body: %v", c.Body)
	}
	if c.Query.Get("sendNotificationEmail") != "true" || c.Query.Get("emailMessage") != "hello there" || c.Query.Get("supportsAllDrives") != "true" {
		t.Fatalf("query: %v", c.Query)
	}

	// Without notify: no message even if provided.
	f2 := newFakeShareDrive(t)
	f2.addFile("F1", "a.txt", "text/plain", "root", true)
	src2 := f2.source(t, "me@example.org")
	_, err = src2.ShareAddPeople(shareCtx, []string{"id:F1"}, ShareAddRequest{Emails: []string{"c@d.com"}, Role: "reader", Message: "secret"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	q := f2.find("POST", "/permissions")[0].Query
	if q.Get("sendNotificationEmail") != "false" || q.Get("emailMessage") != "" {
		t.Fatalf("query: %v", q)
	}
}

func TestShareInvalidEmailAndRoleNoHTTP(t *testing.T) {
	f := newFakeShareDrive(t)
	f.addFile("F1", "a.txt", "text/plain", "root", true)
	src := f.source(t, "me@example.org")
	for _, bad := range []string{"not-an-email", "a@b", "Bob <bob@x.com>", "a b@x.com"} {
		_, err := src.ShareAddPeople(shareCtx, []string{"id:F1"}, ShareAddRequest{Emails: []string{"ok@x.com", bad}, Role: "reader"}, nil)
		if shareCode(err) != ShareErrInvalidEmail || !strings.HasPrefix(err.Error(), "share_error:invalid_email: ") {
			t.Fatalf("%q: got %v", bad, err)
		}
	}
	for _, role := range []string{"owner", "organizer", "", "admin"} {
		_, err := src.ShareAddPeople(shareCtx, []string{"id:F1"}, ShareAddRequest{Emails: []string{"ok@x.com"}, Role: role}, nil)
		if shareCode(err) != ShareErrInvalidRole {
			t.Fatalf("role %q: got %v", role, err)
		}
	}
	if err := src.ShareUpdateRole(shareCtx, "id:F1", "p", "owner", nil); shareCode(err) != ShareErrInvalidRole {
		t.Fatalf("update owner role: %v", err)
	}
	if n := len(f.requests()); n != 0 {
		t.Fatalf("expected no HTTP calls, got %d", n)
	}
}

func TestShareDriveErrorMapping(t *testing.T) {
	cases := []struct {
		status int
		reason string
		want   string
	}{
		{403, "invalidSharingRequest", ShareErrInvalidSharingReq},
		{403, "publishOutNotPermitted", ShareErrPolicyBlocked},
		{403, "shareOutNotPermitted", ShareErrPolicyBlocked},
		{403, "cannotShareTeamDriveTopFolderWithAnyoneOrDomains", ShareErrPolicyBlocked},
		{403, "sharingRateLimitExceeded", ShareErrRateLimited},
		{404, "notFound", ShareErrNotFound},
		{403, "insufficientFilePermissions", ShareErrNotAllowed},
	}
	for _, tc := range cases {
		t.Run(tc.reason, func(t *testing.T) {
			f := newFakeShareDrive(t)
			f.addFile("F1", "a.txt", "text/plain", "root", true)
			f.fail("POST /files/F1/permissions", tc.status, tc.reason, 10)
			src := f.source(t, "me@example.org")
			res, err := src.ShareAddPeople(shareCtx, []string{"id:F1"}, ShareAddRequest{Emails: []string{"a@b.com"}, Role: "reader"}, nil)
			if err != nil {
				t.Fatal(err)
			}
			if res[0].OK || res[0].ErrorCode != tc.want || res[0].Error == "" {
				t.Fatalf("want %s, got %+v", tc.want, res[0])
			}
		})
	}
	// Single-item calls return the share_error text.
	f := newFakeShareDrive(t)
	src := f.source(t, "me@example.org")
	_, err := src.ShareGetInfo(shareCtx, "id:NOPE", nil)
	if err == nil || !strings.HasPrefix(err.Error(), "share_error:not_found: ") {
		t.Fatalf("got %v", err)
	}
}

func TestShareRetryThenSuccess(t *testing.T) {
	f := newFakeShareDrive(t)
	f.addFile("F1", "a.txt", "text/plain", "root", true)
	f.fail("GET /files/F1/permissions", 503, "backendError", 2)
	src := f.source(t, "me@example.org")
	if _, err := src.ShareGetInfo(shareCtx, "id:F1", nil); err != nil {
		t.Fatal(err)
	}
	if n := f.count("GET", "/files/F1/permissions"); n != 3 {
		t.Fatalf("want 3 attempts, got %d", n)
	}
	// Non-retryable errors are not retried.
	f.fail("PATCH /files/F1/permissions/p9", 403, "insufficientFilePermissions", 5)
	f.perms["F1"] = []map[string]any{{"id": "p9", "type": "user", "role": "reader", "emailAddress": "q@x.com"}}
	_ = src.ShareUpdateRole(shareCtx, "id:F1", "p9", "writer", nil)
	if n := f.count("PATCH", "/permissions/p9"); n != 1 {
		t.Fatalf("permanent error retried: %d calls", n)
	}
}

func TestShareGeneralAccessTransitions(t *testing.T) {
	setup := func(perms ...map[string]any) (*fakeShareDrive, *GDriveFileSource) {
		f := newFakeShareDrive(t)
		f.addFile("F1", "a.txt", "text/plain", "root", true)
		f.perms["F1"] = perms
		return f, f.source(t, "me@example.org")
	}

	// restricted: deletes anyone + domain, nothing else.
	f, src := setup(
		map[string]any{"id": "pa", "type": "anyone", "role": "reader"},
		map[string]any{"id": "pd", "type": "domain", "role": "reader", "domain": "example.org"},
		map[string]any{"id": "pu", "type": "user", "role": "reader", "emailAddress": "u@x.com"})
	res, err := src.ShareSetGeneralAccess(shareCtx, []string{"id:F1"}, "restricted", "", nil)
	if err != nil || !res[0].OK {
		t.Fatalf("%+v %v", res, err)
	}
	if f.count("DELETE", "/permissions/pa") != 1 || f.count("DELETE", "/permissions/pd") != 1 || f.count("DELETE", "/permissions/pu") != 0 {
		t.Fatalf("restricted deletes wrong: %+v", f.requests())
	}

	// anyone, none existing: create allowFileDiscovery=false.
	f, src = setup()
	if res, err = src.ShareSetGeneralAccess(shareCtx, []string{"id:F1"}, "anyone", "writer", nil); err != nil || !res[0].OK {
		t.Fatalf("%+v %v", res, err)
	}
	c := f.find("POST", "/permissions")
	if len(c) != 1 || c[0].Body["type"] != "anyone" || c[0].Body["role"] != "writer" || c[0].Body["allowFileDiscovery"] != false {
		t.Fatalf("create: %+v", c)
	}

	// anyone, existing anyone + domain: update role, delete domain.
	f, src = setup(
		map[string]any{"id": "pa", "type": "anyone", "role": "reader"},
		map[string]any{"id": "pd", "type": "domain", "role": "reader", "domain": "example.org"})
	if res, err = src.ShareSetGeneralAccess(shareCtx, []string{"id:F1"}, "anyone", "commenter", nil); err != nil || !res[0].OK {
		t.Fatalf("%+v %v", res, err)
	}
	if f.count("POST", "/permissions") != 0 || f.count("PATCH", "/permissions/pa") != 1 || f.count("DELETE", "/permissions/pd") != 1 {
		t.Fatalf("anyone transition: %+v", f.requests())
	}
	if f.find("PATCH", "/permissions/pa")[0].Body["role"] != "commenter" {
		t.Fatal("role not updated")
	}

	// domain: create with account domain; existing anyone removed.
	f, src = setup(map[string]any{"id": "pa", "type": "anyone", "role": "reader"})
	if res, err = src.ShareSetGeneralAccess(shareCtx, []string{"id:F1"}, "domain", "reader", nil); err != nil || !res[0].OK {
		t.Fatalf("%+v %v", res, err)
	}
	c = f.find("POST", "/permissions")
	if len(c) != 1 || c[0].Body["type"] != "domain" || c[0].Body["domain"] != "example.org" || f.count("DELETE", "/permissions/pa") != 1 {
		t.Fatalf("domain: %+v", f.requests())
	}

	// domain on a consumer account is refused with no write.
	f = newFakeShareDrive(t)
	f.addFile("F1", "a.txt", "text/plain", "root", true)
	f.aboutErr = true
	src = f.source(t, "someone@gmail.com")
	if _, err = src.ShareSetGeneralAccess(shareCtx, []string{"id:F1"}, "domain", "reader", nil); shareCode(err) != ShareErrInvalidSharingReq {
		t.Fatalf("got %v", err)
	}
	if _, err = src.ShareSetGeneralAccess(shareCtx, []string{"id:F1"}, "anyone", "owner", nil); shareCode(err) != ShareErrInvalidRole {
		t.Fatalf("got %v", err)
	}
}

func TestShareUpdateRoleAndRemove(t *testing.T) {
	f := newFakeShareDrive(t)
	f.addFile("F1", "a.txt", "text/plain", "root", true)
	f.perms["F1"] = []map[string]any{
		{"id": "own", "type": "user", "role": "owner", "emailAddress": "me@example.org"},
		{"id": "p1", "type": "user", "role": "reader", "emailAddress": "bob@x.com"},
	}
	src := f.source(t, "me@example.org")
	if err := src.ShareUpdateRole(shareCtx, "id:F1", "p1", "writer", nil); err != nil {
		t.Fatal(err)
	}
	u := f.find("PATCH", "/files/F1/permissions/p1")
	if len(u) != 1 || u[0].Body["role"] != "writer" || u[0].Query.Get("supportsAllDrives") != "true" {
		t.Fatalf("update: %+v", u)
	}
	if shareCode(src.ShareUpdateRole(shareCtx, "id:F1", "own", "reader", nil)) != ShareErrInvalidRole {
		t.Fatal("owner demotion must be invalid_role")
	}
	if err := src.ShareRemove(shareCtx, "id:F1", "p1", nil); err != nil {
		t.Fatal(err)
	}
	d := f.find("DELETE", "/files/F1/permissions/p1")
	if len(d) != 1 || d[0].Query.Get("supportsAllDrives") != "true" {
		t.Fatalf("delete: %+v", d)
	}
	if shareCode(src.ShareRemove(shareCtx, "id:F1", "own", nil)) != ShareErrNotAllowed {
		t.Fatal("owner removal must be refused")
	}
	if f.count("DELETE", "/permissions/own") != 0 || f.count("PATCH", "/permissions/own") != 0 {
		t.Fatal("owner must not be modified")
	}
}

func TestShareShortcutTargetRedirect(t *testing.T) {
	f := newFakeShareDrive(t)
	sc := f.addFile("SC", "link", "application/vnd.google-apps.shortcut", "root", true)
	sc["shortcutDetails"] = map[string]any{"targetId": "TGT", "targetMimeType": "text/plain"}
	f.addFile("TGT", "real.txt", "text/plain", "other", true)
	src := f.source(t, "me@example.org")

	res, err := src.ShareAddPeople(shareCtx, []string{"id:SC"}, ShareAddRequest{Emails: []string{"a@b.com"}, Role: "reader"}, nil)
	if err != nil || !res[0].OK || res[0].Name != "real.txt" {
		t.Fatalf("%+v %v", res, err)
	}
	if f.count("POST", "/files/TGT/permissions") != 1 || f.count("POST", "/files/SC/permissions") != 0 {
		t.Fatalf("shortcut not redirected: %+v", f.requests())
	}
	info, err := src.ShareGetInfo(shareCtx, "id:SC", nil)
	if err != nil || info.DriveID != "TGT" {
		t.Fatalf("info=%+v err=%v", info, err)
	}
	links, _ := src.ShareGetLinks(shareCtx, []string{"id:SC"}, nil)
	if links[0].Link != "https://drive.google.com/file/d/TGT/view" {
		t.Fatalf("link: %+v", links[0])
	}
}

func TestShareLogsMaskEmailsAndOmitMessage(t *testing.T) {
	f := newFakeShareDrive(t)
	f.addFile("F1", "a.txt", "text/plain", "root", true)
	f.fail("POST /files/F1/permissions", 503, "backendError", 1)
	src := f.source(t, "me@example.org")
	var lc shareLogCapture
	_, err := src.ShareAddPeople(shareCtx, []string{"id:F1"},
		ShareAddRequest{Emails: []string{"alice.smith@example.com"}, Role: "reader", Notify: true, Message: "TOPSECRETMESSAGE"}, lc.log)
	if err != nil {
		t.Fatal(err)
	}
	out := lc.all()
	if !strings.Contains(out, "al***@example.com") {
		t.Fatalf("masked email missing in logs: %q", out)
	}
	if strings.Contains(out, "alice.smith") || strings.Contains(out, "TOPSECRETMESSAGE") {
		t.Fatalf("log leaks data: %q", out)
	}
	if got := maskEmail("x@y.com"); got != "x***@y.com" {
		t.Fatalf("maskEmail short: %q", got)
	}
}

func TestManagerShareUnsupportedSource(t *testing.T) {
	m := NewManager(nil, nil, nil)
	for _, kind := range []string{"local", "sftp:host"} {
		_, err := m.GetShareLinks(shareCtx, kind, []string{"/x"})
		if err == nil || !strings.HasPrefix(err.Error(), "share_error:unsupported_source: ") {
			t.Fatalf("%s: got %v", kind, err)
		}
		if err := m.ShareRemove(shareCtx, kind, "/x", "p"); shareCode(err) != ShareErrUnsupportedSource {
			t.Fatalf("%s remove: %v", kind, err)
		}
	}
}

func newShareItem(t *testing.T, perms ...map[string]any) (*fakeShareDrive, *GDriveFileSource) {
	t.Helper()
	f := newFakeShareDrive(t)
	f.addFile("F1", "a.txt", "text/plain", "root", true)
	f.perms["F1"] = perms
	return f, f.source(t, "me@example.org")
}

// G1: only the account's own domain permission is reused; foreign domains are replaced.
func TestShareDomainUpsertIgnoresForeignDomain(t *testing.T) {
	f, src := newShareItem(t, map[string]any{"id": "pf", "type": "domain", "role": "reader", "domain": "partner.com"})
	res, err := src.ShareSetGeneralAccess(shareCtx, []string{"id:F1"}, "domain", "writer", nil)
	if err != nil || !res[0].OK {
		t.Fatalf("%+v %v", res, err)
	}
	c := f.find("POST", "/files/F1/permissions")
	if len(c) != 1 || c[0].Body["domain"] != "example.org" || c[0].Body["role"] != "writer" {
		t.Fatalf("create: %+v", c)
	}
	if f.count("PATCH", "/permissions/pf") != 0 || f.count("DELETE", "/permissions/pf") != 1 {
		t.Fatalf("foreign domain must be deleted, never updated: %+v", f.requests())
	}
}

// G2: narrowing deletes the broader permission first and reports a still-shared failure.
func TestShareNarrowingOrderAndPartialFailure(t *testing.T) {
	f, src := newShareItem(t,
		map[string]any{"id": "pa", "type": "anyone", "role": "reader"})
	if res, err := src.ShareSetGeneralAccess(shareCtx, []string{"id:F1"}, "domain", "reader", nil); err != nil || !res[0].OK {
		t.Fatalf("%+v %v", res, err)
	}
	var order []string
	for _, r := range f.requests() {
		if (r.Method == "DELETE" || r.Method == "POST") && strings.Contains(r.Path, "/permissions") {
			order = append(order, r.Method)
		}
	}
	if strings.Join(order, ",") != "DELETE,POST" {
		t.Fatalf("narrowing order: %v", order)
	}

	f, src = newShareItem(t,
		map[string]any{"id": "pa", "type": "anyone", "role": "reader"})
	f.fail("DELETE /files/F1/permissions/pa", 403, "insufficientFilePermissions", 5)
	res, err := src.ShareSetGeneralAccess(shareCtx, []string{"id:F1"}, "domain", "reader", nil)
	if err != nil || res[0].OK || !strings.Contains(res[0].Error, "hâlâ") || !strings.Contains(res[0].Error, "bağlantıyla") {
		t.Fatalf("%+v %v", res, err)
	}
	if f.count("POST", "/permissions") != 0 {
		t.Fatal("must not create after a failed narrowing delete")
	}
	f, src = newShareItem(t, map[string]any{"id": "pa", "type": "anyone", "role": "reader"})
	f.fail("DELETE /files/F1/permissions/pa", 500, "backendError", 9)
	res, _ = src.ShareSetGeneralAccess(shareCtx, []string{"id:F1"}, "restricted", "", nil)
	if res[0].OK || !strings.Contains(res[0].Error, "hâlâ") {
		t.Fatalf("%+v", res[0])
	}
}

// G3: a discoverable anyone permission is recreated as non-discoverable.
func TestShareDiscoverableRecreated(t *testing.T) {
	f, src := newShareItem(t, map[string]any{"id": "pa", "type": "anyone", "role": "reader", "allowFileDiscovery": true})
	info, err := src.ShareGetInfo(shareCtx, "id:F1", nil)
	if err != nil || !info.GeneralAccess.Discoverable {
		t.Fatalf("info=%+v err=%v", info, err)
	}
	if res, err := src.ShareSetGeneralAccess(shareCtx, []string{"id:F1"}, "anyone", "reader", nil); err != nil || !res[0].OK {
		t.Fatalf("%+v %v", res, err)
	}
	c := f.find("POST", "/files/F1/permissions")
	if f.count("DELETE", "/permissions/pa") != 1 || len(c) != 1 || c[0].Body["allowFileDiscovery"] != false || f.count("PATCH", "/permissions/pa") != 0 {
		t.Fatalf("%+v", f.requests())
	}
	// Own-domain discoverable permission too.
	f, src = newShareItem(t, map[string]any{"id": "pd", "type": "domain", "domain": "EXAMPLE.org", "role": "reader", "allowFileDiscovery": true})
	if res, err := src.ShareSetGeneralAccess(shareCtx, []string{"id:F1"}, "domain", "reader", nil); err != nil || !res[0].OK {
		t.Fatalf("%+v %v", res, err)
	}
	if f.count("DELETE", "/permissions/pd") != 1 || f.count("POST", "/permissions") != 1 {
		t.Fatalf("%+v", f.requests())
	}
}

// G4: transport errors embed the request URL; neither logs nor errors may leak it.
func TestSharePrivacyOnTransportError(t *testing.T) {
	f := newFakeShareDrive(t)
	f.addFile("F1", "a.txt", "text/plain", "root", true)
	svc, err := drive.NewService(shareCtx,
		option.WithHTTPClient(&http.Client{Transport: shareRT(func(r *http.Request) (*http.Response, error) {
			if r.Method == http.MethodPost {
				return nil, &url.Error{Op: "Post", URL: r.URL.String(), Err: errors.New("connection refused")}
			}
			return f.srv.Client().Transport.RoundTrip(r)
		})}),
		option.WithEndpoint(f.srv.URL+"/"), option.WithoutAuthentication())
	if err != nil {
		t.Fatal(err)
	}
	src := NewGDriveFileSourceWithAccount(svc, "a", "me@example.org")
	var lc shareLogCapture
	res, err := src.ShareAddPeople(shareCtx, []string{"id:F1"},
		ShareAddRequest{Emails: []string{"alice.smith@example.com"}, Role: "reader", Notify: true, Message: "TOPSECRETMESSAGE"}, lc.log)
	if err != nil || res[0].OK {
		t.Fatalf("%+v %v", res, err)
	}
	all := lc.all() + res[0].Error + res[0].ErrorCode
	for _, bad := range []string{"alice.smith", "TOPSECRETMESSAGE", "emailMessage", "http://"} {
		if strings.Contains(all, bad) {
			t.Fatalf("leak %q in %q", bad, all)
		}
	}
	if e := mapShareDriveError(&url.Error{Op: "Get", URL: "http://x/?emailMessage=SECRET", Err: errors.New("boom")}); strings.Contains(e.Error(), "SECRET") {
		t.Fatal("unknown message leaks error text")
	}
}

type shareRT func(*http.Request) (*http.Response, error)

func (r shareRT) RoundTrip(req *http.Request) (*http.Response, error) { return r(req) }

// G5: create is attempted once; list is still retried.
func TestShareCreateNotRetriedListRetried(t *testing.T) {
	f, src := newShareItem(t)
	f.fail("POST /files/F1/permissions", 503, "backendError", 5)
	res, _ := src.ShareAddPeople(shareCtx, []string{"id:F1"}, ShareAddRequest{Emails: []string{"a@b.com"}, Role: "reader"}, nil)
	if res[0].OK || f.count("POST", "/permissions") != 1 {
		t.Fatalf("create requests=%d res=%+v", f.count("POST", "/permissions"), res[0])
	}
	f, src = newShareItem(t)
	f.fail("GET /files/F1/permissions", 503, "backendError", 1)
	if _, err := src.ShareGetInfo(shareCtx, "id:F1", nil); err != nil {
		t.Fatal(err)
	}
	if f.count("GET", "/files/F1/permissions") != 2 {
		t.Fatalf("list attempts=%d", f.count("GET", "/files/F1/permissions"))
	}
}

// G6: the caller's own permission cannot be changed or removed.
func TestShareSelfProtection(t *testing.T) {
	f, src := newShareItem(t,
		map[string]any{"id": "perm-me", "type": "user", "role": "writer", "emailAddress": "other@x.com"},
		map[string]any{"id": "pe", "type": "user", "role": "writer", "emailAddress": "ME@example.org"})
	for _, id := range []string{"perm-me", "pe"} { // by About permissionId, then by e-mail
		if shareCode(src.ShareUpdateRole(shareCtx, "id:F1", id, "reader", nil)) != ShareErrNotAllowed ||
			shareCode(src.ShareRemove(shareCtx, "id:F1", id, nil)) != ShareErrNotAllowed {
			t.Fatalf("self %s not protected", id)
		}
	}
	if f.count("PATCH", "/permissions/pe")+f.count("DELETE", "/permissions/pe")+f.count("DELETE", "/permissions/perm-me") != 0 {
		t.Fatal("write issued for self")
	}
}

// G7: a viewer (permissions.list 403) gets read-only info, not an error.
func TestShareInfoViewerReadOnly(t *testing.T) {
	f, src := newShareItem(t)
	f.fail("GET /files/F1/permissions", 403, "insufficientFilePermissions", 5)
	info, err := src.ShareGetInfo(shareCtx, "id:F1", nil)
	if err != nil || info.CanShare || len(info.Permissions) != 0 || info.GeneralAccess.Type != "restricted" {
		t.Fatalf("info=%+v err=%v", info, err)
	}
}

// G8: inherited anyone/domain permissions are never touched.
func TestShareInheritedGeneralAccess(t *testing.T) {
	inh := []map[string]any{{"inherited": true, "permissionType": "member"}}
	f, src := newShareItem(t, map[string]any{"id": "pa", "type": "anyone", "role": "reader", "permissionDetails": inh})
	res, err := src.ShareSetGeneralAccess(shareCtx, []string{"id:F1"}, "restricted", "", nil)
	if err != nil || res[0].OK || res[0].ErrorCode != ShareErrNotAllowed || !strings.Contains(res[0].Error, "devral") {
		t.Fatalf("%+v %v", res, err)
	}
	res, _ = src.ShareSetGeneralAccess(shareCtx, []string{"id:F1"}, "anyone", "writer", nil)
	if res[0].OK || res[0].ErrorCode != ShareErrNotAllowed {
		t.Fatalf("%+v", res)
	}
	if f.count("DELETE", "/permissions/pa")+f.count("PATCH", "/permissions/pa")+f.count("POST", "/permissions") != 0 {
		t.Fatalf("inherited permission touched: %+v", f.requests())
	}
}

// G9: permissions.list follows nextPageToken.
func TestSharePermissionsPagination(t *testing.T) {
	var perms []map[string]any
	for i := 0; i < 5; i++ {
		perms = append(perms, map[string]any{"id": fmt.Sprintf("u%d", i), "type": "user", "role": "reader", "emailAddress": fmt.Sprintf("u%d@x.com", i)})
	}
	f, src := newShareItem(t, perms...)
	f.permPageSize = 2
	info, err := src.ShareGetInfo(shareCtx, "id:F1", nil)
	if err != nil || len(info.Permissions) != 5 || f.count("GET", "/files/F1/permissions") != 3 {
		t.Fatalf("n=%d err=%v calls=%d", len(info.Permissions), err, f.count("GET", "/files/F1/permissions"))
	}
}

func TestShareUnknownFallbackAndSharedDriveFields(t *testing.T) {
	e := mapShareDriveError(errors.New("weird"))
	if e.Code != ShareErrUnknown || strings.Contains(e.Msg, "weird") {
		t.Fatalf("%+v", e)
	}
	f := newFakeShareDrive(t)
	fl := f.addFile("S1", "sd.txt", "text/plain", "root", true)
	fl["driveId"] = "DRV"
	src := f.source(t, "me@example.org")
	info, err := src.ShareGetInfo(shareCtx, "id:S1", nil)
	if err != nil || info.DriveID != "S1" || !info.IsSharedDriveItem {
		t.Fatalf("%+v %v", info, err)
	}
}

// Folder and file with the same name: ResolveFolderID runs first (as in
// properties.go), so the folder wins.
func TestShareSameNameFolderWinsOverFile(t *testing.T) {
	f := newFakeShareDrive(t)
	f.addFile("FILE", "dup", "text/plain", "root", true)
	f.addFile("DIR", "dup", FolderMimeType, "root", true)
	src := f.source(t, "me@example.org")
	res, err := src.ShareGetLinks(shareCtx, []string{"/dup"}, nil)
	if err != nil || res[0].Link != "https://drive.google.com/file/d/DIR/view" {
		t.Fatalf("%+v %v", res, err)
	}
}

// H1: an inherited domain permission does not fail a successful "anyone" change.
func TestShareAnyoneIgnoresInheritedDomain(t *testing.T) {
	inh := []map[string]any{{"inherited": true, "permissionType": "member"}}
	f, src := newShareItem(t, map[string]any{"id": "pd", "type": "domain", "role": "reader", "domain": "example.org", "permissionDetails": inh})
	res, err := src.ShareSetGeneralAccess(shareCtx, []string{"id:F1"}, "anyone", "reader", nil)
	if err != nil || !res[0].OK {
		t.Fatalf("%+v %v", res, err)
	}
	if f.count("POST", "/permissions") != 1 || f.count("DELETE", "/permissions/pd") != 0 {
		t.Fatalf("%+v", f.requests())
	}
}

// H2: 404 on delete means the permission is already gone.
func TestShareDelete404IsSuccess(t *testing.T) {
	f, src := newShareItem(t, map[string]any{"id": "pa", "type": "anyone", "role": "reader"})
	f.fail("DELETE /files/F1/permissions/pa", 404, "notFound", 1)
	res, err := src.ShareSetGeneralAccess(shareCtx, []string{"id:F1"}, "restricted", "", nil)
	if err != nil || !res[0].OK {
		t.Fatalf("%+v %v", res, err)
	}
	f, src = newShareItem(t, map[string]any{"id": "p1", "type": "user", "role": "reader", "emailAddress": "b@x.com"})
	f.fail("DELETE /files/F1/permissions/p1", 404, "notFound", 1)
	if err := src.ShareRemove(shareCtx, "id:F1", "p1", nil); err != nil {
		t.Fatal(err)
	}
}

// H3: an inherited permission with the requested role is already the goal.
func TestShareInheritedSameRoleIsSuccess(t *testing.T) {
	inh := []map[string]any{{"inherited": true, "permissionType": "member"}}
	f, src := newShareItem(t, map[string]any{"id": "pa", "type": "anyone", "role": "reader", "permissionDetails": inh})
	res, _ := src.ShareSetGeneralAccess(shareCtx, []string{"id:F1"}, "anyone", "reader", nil)
	if !res[0].OK {
		t.Fatalf("same role: %+v", res[0])
	}
	res, _ = src.ShareSetGeneralAccess(shareCtx, []string{"id:F1"}, "anyone", "writer", nil)
	if res[0].OK || res[0].ErrorCode != ShareErrNotAllowed {
		t.Fatalf("different role: %+v", res[0])
	}
	f, src = newShareItem(t, map[string]any{"id": "pd", "type": "domain", "role": "reader", "domain": "example.org", "permissionDetails": inh})
	res, _ = src.ShareSetGeneralAccess(shareCtx, []string{"id:F1"}, "domain", "reader", nil)
	if !res[0].OK || f.count("POST", "/permissions") != 0 {
		t.Fatalf("domain same role: %+v", res[0])
	}
}
