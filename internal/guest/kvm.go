//go:build linux

package guest

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
)

// kvmDevice is the device a computer with nested virtualization has, for VMs of its own.
const kvmDevice = "/dev/kvm"

// openKVM lets every user in the guest use path, as udev's default rule does (MODE="0666"):
// the kernel makes it 0600 for root, and nothing in the guest runs udev, so the agent user
// (and an emulator or QEMU it starts) couldn't open it without sudo. Without the device, as
// on a computer without nested virtualization, it does nothing.
func openKVM(path string) error {
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&fs.ModeCharDevice == 0 {
		return fmt.Errorf("%s is not a device", path)
	}
	if info.Mode().Perm() == 0o666 {
		return nil
	}
	return os.Chmod(path, 0o666)
}
