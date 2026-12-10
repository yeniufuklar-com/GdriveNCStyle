//go:build !linux && !windows

package shareservice

import (
	"errors"

	"gdrive_mirror_wails/pkg/config"
)

var errOSServiceUnsupported = errors.New("arka plan servisi yalnızca Linux ve Windows için desteklenir")

func QueryOSStatus(_ string) OSStatus {
	return OSStatus{ServiceScope: "unsupported"}
}

func InstallService(_ string, _ config.ShareServiceConfig) error {
	return errOSServiceUnsupported
}

func UninstallService(_ string) error {
	return errOSServiceUnsupported
}

func StartService(_ string) error {
	return errOSServiceUnsupported
}

func StopService(_ string) error {
	return errOSServiceUnsupported
}

func RestartService(_ string) error {
	return errOSServiceUnsupported
}

func SetAutoStart(_ string, _ bool) error {
	return errOSServiceUnsupported
}
