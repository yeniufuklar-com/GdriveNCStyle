package shareservice

// Embedded Tailscale over IPC: while the service runs it owns the node, so
// Settings manages the login through these calls.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

	"gdrive_mirror_wails/pkg/i18n"
	"gdrive_mirror_wails/pkg/ncommander"
)

const codeTailscaleBusy = "TAILSCALE_BUSY"

// TailscaleOps are the functions behind /v1/tailscale/*; tests use fakes.
type TailscaleOps struct {
	Status func(context.Context) ncommander.NCShareTailscaleStatus
	Login  func(ctx context.Context, authKey string, open func(string) error) (string, error)
	Funnel func(ctx context.Context, open func(string) error) (string, error)
	Logout func(context.Context) error
}

func defaultTailscaleOps() TailscaleOps {
	return TailscaleOps{
		Status: ncommander.GetTailscaleStatus,
		Login:  ncommander.LoginTailscaleWith,
		Funnel: ncommander.EnableTailscaleFunnelWith,
		Logout: ncommander.LogoutTailscale,
	}
}

// SetTailscaleOps replaces them before Start. The zero value serves no
// Tailscale calls, like a service that predates them.
func (s *IPCServer) SetTailscaleOps(ops TailscaleOps) { s.tailscale = ops }

func (s *IPCServer) tailscaleRoutes(mux *http.ServeMux) {
	if s.tailscale.Status == nil {
		return
	}
	mux.HandleFunc("/v1/tailscale/status", s.handleTailscaleStatus)
	mux.HandleFunc("/v1/tailscale/login", s.handleTailscaleLogin)
	mux.HandleFunc("/v1/tailscale/logout", s.handleTailscaleLogout)
	mux.HandleFunc("/v1/tailscale/funnel", s.handleTailscaleFunnel)
}

func (s *IPCServer) handleTailscaleStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeIPCError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "GET required")
		return
	}
	st := s.tailscale.Status(r.Context())
	st.AuthURL = "" // one-time address; only a login call hands it out
	writeIPCJSON(w, http.StatusOK, st)
}

func (s *IPCServer) handleTailscaleLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeIPCError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "POST required")
		return
	}
	var req TailscaleLoginRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeIPCError(w, http.StatusBadRequest, "INVALID_JSON", "invalid request body")
		return
	}
	// A caller that gives up must not abort a sign-in halfway.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 35*time.Second)
	defer cancel()
	var openURL string
	res, err := s.tailscale.Login(ctx, req.AuthKey, func(u string) error { openURL = u; return nil })
	if err != nil {
		writeTailscaleError(w, err, req.AuthKey)
		return
	}
	writeIPCJSON(w, http.StatusOK, TailscaleActionResponse{Result: res, OpenURL: openURL})
}

func (s *IPCServer) handleTailscaleFunnel(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeIPCError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "POST required")
		return
	}
	var openURL string
	res, err := s.tailscale.Funnel(r.Context(), func(u string) error { openURL = u; return nil })
	if err != nil {
		writeTailscaleError(w, err, "")
		return
	}
	writeIPCJSON(w, http.StatusOK, TailscaleActionResponse{Result: res, OpenURL: openURL})
}

func (s *IPCServer) handleTailscaleLogout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeIPCError(w, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "POST required")
		return
	}
	if err := s.tailscale.Logout(r.Context()); err != nil {
		writeTailscaleError(w, err, "")
		return
	}
	writeIPCJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

var reTailscaleLoginAddress = regexp.MustCompile(`https://login\.tailscale\.com/[^\s"'<>]+`)

// RedactTailscaleSecrets removes the auth key and one-time login addresses from
// a message before it is shown or logged.
func RedactTailscaleSecrets(msg, authKey string) string {
	if key := strings.TrimSpace(authKey); key != "" {
		msg = strings.ReplaceAll(msg, key, "***")
	}
	return reTailscaleLoginAddress.ReplaceAllString(msg, "***")
}

func writeTailscaleError(w http.ResponseWriter, err error, authKey string) {
	if errors.Is(err, ncommander.ErrTailscaleNodeBusy) {
		writeIPCError(w, http.StatusConflict, codeTailscaleBusy, err.Error())
		return
	}
	writeIPCError(w, http.StatusBadRequest, "TAILSCALE_FAILED", RedactTailscaleSecrets(err.Error(), authKey))
}

type tailscaleUnsupportedError struct{}

func (tailscaleUnsupportedError) Error() string {
	return i18n.T("log_ncshare_tailscale_011", "Çalışan paylaşım servisi eski; Tailscale ayarları için paylaşım servisini güncelleyin")
}

// ErrTailscaleUnsupported reports a running service without the Tailscale calls.
var ErrTailscaleUnsupported error = tailscaleUnsupportedError{}

func (c *IPCClient) tailscaleCall(hc *http.Client, ctx context.Context, method, path string, body, out interface{}) error {
	err := c.doJSONWith(hc, ctx, method, "/v1/tailscale/"+path, body, out)
	var se *ipcStatusError
	if errors.As(err, &se) {
		switch {
		case se.status == http.StatusNotFound: // no such route
			return ErrTailscaleUnsupported
		case se.code == codeTailscaleBusy:
			return ncommander.ErrTailscaleNodeBusy
		}
	}
	return err
}

// TailscaleStatus returns the state of the service's embedded node.
func (c *IPCClient) TailscaleStatus(ctx context.Context) (*ncommander.NCShareTailscaleStatus, error) {
	var out ncommander.NCShareTailscaleStatus
	if err := c.tailscaleCall(c.httpClient, ctx, http.MethodGet, "status", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// TailscaleLogin signs the service's node in; it has its own, longer limit.
func (c *IPCClient) TailscaleLogin(ctx context.Context, authKey string) (*TailscaleActionResponse, error) {
	var out TailscaleActionResponse
	req := TailscaleLoginRequest{AuthKey: authKey}
	if err := c.tailscaleCall(c.loginClient, ctx, http.MethodPost, "login", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// TailscaleFunnel asks the service for the Funnel activation page.
func (c *IPCClient) TailscaleFunnel(ctx context.Context) (*TailscaleActionResponse, error) {
	var out TailscaleActionResponse
	if err := c.tailscaleCall(c.httpClient, ctx, http.MethodPost, "funnel", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// TailscaleLogout signs the service's node out and removes its saved login.
func (c *IPCClient) TailscaleLogout(ctx context.Context) error {
	return c.tailscaleCall(c.httpClient, ctx, http.MethodPost, "logout", nil, nil)
}
