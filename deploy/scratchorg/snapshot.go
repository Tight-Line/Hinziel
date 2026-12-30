package scratchorg

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// A definition file can name a Salesforce snapshot: new orgs then start as a
// copy of a finished one, and a first deploy of the same project changes
// nothing while taking minutes. Options.SnapshotProject is the fingerprint of
// the project the snapshot was made from. Deploy compares it with what it's
// about to deploy, and skips the deploy to a new org when they're the same.

// Fingerprint identifies what Deploy would deploy from a checkout: the
// project as prepared, and BeforeDeploy. The admin's access isn't in it: that
// takes seconds, so Deploy deploys it to every org. It's the value for
// Options.SnapshotProject when a snapshot is made of an org this checkout was
// deployed to.
func (o *Org) Fingerprint(workdir string) (string, error) {
	dir := filepath.Join(workdir, o.opts.Dir)
	if o.opts.Prepare == nil {
		return o.fingerprint(dir)
	}
	p, err := newPlan(dir, *o.opts.Prepare)
	if err != nil {
		return "", err
	}
	tmp, err := os.MkdirTemp("", "hinziel-prepare-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	if err := p.write(tmp); err != nil {
		return "", err
	}
	return o.fingerprint(tmp)
}

// fingerprint is Fingerprint for the directory Deploy deploys from: the
// checkout's project, or the prepared copy of it.
func (o *Org) fingerprint(from string) (string, error) {
	pkgDirs, err := packageDirs(from)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	add := func(label, root string) error {
		return filepath.WalkDir(root, func(name string, e fs.DirEntry, err error) error {
			if err != nil || e.IsDir() {
				return err
			}
			data, err := os.ReadFile(name)
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(root, name)
			if err != nil {
				return err
			}
			fmt.Fprintf(h, "%q %q %d\n", label, filepath.ToSlash(rel), len(data))
			h.Write(data)
			return nil
		})
	}
	for _, d := range append([]string{"sfdx-project.json", ".forceignore"}, pkgDirs...) {
		root := filepath.Join(from, filepath.FromSlash(d))
		if _, err := os.Stat(root); errors.Is(err, fs.ErrNotExist) && !slices.Contains(pkgDirs, d) {
			continue
		}
		if err := add(d, root); err != nil {
			return "", fmt.Errorf("fingerprint of the project: %w", err)
		}
	}
	for i, d := range o.opts.BeforeDeploy {
		if err := add(fmt.Sprintf("before %d", i), d); err != nil {
			return "", fmt.Errorf("fingerprint of the project: %w", err)
		}
	}
	return hex.EncodeToString(h.Sum(nil))[:16], nil
}

// inSnapshot reports whether the org already has what's in from, because it's
// as new as its snapshot and the snapshot was made from the same project.
func (o *Org) inSnapshot(isNew bool, from string) (bool, error) {
	if o.opts.SnapshotProject == "" || !isNew {
		return false, nil
	}
	if name, err := o.snapshotName(); err != nil || name == "" {
		return false, err // the org started empty
	}
	got, err := o.fingerprint(from)
	if err != nil {
		return false, err
	}
	if got != o.opts.SnapshotProject {
		o.log(fmt.Sprintf("the project (%s) isn't the one the snapshot was made from (%s): deploying all of it\n", got, o.opts.SnapshotProject))
		return false, nil
	}
	o.log(fmt.Sprintf("the snapshot already has this project (%s): nothing to deploy\n", got))
	return true, nil
}

func (o *Org) log(s string) {
	if o.opts.Prepare != nil {
		o.opts.Prepare.log(s)
		return
	}
	fmt.Fprint(os.Stderr, s)
}

// snapshotName is the snapshot the definition file names; "" = none.
func (o *Org) snapshotName() (string, error) {
	data, err := os.ReadFile(o.opts.Definition)
	if err != nil {
		return "", fmt.Errorf("scratch org definition: %w", err)
	}
	var def struct {
		Snapshot string `json:"snapshot"`
	}
	if err := json.Unmarshal(data, &def); err != nil {
		return "", fmt.Errorf("scratch org definition %s: %w", o.opts.Definition, err)
	}
	return def.Snapshot, nil
}

func (o *Org) checkSnapshot() error {
	if o.opts.SnapshotProject == "" {
		return nil
	}
	name, err := o.snapshotName()
	if err != nil {
		return nil // Check reports an unreadable definition itself
	}
	if name == "" {
		return errors.New("SnapshotProject is set, but the scratch org definition names no snapshot: every new org would stay empty")
	}
	return nil
}

// sharedProfilesID names the record of how every new org from this snapshot
// returns its profiles: reading them takes minutes, and they're the same in
// each. "" when they might not be, because Setup or PostDeploy ran.
func (o *Org) sharedProfilesID() string {
	if len(o.opts.Setup)+len(o.opts.PostDeploy) > 0 {
		return ""
	}
	name, err := o.snapshotName()
	if err != nil || name == "" {
		return ""
	}
	parts := []string{o.opts.DevHub, name, o.opts.SnapshotProject}
	for _, p := range o.opts.PackageSetup {
		parts = append(parts, p.ID)
	}
	sum := sha256.Sum256([]byte(strings.Join(append(parts, o.opts.Packages...), "\n")))
	return "snapshot-" + hex.EncodeToString(sum[:8])
}
