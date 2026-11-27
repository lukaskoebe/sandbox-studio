package runtime

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/msbdb"
)

// A rebase hands a sandbox's owned disks over to its new VM instead of copying what they hold.
// With both VMs stopped, each disk's folders change VM by rename, which takes no time however
// much the disk holds, on any file system. msb has no call for it (microsandbox #2076), so
// Studio renames in msb's home, as AdoptDisks does, and relies only on this much of its layout:
//
//   - sandboxes/<vm>/owned-volumes/<id>/ holds the disk: disk.raw, and after a checkpoint the
//     qcow2 layers over it, whose sealed ones the checkpoint shares by hard link;
//   - sandboxes/<vm>/owned-disks/<id>/disk.json, when there, lists those layers by paths under
//     owned-volumes/<id>/, so they resolve in whichever VM's folder holds them.
//
// msb checks at start that a disk has the size the VM was made with, so a disk is handed over
// only to a VM whose own disk there has its size. Any other is copied, as is any disk whose
// layout Studio doesn't know.

// handOverDir is where HandOverDisks keeps, for each VM it gave disks to, the journal of its
// renames and the VM's own disks it put aside, in microsandbox's home so that each is a rename.
const handOverDir = "studio-rebase"

// handOverJournal is the journal's name in a VM's folder of handOverDir.
const handOverJournal = "moves.json"

// ownedDiskSchema is the version of msb's journal of an owned disk's layers that Studio knows.
const ownedDiskSchema = "microsandbox.runtime-owned-disk/1"

// errDiskInUse means a VM holds the lock of a disk to hand over.
var errDiskInUse = errors.New("a VM still uses the disk in")

// diskWait is how long a hand-over waits for a VM that was just stopped to let go of a disk.
var diskWait = 5 * time.Second

