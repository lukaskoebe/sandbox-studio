package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/msbdb"
)

// adoptDir is where AdoptDisks keeps a VM's directory while msb makes it a new record, in
// microsandbox's home so that moving it there is a rename.
const adoptDir = "studio-repair"

// adoptMarker, in an AdoptDisks's directory of adoptDir, says that msb may have a new record
// of the VM, whose directory holds only empty disks, while the VM's own disks are aside. It is
// written before msb makes the record and goes with the directory once the disks are back in
// place; SettleAdoption settles what a repair cut short left behind.
const adoptMarker = "adopting"

// CatalogID returns the id of msb's record of the VM name. Once this process's msb library has
// opened the catalog, only msb may open it here (SQLite's locks belong to the process), so the
// host build asks a separate process. AdoptDisks needs it for a VM with snapshot ancestry.
var CatalogID func(ctx context.Context, name string) (int64, error)

// lineageFile is where msb 0.7.12 and later keep a VM's latest snapshot, the parent of its
// next one, bound to the id of the VM's record: a cursor of another record fails every
// checkpoint with "snapshot ancestry belongs to another sandbox instance".
const lineageFile = "snapshot-lineage.json"

// ErrNoDisks means msb has no record of a VM and no directory of its disks is left either.
var ErrNoDisks = errors.New("the VM's disks are gone too")

// VMDirectory is the directory msb keeps a VM's disks in, whether or not its catalog still
// has a record of the VM.
func VMDirectory(name string) (string, error) {
	home, err := msbdb.Home()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "sandboxes", name), nil
}

// LostDisks returns the directory holding the disks of the VM name, which msb's catalog has
// no record of: msb's own directory for it, or what an interrupted AdoptDisks kept aside. It
// returns ErrNoDisks when there is neither.
func LostDisks(name string) (string, error) {
	dir, err := VMDirectory(name)
	if err != nil {
		return "", err
	}
	if hasDisks(dir) {
		return dir, nil
	}
	kept, err := keptDisks(filepath.Dir(filepath.Dir(dir)), name)
	if err != nil {
		return "", err
	}
	if kept == "" {
		return "", ErrNoDisks
	}
	return kept, nil
}

// hasDisks reports whether dir is a VM's directory with its owned disks.
func hasDisks(dir string) bool {
	info, err := os.Lstat(filepath.Join(dir, "owned-volumes"))
	return err == nil && info.IsDir()
}

// keptDisks returns the newest directory of name's disks an interrupted AdoptDisks left in
// home's adoptDir, or "".
func keptDisks(home, name string) (string, error) {
	entries, err := os.ReadDir(filepath.Join(home, adoptDir))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	var found []string
	for _, e := range entries {
		if e.IsDir() && strings.HasPrefix(e.Name(), name+".") {
			if d := filepath.Join(home, adoptDir, e.Name(), "disks"); hasDisks(d) {
				found = append(found, d)
			}
		}
	}
	// The names end in a UTC time, so they sort by it.
	slices.Sort(found)
	if len(found) == 0 {
		return "", nil
	}
	return found[len(found)-1], nil
}

