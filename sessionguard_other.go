//go:build !windows

package main

// otherInstanceAlive: the session guard is only needed for the Windows
// installed layout; elsewhere instances behave as before.
func otherInstanceAlive(string) sessionGuardState { return guardAlone }

// releaseSessionGuard: nothing to release outside Windows.
func releaseSessionGuard() {}