// awaitDisks is holdDisks, waiting up to diskWait for a VM to let go.
func awaitDisks(folders []string) (func(), error) {
	deadline := time.Now().Add(diskWait)
	for {
		release, err := holdDisks(folders)
		if !errors.Is(err, errDiskInUse) || time.Now().After(deadline) {
			return release, err
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// ErrDisksHandedOver means a VM holds disks handed over from another VM, which UndoHandOver or
// FinishHandOver has to settle first: removing the VM would remove them.
var ErrDisksHandedOver = errors.New("the VM holds disks handed over from another VM; Studio settles that first")

// DiskCheck says whether the owned disk at Path can be handed over from one VM to another.
type DiskCheck struct {
	Path   string // the guest path the disk is mounted at
	Reason string // why it can't, "" when it can
}

// handOverStep is one rename of a hand-over, by paths relative to microsandbox's home.
type handOverStep struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// handOverRecord is a hand-over's journal: the renames, in order, written before the first.
type handOverRecord struct {
	From  string         `json:"from"` // the VM the disks came from
	Steps []handOverStep `json:"steps"`
}

// ownedDiskID is msb's name for the owned disk mounted at guest (owned_volume_mount_id): the
// path's first 11 characters with all but letters, digits and dashes made underscores, and the
// first four bytes of its SHA-256.
func ownedDiskID(guest string) string {
	var id strings.Builder
	n := 0
	for _, c := range strings.TrimLeft(guest, "/") {
		if n == 11 {
			break
		}
		n++
		if c < 0x80 && (c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-') {
			id.WriteRune(c)
		} else {
			id.WriteByte('_')
		}
	}
	if id.Len() > 0 {
		id.WriteByte('_')
	}
	sum := sha256.Sum256([]byte(guest))
	id.WriteString(hex.EncodeToString(sum[:4]))
	return id.String()
}

// CanHandOverDisks says for each guest path whether the owned disk there can be handed over
// from the VM src to the VM dst: its layout is one Studio knows, both VMs' folders are on one
// file system with microsandbox's home, and dst's own disk there has its size. It only reads,
// so either VM may still run; HandOverDisks checks again with both stopped.
func (r *Runtime) CanHandOverDisks(src, dst string, paths []string) []DiskCheck {
	home, homeErr := msbdb.Home()
	checks := make([]DiskCheck, len(paths))
	for i, p := range paths {
		checks[i].Path = p
		err := homeErr
		if err == nil {
			err = handOverable(home, src, dst, p)
		}
		if err != nil {
			checks[i].Reason = err.Error()
		}
	}
	return checks
}

// handOverable returns why the disk at guest can't be handed over from src to dst, or nil.
func handOverable(home, src, dst, guest string) error {
	if !canHandOver {
		return errors.New("Studio doesn't hand disks over on this system yet")
	}
	if src == dst || !localPath(src) || !localPath(dst) || strings.ContainsRune(src+dst, filepath.Separator) {
		return fmt.Errorf("can't hand disks over from %q to %q", src, dst)
	}
	id := ownedDiskID(guest)
	srcDir, dstDir := vmDir(home, src), vmDir(home, dst)
	for _, dir := range []string{srcDir, dstDir} {
		if err := realDir(dir); err != nil {
			return err
		}
	}
	if same, err := sameDevice(home, srcDir, dstDir); err != nil {
		return err
	} else if !same {
		return errors.New("the VMs' folders aren't on the file system of microsandbox's home")
	}
	have, err := diskCapacity(srcDir, id)
	if err != nil {
		return err
	}
	want, err := diskCapacity(dstDir, id)
	if err != nil {
		return fmt.Errorf("the new VM's disk: %w", err)
	}
	if have != want {
		return fmt.Errorf("it has %d MiB and the new VM's disk %d MiB", have>>20, want>>20)
	}
	return nil
}

func vmDir(home, name string) string { return filepath.Join(home, "sandboxes", name) }

// realDir fails unless path is a directory and not a symlink.
func realDir(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%s is not a folder", path)
	}
	return nil
}

// diskCapacity returns the size of the owned disk id in the VM folder dir, as msb checks it at
// start, after checking that its layout is one Studio knows: a lone disk.raw, or the layers that
// msb's journal of the disk lists, all in the disk's folder.
func diskCapacity(dir, id string) (int64, error) {
	volume := filepath.Join(dir, "owned-volumes", id)
	if err := realDir(volume); err != nil {
		return 0, err
	}
	journalDir := filepath.Join(dir, "owned-disks", id)
	if _, err := os.Lstat(journalDir); errors.Is(err, fs.ErrNotExist) {
		// Without a journal msb takes disk.raw alone and refuses a folder with layers in it.
		entries, err := os.ReadDir(volume)
		if err != nil {
			return 0, err
		}
		for _, e := range entries {
			switch e.Name() {
			case "disk.raw", ".disk-owner", ".disk-owner.lock", "disk.raw.lock":
			default:
				return 0, fmt.Errorf("%s holds %s but no journal of its layers", volume, e.Name())
			}
		}
		return regularSize(filepath.Join(volume, "disk.raw"))
	} else if err != nil {
		return 0, err
	}
	if err := realDir(journalDir); err != nil {
		return 0, err
	}
	journal := filepath.Join(journalDir, "disk.json")
	info, err := os.Lstat(journal)
	if err != nil {
		return 0, err
	}
	if !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return 0, fmt.Errorf("%s is not a journal Studio knows", journal)
	}
	b, err := os.ReadFile(journal)
	if err != nil {
		return 0, err
	}
	var state struct {
		Schema   string `json:"schema"`
		DeviceID string `json:"device_id"`
		Layers   []struct {
			Path   string `json:"path"`
			Format string `json:"format"`
		} `json:"layers"`
	}
	if err := json.Unmarshal(b, &state); err != nil {
		return 0, fmt.Errorf("read %s: %w", journal, err)
	}
	if state.Schema != ownedDiskSchema {
		return 0, fmt.Errorf("%s is a journal of version %q, which Studio doesn't know", journal, state.Schema)
	}
	if state.DeviceID != id || len(state.Layers) == 0 {
		return 0, fmt.Errorf("%s doesn't describe the disk %s", journal, id)
	}
	// msb makes every layer of a chain the disk's size.
	capacity := int64(-1)
	for _, layer := range state.Layers {
		path, err := layerPath(dir, id, layer.Path)
		if err != nil {
			return 0, err
		}
		var size int64
		switch layer.Format {
		case "raw":
			size, err = regularSize(path)
		case "qcow2":
			size, err = qcow2Size(path)
		default:
			err = fmt.Errorf("%s has a layer of format %q, which Studio doesn't know", journal, layer.Format)
		}
		if err != nil {
			return 0, err
		}
		if capacity >= 0 && size != capacity {
			return 0, fmt.Errorf("the layers of %s differ in size", volume)
		}
		capacity = size
	}
	return capacity, nil
}

// layerPath resolves a layer path of the journal of disk id, which must lie in the disk's folder
// and pass through no symlink, against the VM folder dir.
func layerPath(dir, id, rel string) (string, error) {
	parts := strings.Split(rel, "/")
	if filepath.IsAbs(rel) || len(parts) < 3 || parts[0] != "owned-volumes" || parts[1] != id {
		return "", fmt.Errorf("the layer %s lies outside the disk's folder", rel)
	}
	path := dir
	for _, part := range parts {
		if part == "" || part == "." || part == ".." {
			return "", fmt.Errorf("the layer path %s is not one Studio knows", rel)
		}
		path = filepath.Join(path, part)
		info, err := os.Lstat(path)
		if err != nil {
			return "", err
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			return "", fmt.Errorf("the layer %s passes through a symlink", rel)
		}
	}
	return path, nil
}

// regularSize returns the size of path, which must be a regular file.
func regularSize(path string) (int64, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return 0, err
	}
	if !info.Mode().IsRegular() {
		return 0, fmt.Errorf("%s is not a regular file", path)
	}
	return info.Size(), nil
}

