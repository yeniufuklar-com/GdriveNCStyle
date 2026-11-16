//go:build windows

package main

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

// processElevationType reads the UAC elevation type of this process token:
// Full = an elevated split token ("Run as administrator" / over-the-shoulder
// elevation), Limited = the normal filtered token, Default = no split token
// (UAC off, built-in Administrator, standard user without UAC).
func processElevationType() elevationType {
	var v uint32
	var n uint32
	tok := windows.GetCurrentProcessToken()
	if err := windows.GetTokenInformation(tok, windows.TokenElevationType, (*byte)(unsafe.Pointer(&v)), uint32(unsafe.Sizeof(v)), &n); err != nil {
		return elevationDefault
	}
	switch v {
	case 2: // TokenElevationTypeFull
		return elevationFull
	case 3: // TokenElevationTypeLimited
		return elevationLimited
	}
	return elevationDefault // 1: TokenElevationTypeDefault
}
