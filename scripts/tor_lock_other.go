//go:build !linux

package torinstaller

// LockInfo is unavailable outside the systemd installer platform.
func LockInfo() (pid int, paused bool) { return 0, false }