// qcow2Size returns the virtual size in the header of the qcow2 image at path.
func qcow2Size(path string) (int64, error) {
	if _, err := regularSize(path); err != nil {
		return 0, err
	}
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	var header [32]byte
	if _, err := io.ReadFull(f, header[:]); err != nil {
		return 0, fmt.Errorf("read the header of %s: %w", path, err)
	}
	if !bytes.Equal(header[:4], []byte{'Q', 'F', 'I', 0xfb}) {
		return 0, fmt.Errorf("%s is not a qcow2 image", path)
	}
	size := binary.BigEndian.Uint64(header[24:32])
	if size > 1<<62 {
		return 0, fmt.Errorf("%s has a size Studio doesn't believe", path)
	}
	return int64(size), nil
}

// HandOverDisks hands the owned disks at the guest paths over from the VM src to the VM dst, and
// puts dst's own disks there aside. Both VMs must be stopped, and each disk must pass
// CanHandOverDisks. It first writes the renames to a journal, so that UndoHandOver can put
// everything back whatever point they reached, and FinishHandOver drops what was put aside once
// dst is the sandbox's. A rename that fails is undone at once. dst can't be removed until one of
// the two has run.
func (r *Runtime) HandOverDisks(src, dst string, paths []string) error {
	home, err := msbdb.Home()
	if err != nil {
		return err
	}
	if _, err := os.Lstat(journalPath(home, dst)); err == nil {
		return fmt.Errorf("an earlier hand-over to %s isn't settled", dst)
	}
	ids := make([]string, len(paths))
	for i, p := range paths {
		if err := handOverable(home, src, dst, p); err != nil {
			return fmt.Errorf("hand over the disk at %s: %w", p, err)
		}
		ids[i] = ownedDiskID(p)
	}
	var folders []string
	for _, id := range ids {
		folders = append(folders, filepath.Join(vmDir(home, src), "owned-volumes", id), filepath.Join(vmDir(home, dst), "owned-volumes", id))
	}
	release, err := awaitDisks(folders)
	if err != nil {
		return err
	}
	defer release()

	steps, err := handOverPlan(home, src, dst, ids)
	if err != nil {
		return err
	}
	if err := writeJournal(home, dst, handOverRecord{From: src, Steps: steps}); err != nil {
		return err
	}
	for i, s := range steps {
		if err := os.Rename(filepath.Join(home, s.From), filepath.Join(home, s.To)); err != nil {
			err = fmt.Errorf("hand over %s: %w", s.From, err)
			if undo := undoSteps(home, steps[:i]); undo != nil {
				return errors.Join(err, fmt.Errorf("put back what was moved: %w", undo))
			}
			return errors.Join(err, dropJournal(home, dst))
		}
	}
	return syncStepDirs(home, steps)
}

