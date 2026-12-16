package scratchorg

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Tight-Line/hinziel/env"
)

const (
	basePkg  = "04t000000000001AAA"
	mainPkg  = "04t000000000002AAA"
	extraPkg = "04t000000000003AAA"
)

// packagesFixture sets up three packages, the second with two pre-steps,
// and a destructive step before the project.
func packagesFixture(t *testing.T) *fixture {
	t.Helper()
	f := newFixture(t)
	root := t.TempDir()
	dir := func(name, file string) string {
		for _, n := range []string{"package.xml", file} {
			if err := writeFile(filepath.Join(root, name, n), "<Package/>"); err != nil {
				t.Fatal(err)
			}
		}
		return filepath.Join(root, name)
	}
	f.org.opts.Packages = nil
	f.org.opts.PackageSetup = []Package{
		{ID: basePkg, Name: "base"},
		{ID: mainPkg, Name: "main", Before: []string{dir("accounts", "objects/Account.object"), dir("deals", "objects/Opportunity.object")}},
		{ID: extraPkg},
	}
	f.org.opts.BeforeDeploy = []string{dir("shipped-rules", "destructiveChanges.xml")}
	return f
}

// fail makes something fail, "" = nothing.
func (f *fixture) fail(what string) {
	st := f.fake()
	st.Fail = what
	f.save(st)
}

func (f *fixture) wantSteps(want ...string) {
	f.t.Helper()
	if got := f.fake().Orgs[0].Steps; !slices.Equal(got, want) {
		f.t.Errorf("steps %v\nwant  %v", got, want)
	}
}

var packageSpec = env.Spec{Name: "hz-sf-pkg"}

func TestPackageSetupRunsInOrder(t *testing.T) {
	f := packagesFixture(t)
	e, err := f.org.Ensure(f.ctx, packageSpec)
	if err != nil {
		t.Fatal(err)
	}
	f.wantSteps(basePkg, "accounts", "deals", mainPkg, extraPkg)
	want := "|package install --target-org test-1@example.com --package " + basePkg + " --wait 30 --no-prompt --publish-wait 10 --security-type AdminsOnly --json"
	if got := f.calls("package install "); !strings.HasSuffix(got[0], want) {
		t.Errorf("install %s\nwant …%s", got[0], want)
	}
	pre := f.calls("project deploy start")[0]
	if cwd, args, _ := strings.Cut(pre, "|"); cwd != filepath.Dir(f.org.opts.Definition) || strings.Contains(args, "--ignore-warnings") {
		t.Errorf("pre-step %s", pre)
	}

	// Once installed, nothing is repeated.
	if _, err := f.org.Ensure(f.ctx, packageSpec); err != nil {
		t.Fatal(err)
	}
	f.wantSteps(basePkg, "accounts", "deals", mainPkg, extraPkg)

	// The step before the project, only for the first deploy.
	src := f.checkout()
	f.deploy(e, src)
	f.deploy(e, src)
	f.wantSteps(basePkg, "accounts", "deals", mainPkg, extraPkg, "shipped-rules", "project", "project")
}

func TestEnsureCarriesOnAfterAFailedPackage(t *testing.T) {
	for _, tc := range []struct {
		fail, err string
		steps     []string // up to the failure
	}{
		{"deals", "deals before package 2 of 3, main (" + mainPkg + ")", []string{basePkg, "accounts"}},
		{mainPkg, "installing package 2 of 3, main (" + mainPkg + "): sf package install --target-org: packageInstallError: Installation errors: 1) missing dependency", []string{basePkg, "accounts", "deals"}},
	} {
		f := packagesFixture(t)
		f.fail(tc.fail)
		if _, err := f.org.Ensure(f.ctx, packageSpec); err == nil || !strings.Contains(err.Error(), tc.err) {
			t.Errorf("%s: got %v\nwant %q", tc.fail, err, tc.err)
		}
		f.wantSteps(tc.steps...)
		f.fail("")
		if _, err := f.org.Ensure(f.ctx, packageSpec); err != nil {
			t.Fatal(err)
		}
		// The pre-steps again, the first package not.
		f.wantSteps(append(tc.steps, "accounts", "deals", mainPkg, extraPkg)...)
		if n := len(f.fake().Orgs); n != 1 {
			t.Errorf("%d orgs", n)
		}
	}
}

