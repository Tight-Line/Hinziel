package scratchorg

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Tight-Line/hinziel/deploy"
	"github.com/Tight-Line/hinziel/env"
)

// snapshotFixture is a project whose snapshot every new org starts from.
func snapshotFixture(t *testing.T) (*fixture, *env.Environment, *deploy.Source, *bytes.Buffer) {
	t.Helper()
	files := map[string]string{warehouse: profileSource}
	for name, text := range shopFiles {
		if name != warehouse {
			files[name] = text
		}
	}
	f, e, src, log := preparedFixture(t, files, shopOptions())
	f.org.opts.Setup, f.org.opts.PostDeploy = nil, nil
	f.define(`{"snapshot":"base"}`)
	got, err := f.org.Fingerprint(src.Workdir)
	if err != nil {
		t.Fatal(err)
	}
	f.org.opts.SnapshotProject = got
	f.setProfile(e.State[StateUsername], "Warehouse", profileDeployed)
	return f, e, src, log
}

func (f *fixture) define(def string) {
	if err := os.WriteFile(f.org.opts.Definition, []byte(def), 0o644); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) projectDeploys() int { return len(f.calls("project deploy start")) }

func TestDeploySkipsWhatTheSnapshotHas(t *testing.T) {
	f, e, src, log := snapshotFixture(t)
	dir := filepath.Join(src.Workdir, "sf", defaultDir)
	dep := f.deploy(e, src)
	if n := f.projectDeploys(); n != 0 {
		t.Errorf("%d deploys of a project the snapshot has", n)
	}
	if dep.Info["skipped"] == "" || dep.Commit != src.Commit || !strings.Contains(log.String(), "nothing to deploy") {
		t.Errorf("deployment %+v, log %s", dep, log)
	}
	if got := f.fake().Orgs[0].PermSets; len(got) != 2 {
		t.Errorf("permission sets %v", got)
	}

	// A change made in the org comes back.
	f.changeProfile(e, strings.Replace(profileDeployed, permission("RunReports", "true"), permission("RunReports", "false"), 1), profileDeployed)
	if got, want := f.retrieveProfile(e, dir), strings.Replace(profileSource, permission("RunReports", "true"), permission("RunReports", "false"), 1); got != want {
		t.Errorf("retrieved:\n%s\nwant:\n%s", got, want)
	}

	// The org is no longer new: the same project again is deployed, because
	// the org may have been changed in between.
	if err := os.WriteFile(filepath.Join(dir, warehouse), []byte(profileSource), 0o644); err != nil {
		t.Fatal(err)
	}
	f.deploy(e, src)
	if n := f.projectDeploys(); n != 2 { // the project and the admin's access
		t.Errorf("%d deploys the second time, want 2", n)
	}
}

// Salesforce adds content of its own to a new org while the profiles are
// read. That isn't a change to them.
func TestProfilesAreRecordedWhileSalesforceAddsItsOwn(t *testing.T) {
	f, e, src, log := snapshotFixture(t)
	st := f.fake()
	st.Orgs[0].AddsItsOwn = true
	f.save(st)
	f.deploy(e, src)
	if f.fake().Orgs[0].OwnRevision == 0 {
		t.Fatal("nothing was added")
	}
	if _, err := readProfileRecord(e.ID, e.State[stateRevision]); err != nil || strings.Contains(log.String(), "wasn't recorded") {
		t.Errorf("not recorded: %v, log %s", err, log)
	}
}

func TestDeployReadsASnapshotsProfilesOnce(t *testing.T) {
	f, e, src, _ := snapshotFixture(t)
	f.deploy(e, src)
	fetches := func() int { return len(f.calls("project retrieve start")) }
	if n := fetches(); n != 1 {
		t.Fatalf("%d retrieves, want 1", n)
	}
	if err := f.org.Destroy(f.ctx, e); err != nil {
		t.Fatal(err)
	}

	next := func() *env.Environment {
		e, err := f.org.Ensure(f.ctx, env.Spec{Name: "hz-sf-t-2"})
		if err != nil {
			t.Fatal(err)
		}
		f.setProfile(e.State[StateUsername], "Warehouse", profileDeployed)
		return e
	}
	e2 := next()
	f.deploy(e2, src)
	if n := fetches(); n != 1 {
		t.Errorf("%d retrieves after a second org, want still 1", n)
	}
	r, err := readProfileRecord(e2.ID, e2.State[stateRevision])
	if err != nil || r.Profiles["Warehouse"] != profileDeployed {
		t.Errorf("the second org's record: %+v, %v", r, err)
	}
	if err := f.org.Destroy(f.ctx, e2); err != nil {
		t.Fatal(err)
	}

	// Setup could change the profiles.
	f.org.opts.Setup = []string{"true"}
	f.deploy(next(), src)
	if n := fetches(); n != 2 {
		t.Errorf("%d retrieves with Setup, want one more", n)
	}
}

func TestDeployDeploysWhatTheSnapshotLacks(t *testing.T) {
	for name, change := range map[string]func(*fixture, *env.Environment, *deploy.Source){
		"changed project": func(_ *fixture, _ *env.Environment, src *deploy.Source) {
			writeProject(t, filepath.Join(src.Workdir, "sf"), map[string]string{"classes/New.cls": "class New {}", "classes/New.cls-meta.xml": meta("ApexClass", "<status>Active</status>")})
		},
		"changed admin access": func(_ *fixture, _ *env.Environment, src *deploy.Source) {
			writeProject(t, filepath.Join(src.Workdir, "sf"), map[string]string{"profiles/Admin.profile-meta.xml": meta("Profile", "<custom>false</custom>")})
		},
		"BeforeDeploy": func(f *fixture, _ *env.Environment, _ *deploy.Source) {
			d := t.TempDir()
			os.WriteFile(filepath.Join(d, "package.xml"), []byte("<Package/>"), 0o644)
			f.org.opts.BeforeDeploy = []string{d}
		},
		"no snapshot in the definition": func(f *fixture, _ *env.Environment, _ *deploy.Source) { f.define(`{"edition":"Developer"}`) },
		"an org that was there already": func(f *fixture, e *env.Environment, _ *deploy.Source) {
			again, err := f.org.Ensure(f.ctx, env.Spec{Name: e.Name})
			if err != nil {
				t.Fatal(err)
			}
			e.State = again.State
		},
	} {
		t.Run(name, func(t *testing.T) {
			f, e, src, _ := snapshotFixture(t)
			change(f, e, src)
			dep := f.deploy(e, src)
			if f.fake().Orgs[0].Deploys != 1 || dep.Info["skipped"] != "" {
				t.Errorf("not deployed: %+v", dep)
			}
		})
	}
}

func TestFingerprintWithoutPrepare(t *testing.T) {
	f := newFixture(t)
	src := f.checkout()
	print := func() string {
		got, err := f.org.Fingerprint(src.Workdir)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	before := print()
	if again := print(); again != before {
		t.Errorf("%s, then %s", before, again)
	}
	writeProject(t, filepath.Join(src.Workdir, "sf"), map[string]string{"classes/New.cls": "class New {}"})
	if print() == before {
		t.Error("a new file doesn't change the fingerprint")
	}
}

func TestCheckSnapshot(t *testing.T) {
	f := newFixture(t)
	f.org.opts.SnapshotProject = "0123456789abcdef"
	if err := f.org.Check(f.ctx); err == nil || !strings.Contains(err.Error(), "names no snapshot") {
		t.Errorf("got %v", err)
	}
	f.define(`{"snapshot":"base"}`)
	if err := f.org.Check(f.ctx); err != nil {
		t.Error(err)
	}
}