// AdoptDisks gives the VM name, which msb's catalog has lost, a new record around the disks
// it left: msb makes a new VM from spec in transfer mode, the way it made the lost one, and
// once it is stopped its directory is swapped for the lost VM's, so the record now points at
// the old disks, root disk and checkpoints included. The VM is left stopped; starting it
// boots the old disks. spec must be the one the lost VM was made with: its disk sizes are
// checked against the disks when it starts.
//
// The old directory is first moved aside into microsandbox's home, and is moved back if msb
// can't make the record. Before msb makes it, a marker goes next to the disks: if Studio stops
// part way, msb's new record would boot empty disks, and SettleAdoption, which Studio runs
// before anything else touches the VM, undoes it or finishes the swap.
func (r *Runtime) AdoptDisks(ctx context.Context, name string, spec Spec, agentSocket string, labels map[string]string) (err error) {
	status, err := r.Status(ctx, name)
	if err != nil {
		return err
	}
	if status != StatusAbsent {
		return fmt.Errorf("msb still has a record of %s", name)
	}
	disks, err := LostDisks(name)
	if err != nil {
		return err
	}
	if why, err := unfinishedLayout(disks); err != nil {
		return err
	} else if why != "" {
		return fmt.Errorf("Studio leaves the disks in %s as they are: %s. Run `msb self repair --sandbox %s` in a terminal", disks, why, name)
	}
	dir, err := VMDirectory(name)
	if err != nil {
		return err
	}
	home := filepath.Dir(filepath.Dir(dir))
	aside := filepath.Dir(disks) // the directory of an earlier, interrupted adoption
	if disks == dir {
		aside = filepath.Join(home, adoptDir, name+"."+time.Now().UTC().Format("20060102T150405Z"))
		if err := os.MkdirAll(aside, 0o700); err != nil {
			return err
		}
		if err := os.Rename(dir, filepath.Join(aside, "disks")); err != nil {
			return fmt.Errorf("move the VM's disks aside: %w", err)
		}
		disks = filepath.Join(aside, "disks")
	} else {
		// msb's directory for the name is a leftover without disks, from a record that was
		// never made: msb won't make a new one over it. A new VM's directory an earlier try
		// left aside would stand in the way of this one's, and tell SettleAdoption that the swap
		// was under way.
		for _, d := range []string{dir, filepath.Join(aside, "new")} {
			if _, err := os.Lstat(d); err == nil {
				if err := os.Rename(d, filepath.Join(aside, fmt.Sprintf("leftover-%d", time.Now().UnixNano()))); err != nil {
					return fmt.Errorf("move a leftover directory aside: %w", err)
				}
			}
		}
	}
	if err := writeAdoptMarker(aside); err != nil {
		return fmt.Errorf("mark the repair as under way: %w", err)
	}
	swapped := false // once the disks are msb's directory again, undoing would remove them
	defer func() {
		if err == nil || swapped {
			return
		}
		// Undo the new record, whose directory holds only empty disks, and put the old disks
		// back where msb keeps them, so that the next try finds them there. An undo that fails
		// leaves the marker, for SettleAdoption to try again.
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		defer cancel()
		if undoErr := settleAside(dir, aside, func() error { return r.Remove(cleanup, name) }); undoErr != nil {
			err = errors.Join(err, undoErr)
		}
	}()

	if err := r.create(ctx, name, spec, agentSocket, labels, false); err != nil {
		return fmt.Errorf("make a new record: %w", err)
	}
	if err := r.Stop(ctx, name); err != nil {
		return fmt.Errorf("stop the new VM: %w", err)
	}
	// The disks' snapshot ancestry names the lost record: bind it to the new one, before the
	// disks are back in place, so that a failure still leaves them aside.
	if err := r.rebindLineage(ctx, disks, name); err != nil {
		return err
	}
	fresh := filepath.Join(aside, "new")
	if err := os.Rename(dir, fresh); err != nil {
		return fmt.Errorf("move the new VM's directory aside: %w", err)
	}
	if err := os.Rename(disks, dir); err != nil {
		if back := os.Rename(fresh, dir); back != nil {
			return errors.Join(fmt.Errorf("put the disks in place: %w", err), fmt.Errorf("put the new VM's directory back: %v", back))
		}
		return fmt.Errorf("put the disks in place: %w", err)
	}
	swapped = true
	// What is left aside is the new VM's empty disks, leftovers and the marker.
	return dropAside(aside)
}

// writeAdoptMarker writes adoptMarker into aside, durably: from here on msb may make a record
// of the VM that boots empty disks.
func writeAdoptMarker(aside string) error {
	f, err := os.OpenFile(filepath.Join(aside, adoptMarker), os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(time.Now().UTC().Format(time.RFC3339) + "\n"); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	_ = syncDir(aside) // best effort: Windows can't sync a directory
	return nil
}

// pendingAdoptions returns the directories of home's adoptDir that an AdoptDisks of name left
// with its marker, oldest first.
func pendingAdoptions(home, name string) ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(home, adoptDir))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var found []string
	for _, e := range entries {
		if !e.IsDir() || !strings.HasPrefix(e.Name(), name+".") {
			continue
		}
		aside := filepath.Join(home, adoptDir, e.Name())
		if _, err := os.Lstat(filepath.Join(aside, adoptMarker)); err == nil {
			found = append(found, aside)
		}
	}
	slices.Sort(found) // the names end in a UTC time
	return found, nil
}

