package scratchorg

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
)

// Package is a package version to install, and what it needs in the org
// before it does.
type Package struct {
	// ID is the package version's ID (04t…).
	ID string
	// Name is what errors call it, such as its namespace; "" = only the ID.
	Name string
	// Before are directories in the metadata format (with a package.xml)
	// deployed right before the package, in order: NPSP, for one, needs
	// record types that its package doesn't bring. They're skipped once the
	// package is installed, and deployed again if a run ended before that,
	// so they must be safe to repeat. Like Options.Definition, they're on
	// the factory's host.
	Before []string
}

// publishWait is how many minutes a package in PackageSetup may take to
// become available where the org runs. A new org's instance may not have an
// unlocked package yet.
const publishWait = "10"

func (p Package) String() string {
	if p.Name == "" {
		return p.ID
	}
	return p.Name + " (" + p.ID + ")"
}

// id15 is an ID's 15-character form.
func id15(id string) string { return id[:min(15, len(id))] }

func (o *Org) installPackages(ctx context.Context, username string) error {
	if len(o.opts.Packages) > 0 && len(o.opts.PackageSetup) > 0 {
		return errBothPackages
	}
	packages := o.opts.PackageSetup
	var flags []string
	if len(packages) > 0 {
		flags = []string{"--publish-wait", publishWait, "--security-type", "AdminsOnly"}
	}
	for _, id := range o.opts.Packages {
		packages = append(packages, Package{ID: id})
	}
	if len(packages) == 0 {
		return nil
	}
	var installed []struct {
		VersionID string `json:"SubscriberPackageVersionId"`
	}
	if err := o.sf(ctx, "", &installed, "package", "installed", "list", "--target-org", username); err != nil {
		return fmt.Errorf("listing installed packages: %w", err)
	}
	have := map[string]bool{}
	for _, i := range installed {
		have[id15(i.VersionID)] = true
	}
	for i, p := range packages {
		if have[id15(p.ID)] {
			continue
		}
		which := fmt.Sprintf("package %d of %d, %s", i+1, len(packages), p)
		for _, d := range p.Before {
			if err := o.deployMetadata(ctx, username, d); err != nil {
				return fmt.Errorf("deploying %s before %s: %w", d, which, err)
			}
		}
		var res struct {
			ID     string `json:"Id"`
			Status string `json:"Status"`
		}
		args := append([]string{"package", "install", "--target-org", username, "--package", p.ID, "--wait", o.waitMinutes(), "--no-prompt"}, flags...)
		if err := o.sf(ctx, "", &res, args...); err != nil {
			return fmt.Errorf("installing %s: %w", which, err)
		}
		// sf succeeds when it stops waiting, with the package half installed.
		if res.Status != "" && res.Status != "SUCCESS" {
			return fmt.Errorf("installing %s: still %s after %s minutes (request %s); try again once the org has finished, or raise Wait", which, res.Status, o.waitMinutes(), res.ID)
		}
	}
	return nil
}

// deployMetadata deploys a directory in the metadata format from the
// factory's host.
func (o *Org) deployMetadata(ctx context.Context, user, dir string, flags ...string) error {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	def, err := filepath.Abs(o.opts.Definition)
	if err != nil {
		return err
	}
	// Next to the definition, as for creating the org.
	args := append([]string{"project", "deploy", "start", "--target-org", user, "--metadata-dir", dir, "--wait", o.waitMinutes()}, flags...)
	return o.sf(ctx, filepath.Dir(def), nil, args...)
}

var (
	errBothPackages  = errors.New("set Packages or PackageSetup, not both: the order between them would be unclear")
	packageVersionID = regexp.MustCompile(`^04t[A-Za-z0-9]{12}([A-Za-z0-9]{3})?$`)
)

// checkPackages verifies PackageSetup and the directories deployed before
// packages and before the project.
func (o *Org) checkPackages() error {
	var errs []error
	if len(o.opts.Packages) > 0 && len(o.opts.PackageSetup) > 0 {
		errs = append(errs, errBothPackages)
	}
	dir := func(what, d string) {
		if _, err := os.Stat(filepath.Join(d, "package.xml")); err != nil {
			errs = append(errs, fmt.Errorf("%s: %q isn't a directory in the metadata format: %w", what, d, err))
		}
	}
	for i, p := range o.opts.PackageSetup {
		what := fmt.Sprintf("PackageSetup, package %d of %d, %s", i+1, len(o.opts.PackageSetup), p)
		if !packageVersionID.MatchString(p.ID) {
			errs = append(errs, fmt.Errorf("%s: ID must be a package version's, 04t and 12 or 15 more characters", what))
		}
		for _, d := range p.Before {
			dir(what, d)
		}
	}
	for _, d := range o.opts.BeforeDeploy {
		dir("BeforeDeploy", d)
	}
	return errors.Join(errs...)
}
