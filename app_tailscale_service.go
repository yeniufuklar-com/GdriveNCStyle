package main

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"time"

	"gdrive_mirror_wails/pkg/i18n"
	"gdrive_mirror_wails/pkg/ncommander"
	"gdrive_mirror_wails/pkg/shareservice"
)

// While the share service is attached it owns the embedded Tailscale node, so
// the Settings actions go through it.

// Values of NCTunnelCapabilities.TailscaleServiceState. All of them mean "state
// unknown or not manageable", never "logged out".
const (
	tsStateOutdated    = "outdated"
	tsStateUnavailable = "unavailable"
	tsStateBusy        = "busy"
)

func (a *App) embeddedTailscaleStatus() (st ncommander.NCShareTailscaleStatus, viaService bool, state string) {
	client := a.activeShareServiceClient()
	if client == nil {
		st = ncommander.GetTailscaleStatus(a.opCtx())
	} else {
		viaService = true
		ctx, cancel := context.WithTimeout(a.opCtx(), 10*time.Second)
		defer cancel()
		live, err := client.TailscaleStatus(ctx)
		if err != nil {
			state = tsStateUnavailable
			if errors.Is(err, shareservice.ErrTailscaleUnsupported) {
				state = tsStateOutdated
			}
			return ncommander.NCShareTailscaleStatus{Installed: true, Managed: true}, true, state
		}
		st = *live
	}
	if st.BackendState == "Busy" {
		state = tsStateBusy
	}
	return st, viaService, state
}

func (a *App) loginEmbeddedTailscale(authKey string) (string, error) {
	client := a.activeShareServiceClient()
	if client == nil {
		return ncommander.LoginTailscale(a.opCtx(), authKey)
	}
	ctx, cancel := context.WithTimeout(a.opCtx(), 40*time.Second)
	defer cancel()
	res, err := client.TailscaleLogin(ctx, authKey)
	if err != nil {
		return "", err
	}
	return a.showServiceTailscalePage(res)
}

func (a *App) enableEmbeddedTailscaleFunnel() (string, error) {
	client := a.activeShareServiceClient()
	if client == nil {
		return ncommander.EnableTailscaleFunnel(a.opCtx())
	}
	ctx, cancel := context.WithTimeout(a.opCtx(), 20*time.Second)
	defer cancel()
	res, err := client.TailscaleFunnel(ctx)
	if err != nil {
		return "", err
	}
	return a.showServiceTailscalePage(res)
}

func (a *App) logoutEmbeddedTailscale() error {
	client := a.activeShareServiceClient()
	if client == nil {
		return ncommander.LogoutTailscale(a.opCtx())
	}
	ctx, cancel := context.WithTimeout(a.opCtx(), 20*time.Second)
	defer cancel()
	return client.TailscaleLogout(ctx)
}

// isTailscaleLoginURL accepts only https pages of the Tailscale login host.
func isTailscaleLoginURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.Host == "login.tailscale.com" && u.User == nil && u.Opaque == ""
}

// showServiceTailscalePage opens the page the service asked for, on this desktop.
func (a *App) showServiceTailscalePage(res *shareservice.TailscaleActionResponse) (string, error) {
	if res.OpenURL == "" {
		return res.Result, nil
	}
	if !isTailscaleLoginURL(res.OpenURL) {
		return "", errors.New(i18n.T("log_app_135", "Paylaşım servisi beklenmeyen bir adres döndürdü; açılmadı"))
	}
	open := a.tsOpenURL
	if open == nil {
		open = ncommander.OpenInDefaultBrowser
	}
	// As with a local login, the frontend shows the address if no browser opens.
	_ = open(res.OpenURL)
	return res.Result, nil
}

// tailscaleLogResult keeps one-time login addresses out of the log.
func tailscaleLogResult(res string) string {
	if strings.Contains(res, "login.tailscale.com") {
		return i18n.T("log_app_134", "giriş sayfası (adres günlüğe yazılmaz)")
	}
	return res
}