// AdoptionPending reports whether an AdoptDisks of the VM name was cut short, by Studio
// stopping or an undo that failed, so that SettleAdoption has to run before the VM is used.
func (*Runtime) AdoptionPending(name string) bool {
	home, err := msbdb.Home()
	if err != nil {
		return false
	}
	found, err := pendingAdoptions(home, name)
	return err != nil || len(found) > 0
}

// SettleAdoption settles every AdoptDisks of the VM name that was cut short (AdoptionPending).
// Until then msb may have a record of the VM around empty disks, which a start would boot, while
// the VM's own disks lie in adoptDir. A repair that had moved the new VM's directory aside
// already is finished; any other is undone: the new record goes, and the disks go back where msb
// keeps them, so that the sandbox is lost, and can be repaired, again. It does nothing when no
// repair is pending.
func (r *Runtime) SettleAdoption(ctx context.Context, name string) error {
	home, err := msbdb.Home()
	if err != nil {
		return err
	}
	return settleAdoptions(home, name, func() error { return r.Remove(ctx, name) })
}

// settleAdoptions is SettleAdoption in home, removing msb's record of name with removeRecord.
func settleAdoptions(home, name string, removeRecord func() error) error {
	found, err := pendingAdoptions(home, name)
	if err != nil {
		return err
	}
	dir := filepath.Join(home, "sandboxes", name)
	for _, aside := range found {
		if err := settleAside(dir, aside, removeRecord); err != nil {
			return err
		}
	}
	return nil
}

