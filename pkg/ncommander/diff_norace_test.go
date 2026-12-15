//go:build !race

package ncommander

// raceEnabled is true when the tests run under the race detector (timing
// assertions are skipped then).
const raceEnabled = false
