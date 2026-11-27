package runtime

import "errors"

// Windows locks a disk in another file and keeps a VM's folders open differently; a rebase
// there copies its disks.
const canHandOver = false

func sameDevice(string, ...string) (bool, error) { return false, nil }

func holdDisks([]string) (func(), error) {
	return nil, errors.New("Studio doesn't hand disks over on Windows")
}
