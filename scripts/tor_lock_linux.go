package torinstaller

import (
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// LockInfo never creates, deletes or writes the lock file. A file left behind
// after a finished installation is harmless. Avoid walking /proc in that case.
func LockInfo() (pid int, paused bool) {
	return lockInfo("/run/rospanel-install-tor.lock")
}

func lockInfo(path string) (int, bool) {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return 0, false
	}
	if unix.Flock(fd, unix.LOCK_SH|unix.LOCK_NB) != unix.EWOULDBLOCK {
		_ = unix.Close(fd)
		return 0, false
	}
	f := os.NewFile(uintptr(fd), "rospanel-install-tor.lock")
	defer f.Close()
	lock, err := f.Stat()
	if err != nil || !lock.Mode().IsRegular() {
		return 0, false
	}
	// The panel may lack permission to inspect another service's fd table.
	// Use a bounded hint only for a live lock and a verified bash process.
	hint, _ := io.ReadAll(io.LimitReader(f, 32))
	if id, err := strconv.Atoi(strings.TrimSpace(string(hint))); len(hint) < 32 && err == nil && id > 0 {
		if state := bashState(strconv.Itoa(id)); state != "" {
			return id, state == "T" || state == "t"
		}
	}
	return installerLock(lock)
}

func bashState(name string) string {
	stat, _ := os.ReadFile("/proc/" + name + "/stat")
	s, ok := strings.CutPrefix(string(stat), name+" (bash) ")
	if !ok || len(s) < 2 || s[1] != ' ' {
		return ""
	}
	return s[:1]
}

// flock -n 9 exits after locking an inherited file description. Some kernels
// then omit it from /proc/locks or show PID 0. fdinfo retains the actual lock.
// Select the oldest matching bash rather than a curl/jq child inheriting fd 9.
func installerLock(lock os.FileInfo) (pid int, paused bool) {
	dir, err := os.Open("/proc")
	if err != nil {
		return 0, false
	}
	defer dir.Close()
	deadline := time.Now().Add(100 * time.Millisecond)
	for time.Now().Before(deadline) {
		names, err := dir.Readdirnames(64)
		for _, name := range names {
			id, e := strconv.Atoi(name)
			if e != nil || id <= 0 {
				continue
			}
			process := "/proc/" + name
			fd, e := os.Stat(process + "/fd/9")
			if e != nil || !os.SameFile(fd, lock) {
				continue
			}
			info, _ := os.ReadFile(process + "/fdinfo/9")
			fields := strings.Fields(string(info))
			if !strings.Contains(strings.Join(fields, " "), " FLOCK ADVISORY WRITE ") {
				continue
			}
			state := bashState(name)
			if state == "" {
				continue
			}
			stopped := state == "T" || state == "t"
			if pid == 0 || (stopped && !paused) || (stopped == paused && id < pid) {
				pid, paused = id, stopped
			}
		}
		if err != nil {
			break
		}
	}
	return pid, paused
}