// settleAside settles the AdoptDisks that kept the disks of the VM whose directory msb keeps in
// dir in aside, from whatever point it reached, and then removes aside. Each step is a rename,
// so that settling again after a settle cut short finds where it got to.
func settleAside(dir, aside string, removeRecord func() error) error {
	disks := filepath.Join(aside, "disks")
	if _, err := os.Lstat(disks); err == nil {
		if err := putDisksBack(dir, aside, removeRecord); err != nil {
			return err
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if !hasDisks(dir) {
		// The disks left aside but aren't in place: something else moved them.
		return fmt.Errorf("the disks of the repair in %s are neither there nor in %s; Studio leaves both as they are", aside, dir)
	}
	return dropAside(aside)
}

// putDisksBack moves the disks aside/disks to dir. With the swap of directories under way (the
// new VM stopped, the disks' ancestry bound to it and its directory moved to aside/new) it only
// does the swap's last rename. Otherwise it removes msb's new record, whose directory holds only
// empty disks, first.
func putDisksBack(dir, aside string, removeRecord func() error) error {
	disks := filepath.Join(aside, "disks")
	_, freshErr := os.Lstat(filepath.Join(aside, "new"))
	_, dirErr := os.Lstat(dir)
	if freshErr == nil && errors.Is(dirErr, fs.ErrNotExist) {
		if err := os.Rename(disks, dir); err != nil {
			return fmt.Errorf("put the disks in place: %w; they stay in %s", err, disks)
		}
		return nil
	}
	if err := removeRecord(); err != nil {
		return fmt.Errorf("remove the new record: %v; the disks stay in %s", err, disks)
	}
	if _, err := os.Lstat(dir); err == nil {
		if hasDisks(dir) {
			return fmt.Errorf("the new record's directory %s is still there; the disks stay in %s", dir, disks)
		}
		// A leftover without disks, from a record never made: msb won't make another over it.
		if err := os.Rename(dir, filepath.Join(aside, fmt.Sprintf("leftover-%d", time.Now().UnixNano()))); err != nil {
			return fmt.Errorf("move a leftover directory aside: %w; the disks stay in %s", err, disks)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.Rename(disks, dir); err != nil {
		return fmt.Errorf("the disks stay in %s: %v", disks, err)
	}
	_ = syncDir(filepath.Dir(dir))
	return nil
}

// dropAside removes an AdoptDisks's directory, which no longer holds the VM's disks, with its
// marker, and adoptDir once it is empty.
func dropAside(aside string) error {
	if err := os.RemoveAll(aside); err != nil {
		return fmt.Errorf("the VM has its disks back, but %s could not be removed: %w", aside, err)
	}
	_ = os.Remove(filepath.Dir(aside)) // only when empty
	return nil
}

// rebindLineage binds the snapshot ancestry in the VM directory dir to msb's record of name,
// keeping the snapshot it names. A directory without ancestry is left as it is.
func (r *Runtime) rebindLineage(ctx context.Context, dir, name string) error {
	path := filepath.Join(dir, lineageFile)
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read the VM's snapshot ancestry: %w", err)
	}
	var cursor struct {
		SandboxID  int64  `json:"sandbox_id"`
		SnapshotID string `json:"snapshot_id"`
	}
	if err := json.Unmarshal(b, &cursor); err != nil || cursor.SnapshotID == "" {
		return fmt.Errorf("the VM's snapshot ancestry %s can't be read: %v", path, err)
	}
	if CatalogID == nil {
		return errors.New("Studio can't read the id of msb's new record of the VM here")
	}
	id, err := CatalogID(ctx, name)
	if err != nil {
		return fmt.Errorf("read the id of msb's new record of the VM: %w", err)
	}
	if id == cursor.SandboxID {
		return nil
	}
	cursor.SandboxID = id
	b, err = json.Marshal(cursor)
	if err != nil {
		return err
	}
	// As msb writes it: a whole new file, renamed over the old one.
	tmp, err := os.CreateTemp(dir, ".snapshot-lineage-*")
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
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("bind the VM's snapshot ancestry to its new record: %w", err)
	}
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		d.Close()
	}
	return nil
}

// RemoveLostDisks removes the disks of the VM name that msb's catalog has no record of, for a
// sandbox being deleted: Remove finds no record to remove, and msb removes a VM's directory
// only with its record. It removes msb's directory for the VM and what repairs of it kept
// aside in adoptDir. It refuses while msb has a record of name, which owns that directory, or
// while disks handed over to the VM or a repair of it aren't settled.
func (r *Runtime) RemoveLostDisks(ctx context.Context, name string) error {
	status, err := r.Status(ctx, name)
	if err != nil {
		return err
	}
	if status != StatusAbsent {
		return fmt.Errorf("msb has a record of %s, which owns its disks", name)
	}
	home, err := msbdb.Home()
	if err != nil {
		return err
	}
	return removeLostDisks(home, name)
}

// removeLostDisks is RemoveLostDisks in home, once msb has no record of name.
func removeLostDisks(home, name string) error {
	if name == "" || strings.ContainsAny(name, `./\`) {
		return fmt.Errorf("%q is not a VM's name", name)
	}
	if _, err := os.Lstat(journalPath(home, name)); err == nil {
		return fmt.Errorf("remove the disks of %s: %w", name, ErrDisksHandedOver)
	}
	if found, err := pendingAdoptions(home, name); err != nil {
		return err
	} else if len(found) > 0 {
		return fmt.Errorf("a repair of %s isn't settled", name)
	}
	var errs []error
	if err := os.RemoveAll(filepath.Join(home, "sandboxes", name)); err != nil {
		errs = append(errs, err)
	}
	entries, err := os.ReadDir(filepath.Join(home, adoptDir))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		errs = append(errs, err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), name+".") {
			if err := os.RemoveAll(filepath.Join(home, adoptDir, e.Name())); err != nil {
				errs = append(errs, err)
			}
		}
	}
	_ = os.Remove(filepath.Join(home, adoptDir)) // only when empty
	return errors.Join(errs...)
}

// LostDisks is the package's LostDisks, for the sandbox manager.
func (r *Runtime) LostDisks(name string) (string, error) { return LostDisks(name) }