func TestEnsureFailsWhileAPackageIsStillInstalling(t *testing.T) {
	f := packagesFixture(t)
	f.save(&fakeState{Slow: mainPkg})
	_, err := f.org.Ensure(f.ctx, packageSpec)
	if err == nil || !strings.Contains(err.Error(), "package 2 of 3, main") || !strings.Contains(err.Error(), "still IN_PROGRESS after 30 minutes (request 0Hf") {
		t.Errorf("got %v", err)
	}
	if n := len(f.calls("package install ")); n != 2 {
		t.Errorf("%d installs: the third package may need the second", n)
	}
}

func TestBeforeDeployRepeatsUntilADeploySucceeds(t *testing.T) {
	f := packagesFixture(t)
	f.org.opts.PackageSetup = nil
	e, err := f.org.Ensure(f.ctx, packageSpec)
	if err != nil {
		t.Fatal(err)
	}
	src := f.checkout()
	f.fail("shipped-rules")
	if _, err := f.org.Deploy(f.ctx, e, src); err == nil || !strings.Contains(err.Error(), "step 1 of 1") || !strings.Contains(err.Error(), "shipped-rules") {
		t.Errorf("got %v", err)
	}
	f.fail("project")
	if _, err := f.org.Deploy(f.ctx, e, src); err == nil {
		t.Error("the project must fail")
	}
	f.fail("")
	f.deploy(e, src)
	f.wantSteps("shipped-rules", "shipped-rules", "project")
	if e.State[stateBefore] != "done" {
		t.Errorf("state %v", e.State)
	}
}

// A factory with only Packages runs what it always did.
func TestPackagesAloneIsUnchanged(t *testing.T) {
	f := newFixture(t)
	f.org.opts.Packages = []string{basePkg, mainPkg}
	e, err := f.org.Ensure(f.ctx, packageSpec)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range f.calls("package install ") {
		_, args, _ := strings.Cut(c, "|")
		got = append(got, args)
	}
	want := []string{
		"package install --target-org test-1@example.com --package " + basePkg + " --wait 30 --no-prompt --json",
		"package install --target-org test-1@example.com --package " + mainPkg + " --wait 30 --no-prompt --json",
	}
	if !slices.Equal(got, want) {
		t.Errorf("installs %q\nwant %q", got, want)
	}
	dep := f.deploy(e, f.checkout())
	if n := len(f.calls("project deploy start")); n != 1 {
		t.Errorf("%d deploys, want the project's only", n)
	}
	if _, ok := dep.State[stateBefore]; ok {
		t.Errorf("state %v", dep.State)
	}
}

func TestCheckPackages(t *testing.T) {
	f := packagesFixture(t)
	if err := f.org.Check(f.ctx); err != nil {
		t.Fatal(err)
	}
	f.org.opts.Packages = []string{basePkg}
	f.org.opts.PackageSetup[0].ID = "033000000000001AAA"
	f.org.opts.PackageSetup[2].Before = []string{"gone"}
	os.Remove(filepath.Join(f.org.opts.BeforeDeploy[0], "package.xml"))
	err := f.org.Check(f.ctx)
	for _, want := range []string{"not both", "package 1 of 3, base (033000000000001AAA): ID must be", "package 3 of 3, " + extraPkg + `: "gone"`, "BeforeDeploy: "} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("check must say %q: %v", want, err)
		}
	}
	if _, err := f.org.Ensure(f.ctx, packageSpec); err == nil || !strings.Contains(err.Error(), "not both") {
		t.Errorf("Ensure with both: %v", err)
	}
}