// handOverPlan returns the renames that hand disks ids over from src to dst: for each of a
// disk's two folders, dst's goes aside, then src's takes its place. A folder one VM lacks has
// no rename: msb's journal of a disk is missing for a VM made by an older msb.
func handOverPlan(home, src, dst string, ids []string) ([]handOverStep, error) {
	var steps []handOverStep
	aside := filepath.Join(handOverDir, dst, "aside")
	for _, id := range ids {
		for _, kind := range []string{"owned-volumes", "owned-disks"} {
			from := filepath.Join("sandboxes", src, kind, id)
			to := filepath.Join("sandboxes", dst, kind, id)
			if _, err := os.Lstat(filepath.Join(home, to)); err == nil {
				steps = append(steps, handOverStep{From: to, To: filepath.Join(aside, kind, id)})
			} else if !errors.Is(err, fs.ErrNotExist) {
				return nil, err
			}
			if _, err := os.Lstat(filepath.Join(home, from)); err == nil {
				// The parent is there for owned-volumes; for owned-disks it may not be.
				parent := filepath.Dir(filepath.Join(home, to))
				if info, err := os.Stat(filepath.Dir(filepath.Join(home, from))); err == nil {
					if err := os.MkdirAll(parent, info.Mode().Perm()); err != nil {
						return nil, err
					}
				}
				steps = append(steps, handOverStep{From: from, To: to})
			} else if !errors.Is(err, fs.ErrNotExist) {
				return nil, err
			}
		}
	}
	return steps, nil
}

func journalPath(home, dst string) string {
	return filepath.Join(home, handOverDir, dst, handOverJournal)
}

// writeJournal makes dst's folder in handOverDir, with the folders to put dst's disks aside in,
// and writes rec there durably.
func writeJournal(home, dst string, rec handOverRecord) error {
	dir := filepath.Join(home, handOverDir, dst)
	for _, kind := range []string{"owned-volumes", "owned-disks"} {
		if err := os.MkdirAll(filepath.Join(dir, "aside", kind), 0o700); err != nil {
			return err
		}
	}
	b, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".moves-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), journalPath(home, dst)); err != nil {
		return err
	}
	for _, d := range []string{filepath.Join(dir, "aside"), dir, filepath.Join(home, handOverDir), home} {
		if err := syncDir(d); err != nil {
			return err
		}
	}
	return nil
}

// readJournal returns the journal of a hand-over to dst, or nil when there is none.
func readJournal(home, dst string) (*handOverRecord, error) {
	b, err := os.ReadFile(journalPath(home, dst))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var rec handOverRecord
	if err := json.Unmarshal(b, &rec); err != nil {
		return nil, fmt.Errorf("read the journal of the hand-over to %s: %w", dst, err)
	}
	for _, s := range rec.Steps {
		if !localPath(s.From) || !localPath(s.To) {
			return nil, fmt.Errorf("the journal of the hand-over to %s names %s → %s", dst, s.From, s.To)
		}
	}
	return &rec, nil
}

// localPath reports whether rel stays within the folder it is relative to.
func localPath(rel string) bool {
	return rel != "" && filepath.IsLocal(rel)
}

// undoSteps undoes steps, which ran in order up to some point, last first. No step renames to a
// path that was there before the hand-over, and a path a step empties is filled again only by
// the step right after it, which is undone first. So, going backwards, each step was done
// exactly when its source is gone and its target is there, also when an undo is run again
// after one cut short.
func undoSteps(home string, steps []handOverStep) error {
	for i := len(steps) - 1; i >= 0; i-- {
		from, to := filepath.Join(home, steps[i].From), filepath.Join(home, steps[i].To)
		_, fromErr := os.Lstat(from)
		_, toErr := os.Lstat(to)
		switch {
		case fromErr == nil:
			// Not done.
		case !errors.Is(fromErr, fs.ErrNotExist):
			return fromErr
		case toErr == nil:
			if err := os.Rename(to, from); err != nil {
				return fmt.Errorf("put %s back: %w", steps[i].From, err)
			}
		default:
			return fmt.Errorf("neither %s nor %s is there: %v", from, to, toErr)
		}
	}
	return syncStepDirs(home, steps)
}

