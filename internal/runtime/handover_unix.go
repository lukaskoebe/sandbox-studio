//go:build !windows

package runtime

import (
	"errors"
	"fmt"
	"path/filepath"

	"golang.org/x/sys/unix"
)

const canHandOver = true

// sameDevice reports whether the folders dirs are on the file system of home, so that a rename
// moves between them.
func sameDevice(home string, dirs ...string) (bool, error) {
	var want unix.Stat_t
	if err := unix.Stat(home, &want); err != nil {
		return false, err
	}
	for _, dir := range dirs {
		var st unix.Stat_t
		if err := unix.Lstat(dir, &st); err != nil {
			return false, err
		}
		if st.Dev != want.Dev {
			return false, nil
		}
	}
	return true, nil
}

// holdDisks takes the lock that a running VM holds on each owned disk folder in folders
// (owned_disk_lock_path), so that no VM uses one, nor starts on one, until release. A folder
// without the lock file was never started.
func holdDisks(folders []string) (release func(), err error) {
	var held []int
	release = func() {
		for _, fd := range held {
			unix.Close(fd)
		}
	}
	seen := map[string]bool{}
	for _, folder := range folders {
		// A second lock of the same file through another descriptor would wait for the first.
		if seen[folder] {
			continue
		}
		seen[folder] = true
		path := filepath.Join(folder, ".disk-owner")
		fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
		if errors.Is(err, unix.ENOENT) {
			continue
		}
		if err != nil {
			release()
			return nil, fmt.Errorf("open %s: %w", path, err)
		}
		held = append(held, fd)
		var st unix.Stat_t
		if err := unix.Fstat(fd, &st); err != nil || st.Mode&unix.S_IFMT != unix.S_IFREG {
			release()
			return nil, fmt.Errorf("%s is not a regular file", path)
		}
		if err := unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); err != nil {
			release()
			if errors.Is(err, unix.EWOULDBLOCK) {
				return nil, fmt.Errorf("%w: %s", errDiskInUse, folder)
			}
			return nil, fmt.Errorf("lock %s: %w", path, err)
		}
	}
	return release, nil
}
