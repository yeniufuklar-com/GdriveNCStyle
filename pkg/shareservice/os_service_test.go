//go:build linux

package shareservice

import (
	"strings"
	"testing"
)

func TestRenderSystemdUnit(t *testing.T) {
	unit := RenderSystemdUnit(SystemdUnitOptions{
		BinaryPath:      "/opt/My App/gdrivetools-service",
		DataDir:         "/home/user/.config/GDriveTools",
		RestartOnCrash:  true,
		RestartDelaySec: 7,
		DrainTimeoutSec: 15,
		IsSystem:        false,
	})
	for _, want := range []string{
		`ExecStart="/opt/My App/gdrivetools-service" run --data-dir "/home/user/.config/GDriveTools"`,
		`Restart=on-failure`,
		`RestartSec=7s`,
		`TimeoutStopSec=20s`,
		`NoNewPrivileges=true`,
		`WantedBy=default.target`,
	} {
		if !strings.Contains(unit, want) {
			t.Fatalf("unit missing %q:\n%s", want, unit)
		}
	}

	sysUnit := RenderSystemdUnit(SystemdUnitOptions{
		BinaryPath:     "/usr/bin/gdrivetools-service",
		DataDir:        "/var/lib/gdrivetools",
		User:           "user",
		Group:          "user",
		RestartOnCrash: false,
		IsSystem:       true,
	})
	for _, want := range []string{
		"User=user",
		"Group=user",
		"Restart=no",
		"WantedBy=multi-user.target",
	} {
		if !strings.Contains(sysUnit, want) {
			t.Fatalf("system unit missing %q:\n%s", want, sysUnit)
		}
	}
}