// dropJournal removes the journal of a hand-over to dst that left nothing aside, and its folder.
func dropJournal(home, dst string) error {
	dir := filepath.Join(home, handOverDir, dst)
	for _, d := range []string{filepath.Join(dir, "aside", "owned-volumes"), filepath.Join(dir, "aside", "owned-disks"), filepath.Join(dir, "aside")} {
		if err := os.Remove(d); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	if err := os.Remove(journalPath(home, dst)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.Remove(dir); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	_ = os.Remove(filepath.Join(home, handOverDir)) // only when empty
	return nil
}

// UndoHandOver puts the disks HandOverDisks handed over to the VM dst back where they came from,
// and dst's own disks back in dst, from wherever the renames got to. It does nothing when no
// hand-over to dst is pending. Neither VM may run.
func (r *Runtime) UndoHandOver(dst string) error {
	home, err := msbdb.Home()
	if err != nil {
		return err
	}
	rec, err := readJournal(home, dst)
	if err != nil || rec == nil {
		return err
	}
	var folders []string
	for _, s := range rec.Steps {
		for _, p := range []string{s.From, s.To} {
			if strings.Contains(p, "owned-volumes") {
				folders = append(folders, filepath.Join(home, p))
			}
		}
	}
	release, err := awaitDisks(folders)
	if err != nil {
		return err
	}
	defer release()
	if err := undoSteps(home, rec.Steps); err != nil {
		return fmt.Errorf("undo the hand-over of disks from %s to %s: %w", rec.From, dst, err)
	}
	return dropJournal(home, dst)
}

// FinishHandOver keeps the disks handed over to the VM dst there, once dst is the sandbox's, and
// removes dst's own disks that were put aside, also what a finish cut short left of them.
func (r *Runtime) FinishHandOver(dst string) error {
	home, err := msbdb.Home()
	if err != nil {
		return err
	}
	rec, err := readJournal(home, dst)
	if err != nil {
		return err
	}
	if rec != nil {
		// A hand-over that is kept ran to the end: each rename's target is there.
		for _, s := range rec.Steps {
			if _, err := os.Lstat(filepath.Join(home, s.To)); err != nil {
				return fmt.Errorf("the hand-over of disks from %s to %s didn't finish: %w", rec.From, dst, err)
			}
		}
		// Without the journal dst can be removed again, and what is left aside is only waste.
		if err := os.Remove(journalPath(home, dst)); err != nil {
			return err
		}
		if err := syncDir(filepath.Join(home, handOverDir, dst)); err != nil {
			return err
		}
	}
	if err := os.RemoveAll(filepath.Join(home, handOverDir, dst)); err != nil {
		return err
	}
	_ = os.Remove(filepath.Join(home, handOverDir)) // only when empty
	return nil
}

// HandedOver reports whether disks were handed over to the VM name and not settled yet.
func (*Runtime) HandedOver(name string) bool { return handedOver(name) }

func handedOver(name string) bool {
	home, err := msbdb.Home()
	if err != nil {
		return false
	}
	_, err = os.Lstat(journalPath(home, name))
	return err == nil
}

// syncStepDirs makes the renames of steps durable: it syncs the folders they renamed in.
func syncStepDirs(home string, steps []handOverStep) error {
	seen := map[string]bool{}
	for _, s := range steps {
		for _, p := range []string{s.From, s.To} {
			dir := filepath.Dir(filepath.Join(home, p))
			if seen[dir] {
				continue
			}
			seen[dir] = true
			if err := syncDir(dir); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		}
	}
	return nil
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	if err := d.Sync(); err != nil && !errors.Is(err, os.ErrInvalid) {
		return err
	}
	return nil
}
