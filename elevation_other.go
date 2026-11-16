//go:build !windows

package main

// processElevationType: UAC elevation only exists on Windows.
func processElevationType() elevationType { return elevationDefault }
