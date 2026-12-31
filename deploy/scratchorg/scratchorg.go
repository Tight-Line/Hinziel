// Package scratchorg gives every environment its own Salesforce scratch org,
// deploys a Salesforce DX project to it, and retrieves what was changed in
// the org by hand (clicks in Setup) back into the working tree. One Org is
// the env.Provisioner, the deploy.Deployer and the deploy.Retriever.
//
// Everything goes through the sf CLI on the factory's host. Orgs are created
// from the team's own scratch org definition, and each one's Dev Hub record
// (ScratchOrgInfo) carries "hinziel:<environment name>" as its description,
// so Ensure finds an org again from any run, and Destroy and List never touch
// an org Hinziel didn't create. On the host, the org's sf alias is the
// environment's name, and its URL is the environment's "org" endpoint.
//
// Deploy deploys the project's package directories, assigns the permission
// sets, runs Setup once per org (loading data isn't safe to repeat) and then
// PostDeploy. It then remembers the org's latest source tracking revision.
// Retrieve brings back only the changes made after it, using sf's own source
// tracking in the checkout, so what a deploy itself touched (such as the
// Admin profile) doesn't come back as a change. The repository's .forceignore
// applies, and .sf/ must be git-ignored, as the Salesforce DX template does.
// A component deleted in the org after the deploy is deleted from the working
// tree.
//
// Packages go in before any of that, in Ensure: see Package. An org with many
// takes longer than the engine's default of 15 minutes for
// provision_environment, so raise it in Factory.Timeouts.
//
// Retrieve sees only what Salesforce tracks. Not every change is: turning a
// Case setting on in the org left no tracking record, so it doesn't come
// back, and nothing says so. Settings that matter belong in the scratch org
// definition or the source.
//
// A definition that names a Salesforce snapshot gives orgs that start with
// the packages and the project already in them. Ensure skips the packages it
// finds; with Options.SnapshotProject, Deploy skips the project too. See
// snapshot.go.
//
// With Options.Prepare, Deploy deploys a fresh copy of the project without
// what a scratch org can't take. The copy has no source tracking history, so
// nothing in it conflicts, and nothing is ever retrieved into it. Setup and
// PostDeploy still run in the checkout. Retrieve works in the checkout as
// always, then puts back what the copy had left out: a file left out whole
// stays as it was, and a changed file gets the org's changes without losing
// what was taken out of it. If the org changed the very element the copy had
// changed, Retrieve fails and names the file.
//
// An org returns a profile differently from how it was deployed, so for
// profiles Deploy also records how the org returns them
// ($XDG_STATE_HOME/hinziel/scratchorg on the factory's host), and Retrieve
// brings back only what differs from that. Without the record (another host,
// or the recording failed) it brings back only access to components created
// in the org, and the log says so. See profiles.go.
//
// # Credentials
//
//   - A Dev Hub logged in on the factory's host under the alias given as
//     DevHub. Turn Dev Hub on in the org that will own the scratch orgs
//     (Setup → Dev Hub), then log in: on a host without a browser with
//     `sf org login jwt --username <user> --jwt-key-file <key>
//     --client-id <consumer key> --alias <DevHub>`, using a connected app
//     with a certificate (Setup → App Manager → New Connected App: "Use
//     digital signatures", OAuth scopes "api" and "refresh_token", and the
//     user pre-authorised through a profile or permission set); on a
//     developer's machine `sf org login web --alias <DevHub>` is enough.
//     The least access that works is a user with the "Salesforce DX" or
//     "Dev Hub" permission set licence and object access to
//     ScratchOrgInfo and ActiveScratchOrg (create, read, edit, delete).
//   - Without a Dev Hub logged in (a fresh host, or a login that expired),
//     Ensure asks for one through the run's ticket: a login link, and the
//     address the browser ends on as the answer, from which it logs sf in
//     as DevHub. That needs no connected app in the org; see login.go.
//   - The Dev Hub's limits decide how many environments can exist: a free
//     Developer Edition allows 3 active scratch orgs and 6 new ones a day.
//   - Scratch orgs are logged in on the host when they're created, so they
//     need nothing else.
package scratchorg

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Tight-Line/hinziel/core"
	"github.com/Tight-Line/hinziel/deploy"
	"github.com/Tight-Line/hinziel/env"
)

// Options configure the scratch orgs and the deploy.
type Options struct {
	// DevHub is the sf alias or username of the Dev Hub, logged in on the
	// factory's host.
	DevHub string
	// Definition is the scratch org definition file on the factory's host,
	// usually the project's config/project-scratch-def.json.
	Definition string
	// SnapshotProject is for a Definition that names a snapshot: the
	// fingerprint (Org.Fingerprint) of the project the snapshot's org had.
	// Deploy skips deploying that same project to a new org, which has it
	// already; a changed project, or an org deployed to before, gets a full
	// deploy as always. Change it only together with the snapshot: a wrong
	// value leaves an org without what's missing in its snapshot.
	// "" = always deploy.
	SnapshotProject string
	// DurationDays is how long an org lives before Salesforce deletes it,
	// 1 to 30; 0 = 7. A run that finds its org expired gets a new one.
	DurationDays int
	// Packages are package version IDs (04t…) Ensure installs, in order,
	// before anything is deployed. When a package needs something in the org
	// before it installs, use PackageSetup instead.
	Packages []string
	// PackageSetup is Packages with a name and a pre-step for each. Set one
	// of the two.
	PackageSetup []Package
	// BeforeDeploy are directories in the metadata format (a package.xml,
	// perhaps a destructiveChanges.xml) that Deploy deploys in order before
	// the project, until a deploy of the project has succeeded in the org:
	// deleting what every new org ships with and the project collides with,
	// say. They must be safe to repeat; deleting what's already gone is.
	// Like Definition, they're on the factory's host.
	BeforeDeploy []string
	// Dir is the directory in the repository holding sfdx-project.json;
	// "" = the root.
	Dir string
	// Prepare deploys a copy of the project without what a scratch org
	// can't take, for metadata retrieved in full from a real org; nil
	// deploys the project as it is. See PrepareOptions.
	Prepare *PrepareOptions
	// PermissionSets are assigned to the org's admin after every deploy.
	PermissionSets []string
	// Setup are shell commands run once per org, after its first deploy, in
	// Dir, with SF_TARGET_ORG set to the org: loading data, say
	// "sf data import tree --plan data/plan.json".
	Setup []string
	// PostDeploy are shell commands run after every deploy, like Setup.
	// They must be safe to repeat.
	PostDeploy []string
	// SF is the sf command; nil = {"sf"}.
	SF []string
	// Wait bounds creating an org, installing a package and deploying;
	// 0 = 30 minutes.
	Wait time.Duration
	// LoginURL is where the Dev Hub's users log in, for the login Ensure
	// asks a human for when the Dev Hub isn't logged in (see Credentials);
	// "" = https://login.salesforce.com.
	LoginURL string
	// LoginNote starts that request on the ticket: who should log in, say
	// "@ana, this one is for you", when the ticket's readers can't.
	LoginNote string
}

// Keys in Environment.State.
const (
	StateUsername    = "scratchorg.username"
	StateInstanceURL = "scratchorg.instance_url"
	stateBefore      = "scratchorg.before_deploy" // "done" once BeforeDeploy was deployed
	stateSetup       = "scratchorg.setup"         // "done" once Setup ran
	stateNew         = "scratchorg.new"           // "yes" until the first deploy
	stateRevision    = "scratchorg.revision"      // source tracking revision after the last deploy, or of the new org
)

// descPrefix marks the Dev Hub records of the orgs this package creates.
const descPrefix = "hinziel:"

// Org is a scratch org provisioner, deployer and retriever.
type Org struct {
	opts Options
}

var (
	_ env.Provisioner  = (*Org)(nil)
	_ env.Lister       = (*Org)(nil)
	_ env.Opener       = (*Org)(nil)
	_ deploy.Deployer  = (*Org)(nil)
	_ deploy.Retriever = (*Org)(nil)
	_ core.Checker     = (*Org)(nil)
)

// New returns a scratch org component.
func New(opts Options) *Org {
	return &Org{opts: opts}
}

// scratchOrgInfo is a Dev Hub's record of one scratch org.
type scratchOrgInfo struct {
	ID             string `json:"Id"`
	ScratchOrg     string `json:"ScratchOrg"` // the org's 15-character ID
	SignupUsername string `json:"SignupUsername"`
	Description    string `json:"Description"`
}

func (i *scratchOrgInfo) envName() string { return strings.TrimPrefix(i.Description, descPrefix) }

// active returns the Dev Hub's active orgs that this package created.
// Description can't be filtered in SOQL, so the filtering is done here.
func (o *Org) active(ctx context.Context) ([]scratchOrgInfo, error) {
	var res struct {
		Records []scratchOrgInfo `json:"records"`
	}
	q := "SELECT Id, ScratchOrg, SignupUsername, Description FROM ScratchOrgInfo WHERE Status = 'Active' ORDER BY CreatedDate DESC"
	if err := o.sf(ctx, "", &res, "data", "query", "--target-org", o.opts.DevHub, "--query", q); err != nil {
		return nil, fmt.Errorf("listing scratch orgs in Dev Hub %s: %w", o.opts.DevHub, err)
	}
	var out []scratchOrgInfo
	for _, r := range res.Records {
		if strings.HasPrefix(r.Description, descPrefix) {
			out = append(out, r)
		}
	}
	return out, nil
}

func (o *Org) find(ctx context.Context, name string) (*scratchOrgInfo, error) {
	infos, err := o.active(ctx)
	if err != nil {
		return nil, err
	}
	for i := range infos {
		if infos[i].envName() == name {
			return &infos[i], nil
		}
	}
	return nil, nil
}

// Ensure returns the active scratch org of the environment, or creates one,
// then installs the packages it doesn't have yet, each after its pre-step.
// After a failure partway, calling it again carries on with the first package
// that isn't installed. When the Dev Hub isn't logged in, it asks a human for a login first (core.NeedsInputError).
func (o *Org) Ensure(ctx context.Context, spec env.Spec) (*env.Environment, error) {
	info, err := o.find(ctx, spec.Name)
	if needsLogin(err) {
		if err = o.devHubLogin(ctx, err); err == nil {
			info, err = o.find(ctx, spec.Name)
		}
	}
	if err != nil {
		return nil, err
	}
	state := map[string]string{}
	if info == nil {
		state[stateNew] = "yes"
		createErr := o.create(ctx, spec.Name)
		if info, err = o.find(ctx, spec.Name); createErr != nil && (err != nil || info == nil) {
			return nil, createErr
		} else if err != nil {
			return nil, err
		}
		if createErr != nil {
			if err := o.resume(ctx, info, 5); err != nil {
				return nil, fmt.Errorf("%w; resuming: %v", createErr, err)
			}
		}
		if info == nil {
			return nil, fmt.Errorf("scratch org for %s was created, but Dev Hub %s doesn't list it as active", spec.Name, o.opts.DevHub)
		}
	}
	var org struct {
		InstanceURL string `json:"instanceUrl"`
	}
	display := func() error {
		return o.sf(ctx, "", &org, "org", "display", "--target-org", info.SignupUsername)
	}
	err = display()
	if err != nil && state[stateNew] == "" && o.resume(ctx, info, 1) == nil {
		// Its creation was cut short on this host, so nothing was deployed.
		state[stateNew] = "yes"
		err = display()
	}
	if err != nil {
		return nil, fmt.Errorf("scratch org %s (%s) exists, but isn't logged in on this host; destroy the environment to start over: %w", spec.Name, info.SignupUsername, err)
	}
	if err := o.installPackages(ctx, info.SignupUsername); err != nil {
		return nil, err
	}
	if state[stateNew] == "yes" {
		// Where Retrieve starts until a deploy succeeds. Without it, a refused
		// first deploy would make it bring back all that the org came with,
		// which takes many minutes. If this fails, Retrieve does nothing.
		if rev, err := o.revision(ctx, info.SignupUsername); err == nil {
			state[stateRevision] = rev
		}
	}
	state[StateUsername], state[StateInstanceURL] = info.SignupUsername, org.InstanceURL
	return &env.Environment{
		Name:      spec.Name,
		Provider:  "scratchorg",
		ID:        info.ScratchOrg,
		Endpoints: map[string]string{"org": org.InstanceURL},
		State:     state,
	}, nil
}

// OpenURL returns a link that opens the org logged in as its admin user, the
// one the permission sets were assigned to: sf org open --url-only, so it
// carries a live session.
func (o *Org) OpenURL(ctx context.Context, e *env.Environment) (string, error) {
	user := e.State[StateUsername]
	if user == "" {
		return "", fmt.Errorf("environment %s has no scratch org user", e.Name)
	}
	var res struct {
		URL string `json:"url"`
	}
	if err := o.sf(ctx, "", &res, "org", "open", "--url-only", "--target-org", user); err != nil {
		return "", err
	}
	if res.URL == "" {
		return "", fmt.Errorf("sf org open gave no link for %s", user)
	}
	return res.URL, nil
}

func (o *Org) create(ctx context.Context, name string) error {
	def, err := filepath.Abs(o.opts.Definition)
	if err != nil {
		return err
	}
	days := o.opts.DurationDays
	if days == 0 {
		days = 7
	}
	// Run next to the definition, so sf finds the project it belongs to.
	err = o.sf(ctx, filepath.Dir(def), nil, "org", "create", "scratch",
		"--target-dev-hub", o.opts.DevHub, "--definition-file", def,
		"--duration-days", strconv.Itoa(days), "--alias", name,
		"--description", descPrefix+name, "--wait", o.waitMinutes())
	if err != nil {
		return fmt.Errorf("creating scratch org %s: %w", name, err)
	}
	return nil
}

// resumePause is between two tries to resume. A variable for the tests.
var resumePause = 30 * time.Second

// resume finishes an org creation that sf gave up on although the org is
// active: sf can fail to log in to an org whose address Salesforce is still
// setting up. It works only on the host that started the creation.
func (o *Org) resume(ctx context.Context, info *scratchOrgInfo, tries int) error {
	for i := 1; ; i++ {
		err := o.sf(ctx, "", nil, "org", "resume", "scratch", "--job-id", info.ID, "--wait", o.waitMinutes())
		if err == nil || i >= tries {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(resumePause):
		}
	}
}

// Destroy deletes the environment's scratch org through the Dev Hub, which
// works whether or not the org is logged in on this host, then forgets its
// login.
func (o *Org) Destroy(ctx context.Context, e *env.Environment) error {
	infos, err := o.active(ctx)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(infos, func(i scratchOrgInfo) bool {
		return (e.ID != "" && sameID(i.ScratchOrg, e.ID)) || i.envName() == e.Name
	})
	if i < 0 {
		return forgetProfiles(e.ID)
	}
	info := infos[i]
	var res struct {
		Records []struct {
			ID string `json:"Id"`
		} `json:"records"`
	}
	q := "SELECT Id FROM ActiveScratchOrg WHERE ScratchOrg = '" + info.ScratchOrg + "'"
	if err := o.sf(ctx, "", &res, "data", "query", "--target-org", o.opts.DevHub, "--query", q); err != nil {
		return fmt.Errorf("finding scratch org %s in Dev Hub %s: %w", e.Name, o.opts.DevHub, err)
	}
	for _, r := range res.Records {
		if err := o.sf(ctx, "", nil, "data", "delete", "record", "--target-org", o.opts.DevHub, "--sobject", "ActiveScratchOrg", "--record-id", r.ID); err != nil {
			return fmt.Errorf("deleting scratch org %s: %w", e.Name, err)
		}
	}
	// The org is gone; its local login only clutters `sf org list`.
	_ = o.sf(ctx, "", nil, "org", "logout", "--target-org", info.SignupUsername, "--no-prompt")
	return forgetProfiles(info.ScratchOrg)
}

// List returns every active scratch org this package created in the Dev Hub.
func (o *Org) List(ctx context.Context) ([]env.Environment, error) {
	infos, err := o.active(ctx)
	if err != nil {
		return nil, err
	}
	var out []env.Environment
	for _, i := range infos {
		out = append(out, env.Environment{Name: i.envName(), Provider: "scratchorg", ID: i.ScratchOrg, State: map[string]string{StateUsername: i.SignupUsername}})
	}
	return out, nil
}

// Deploy deploys BeforeDeploy if that hasn't been done in this org yet, then
// the project's package directories, assigns the permission sets, runs Setup
// if it hasn't run in this org yet, then PostDeploy, and
// remembers the org's source tracking revision for Retrieve.
func (o *Org) Deploy(ctx context.Context, e *env.Environment, src *deploy.Source) (*deploy.Deployment, error) {
	user := e.State[StateUsername]
	if user == "" {
		return nil, fmt.Errorf("environment %s has no scratch org username; was it provisioned by scratchorg?", e.Name)
	}
	dir := filepath.Join(src.Workdir, o.opts.Dir)
	pkgDirs, err := packageDirs(dir)
	if err != nil {
		return nil, err
	}
	info := map[string]string{"username": user, "org_id": e.ID}
	from, adminAccess := dir, false
	var pre *prepared
	if o.opts.Prepare != nil {
		if pre, err = o.prepare(e.Name, dir); err != nil {
			return nil, fmt.Errorf("preparing the project: %w", err)
		}
		defer pre.remove()
		from, adminAccess, info["prepared"] = pre.dir, pre.adminAccess, pre.totals
	}
	skip, err := o.inSnapshot(e.State[stateNew] == "yes", from)
	if err != nil {
		return nil, err
	}
	shared := ""
	if skip {
		info["skipped"] = "the snapshot already has this project"
		shared = o.sharedProfilesID()
	} else if err := o.deployProject(ctx, e, user, from, pkgDirs); err != nil {
		return nil, err
	}
	if adminAccess {
		if err := o.sf(ctx, from, nil, "project", "deploy", "start", "--target-org", user, "--metadata-dir", adminAccessDir, "--wait", o.waitMinutes()); err != nil {
			return nil, fmt.Errorf("giving the admin of %s its record types, custom fields, apps and tabs: %w", e.Name, err)
		}
	}
	if err := o.assignPermissionSets(ctx, user); err != nil {
		return nil, err
	}
	state := map[string]string{stateNew: ""}
	if len(o.opts.BeforeDeploy) > 0 {
		state[stateBefore] = "done"
	}
	if e.State[stateSetup] != "done" {
		if err := o.shell(ctx, dir, user, o.opts.Setup); err != nil {
			return nil, fmt.Errorf("setup: %w", err)
		}
		state[stateSetup] = "done"
	}
	if err := o.shell(ctx, dir, user, o.opts.PostDeploy); err != nil {
		return nil, fmt.Errorf("post-deploy: %w", err)
	}
	rev, err := o.revision(ctx, user)
	if err != nil {
		return nil, err
	}
	state[stateRevision] = rev
	if pre != nil {
		o.recordProfiles(ctx, e.ID, shared, user, rev, pre.plan)
	}
	return &deploy.Deployment{
		URL:    e.State[StateInstanceURL],
		Commit: src.Commit,
		At:     time.Now(),
		Info:   info,
		State:  state,
	}, nil
}

// deployProject deploys BeforeDeploy if that's still to be done, and the
// project in from.
func (o *Org) deployProject(ctx context.Context, e *env.Environment, user, from string, pkgDirs []string) error {
	if e.State[stateBefore] != "done" {
		for i, d := range o.opts.BeforeDeploy {
			// Deleting what's already gone is a warning, which sf fails a
			// deploy for unless told not to.
			if err := o.deployMetadata(ctx, user, d, "--ignore-warnings"); err != nil {
				return fmt.Errorf("before the deploy to %s, step %d of %d, %s: %w", e.Name, i+1, len(o.opts.BeforeDeploy), d, err)
			}
		}
	}
	args := []string{"project", "deploy", "start", "--target-org", user, "--ignore-conflicts", "--wait", o.waitMinutes()}
	for _, d := range pkgDirs {
		args = append(args, "--source-dir", d)
	}
	if err := o.sf(ctx, from, nil, args...); err != nil {
		return fmt.Errorf("deploying to %s: %w", e.Name, err)
	}
	return nil
}

// prepared is a copy of the project made for one deploy.
type prepared struct {
	plan        *plan
	dir         string
	adminAccess bool
	totals      string
	remove      func()
}

// reportFile marks a copy kept in Prepare.Dir, so nothing else is deleted.
const reportFile = "report.txt"

// prepare makes the copy Deploy deploys from, and logs what's different.
func (o *Org) prepare(name, dir string) (*prepared, error) {
	opts := o.opts.Prepare
	p, err := newPlan(dir, *opts)
	if err != nil {
		return nil, err
	}
	out := &prepared{plan: p, totals: p.report.totals(), remove: func() {}}
	if opts.Dir == "" {
		if out.dir, err = os.MkdirTemp("", "hinziel-prepare-*"); err != nil {
			return nil, err
		}
		out.remove = func() { os.RemoveAll(out.dir) }
	} else {
		if !filepath.IsLocal(name) || name == "." {
			return nil, fmt.Errorf("environment name %q can't name a directory in Prepare.Dir", name)
		}
		if out.dir, err = filepath.Abs(filepath.Join(opts.Dir, name)); err != nil {
			return nil, err
		}
		if _, err := os.Stat(out.dir); err == nil {
			if _, err := os.Stat(filepath.Join(out.dir, reportFile)); err != nil {
				return nil, fmt.Errorf("%s isn't a prepared copy (it has no %s); delete it or change Prepare.Dir", out.dir, reportFile)
			}
			if err := os.RemoveAll(out.dir); err != nil {
				return nil, err
			}
		}
	}
	if err = p.write(out.dir); err == nil {
		out.adminAccess, err = p.writeAdminAccess(out.dir)
	}
	if err == nil && opts.Dir != "" {
		err = os.WriteFile(filepath.Join(out.dir, reportFile), []byte(p.report.String()), 0o644)
	}
	if err != nil {
		os.RemoveAll(out.dir)
		return nil, err
	}
	opts.log(p.report.Summary())
	return out, nil
}

// packageDirs reads the package directories from sfdx-project.json.
func packageDirs(dir string) ([]string, error) {
	data, err := os.ReadFile(filepath.Join(dir, "sfdx-project.json"))
	if err != nil {
		return nil, fmt.Errorf("not a Salesforce DX project: %w", err)
	}
	var p struct {
		PackageDirectories []struct {
			Path string `json:"path"`
		} `json:"packageDirectories"`
	}
	if err := json.Unmarshal(data, &p); err != nil {
		return nil, fmt.Errorf("sfdx-project.json: %w", err)
	}
	var out []string
	for _, d := range p.PackageDirectories {
		out = append(out, d.Path)
	}
	if len(out) == 0 {
		return nil, errors.New("sfdx-project.json has no packageDirectories")
	}
	return out, nil
}

// assignPermissionSets assigns them all; one that's already assigned isn't
// an error, so it's safe after every deploy.
func (o *Org) assignPermissionSets(ctx context.Context, user string) error {
	if len(o.opts.PermissionSets) == 0 {
		return nil
	}
	args := []string{"org", "assign", "permset", "--target-org", user}
	for _, p := range o.opts.PermissionSets {
		args = append(args, "--name", p)
	}
	var res struct {
		Failures []struct {
			Message string `json:"message"`
		} `json:"failures"`
	}
	err := o.sf(ctx, "", &res, args...)
	var msgs []string
	for _, f := range res.Failures {
		if !strings.Contains(f.Message, "Duplicate PermissionSetAssignment") {
			msgs = append(msgs, f.Message)
		}
	}
	if len(msgs) > 0 {
		return fmt.Errorf("assigning permission sets: %s", strings.Join(msgs, "; "))
	}
	if err != nil && len(res.Failures) == 0 {
		return fmt.Errorf("assigning permission sets: %w", err)
	}
	return nil
}

// revision is the org's latest source tracking revision, or the latest of
// these metadata types.
func (o *Org) revision(ctx context.Context, user string, types ...string) (string, error) {
	query := "SELECT MAX(RevisionCounter) m FROM SourceMember"
	if len(types) > 0 {
		query += " WHERE MemberType IN ('" + strings.Join(types, "','") + "')"
	}
	var res struct {
		Records []struct {
			Max *float64 `json:"m"`
		} `json:"records"`
	}
	if err := o.sf(ctx, "", &res, "data", "query", "--target-org", user, "--use-tooling-api", "--query", query); err != nil {
		return "", fmt.Errorf("reading the source tracking revision: %w", err)
	}
	if len(res.Records) == 0 || res.Records[0].Max == nil {
		return "0", nil
	}
	return strconv.FormatInt(int64(*res.Records[0].Max), 10), nil
}

// Retrieve brings the changes made in the org since the last deploy into
// workdir: sf's source tracking there is reset to the revision Deploy
// remembered (before the first one, the new org's), then a tracked retrieve fetches what changed after it. With
// Options.Prepare, what the deploy had left out is then put back.
func (o *Org) Retrieve(ctx context.Context, e *env.Environment, workdir string) error {
	user := e.State[StateUsername]
	if user == "" {
		return fmt.Errorf("environment %s has no scratch org username; was it provisioned by scratchorg?", e.Name)
	}
	rev := e.State[stateRevision]
	if rev == "" {
		if e.State[stateNew] == "yes" {
			return nil // nothing was deployed, and there's no telling what changed since
		}
		rev = "0"
	}
	dir := filepath.Join(workdir, o.opts.Dir)
	var p *plan
	if o.opts.Prepare != nil {
		// Read before sf writes over it.
		var err error
		if p, err = newPlan(dir, *o.opts.Prepare); err != nil {
			return fmt.Errorf("working out what the deploy left out: %w", err)
		}
	}
	if err := o.sf(ctx, dir, nil, "project", "reset", "tracking", "--target-org", user, "--revision", rev, "--no-prompt"); err != nil {
		return fmt.Errorf("resetting source tracking: %w", err)
	}
	err := o.sf(ctx, dir, nil, "project", "retrieve", "start", "--target-org", user, "--ignore-conflicts", "--wait", o.waitMinutes())
	if err != nil {
		err = fmt.Errorf("retrieving from %s: %w", e.Name, err)
	}
	if p != nil { // also after a failed retrieve, which may have written some files
		profiles, notes, restoreErr := p.restore()
		failed := errors.Join(err, restoreErr)
		if failed == nil && len(profiles) > 0 {
			var n []string
			n, failed = o.mergeProfiles(ctx, e.ID, user, rev, p, profiles)
			notes = append(notes, n...)
		}
		for _, n := range notes {
			o.opts.Prepare.log("retrieve: " + n + "\n")
		}
		err = failed
	}
	return err
}

// Check verifies the options, that the definition file is readable, and
// that the Dev Hub is logged in and has Dev Hub turned on.
func (o *Org) Check(ctx context.Context) error {
	tools := []string{o.sfCommand()[0]}
	if len(o.opts.Setup)+len(o.opts.PostDeploy) > 0 {
		tools = append(tools, "sh")
	}
	errs := []error{core.NeedTools(tools...)}
	if err := core.NeedSettings(map[string]string{"DevHub": o.opts.DevHub, "Definition": o.opts.Definition}); err != nil {
		return errors.Join(append(errs, err)...)
	}
	if d := o.opts.DurationDays; d < 0 || d > 30 {
		errs = append(errs, fmt.Errorf("DurationDays is %d; it must be 1 to 30 (0 = 7)", d))
	}
	if o.opts.Prepare != nil {
		errs = append(errs, o.opts.Prepare.check())
	}
	errs = append(errs, o.checkPackages(), o.checkSnapshot())
	if _, err := os.ReadFile(o.opts.Definition); err != nil {
		errs = append(errs, fmt.Errorf("scratch org definition: %w", err))
	}
	if errs[0] == nil {
		if _, err := o.active(ctx); needsLogin(err) {
			errs = append(errs, fmt.Errorf("Dev Hub %s isn't logged in on this host: the first run will ask for a login on its ticket, or log it in now with the factory's login command (%w)", o.opts.DevHub, err))
		} else if err != nil {
			errs = append(errs, fmt.Errorf("%w (is %s logged in on this host, with Dev Hub turned on?)", err, o.opts.DevHub))
		}
	}
	return errors.Join(errs...)
}

func (o *Org) sfCommand() []string {
	if len(o.opts.SF) > 0 {
		return o.opts.SF
	}
	return []string{"sf"}
}

func (o *Org) waitMinutes() string {
	w := o.opts.Wait
	if w == 0 {
		w = 30 * time.Minute
	}
	return strconv.Itoa(max(1, int(w.Minutes())))
}

// sf runs an sf command with --json in dir ("" = the current directory)
// and decodes its result into out, if given. On failure the error carries
// sf's message.
func (o *Org) sf(ctx context.Context, dir string, out any, args ...string) error {
	cmd := o.sfCommand()
	c := exec.CommandContext(ctx, cmd[0], append(append(slices.Clone(cmd[1:]), args...), "--json")...)
	c.Dir = dir
	c.Env = append(os.Environ(), "SF_DISABLE_TELEMETRY=true", "SF_AUTOUPDATE_DISABLE=true", "SF_SKIP_NEW_VERSION_CHECK=true")
	var stdout, stderr bytes.Buffer
	c.Stdout, c.Stderr = &stdout, &stderr
	runErr := c.Run()
	var resp struct {
		Status  int             `json:"status"`
		Name    string          `json:"name"`
		Message string          `json:"message"`
		Result  json.RawMessage `json:"result"`
		Data    json.RawMessage `json:"data"` // what's behind some errors
	}
	if err := json.Unmarshal(stdout.Bytes(), &resp); err != nil {
		if runErr != nil {
			return fmt.Errorf("sf %s: %w\n%s", strings.Join(args[:min(3, len(args))], " "), runErr, tail(stdout.String()+stderr.String()))
		}
		return fmt.Errorf("sf %s: unexpected output: %w\n%s", strings.Join(args[:min(3, len(args))], " "), err, tail(stdout.String()))
	}
	if out != nil && len(resp.Result) > 0 {
		// A failed command may still carry a result (failures in a batch).
		if err := json.Unmarshal(resp.Result, out); err != nil && runErr == nil && resp.Status == 0 {
			return fmt.Errorf("sf %s: decoding result: %w", strings.Join(args[:min(3, len(args))], " "), err)
		}
	}
	if runErr != nil || resp.Status != 0 {
		msg := resp.Message
		if errs := apiErrors(resp.Data); errs != "" {
			msg = errs // the message only says to look there
		}
		if why := deployFailure(resp.Result); why != "" {
			msg = strings.TrimSpace(msg + "\n" + why)
		}
		if msg == "" {
			msg = tail(stderr.String())
		}
		return &sfError{Command: strings.Join(args[:min(3, len(args))], " "), Name: resp.Name, Message: msg}
	}
	return nil
}

// sfError is a command sf ran and reported as failed.
type sfError struct {
	Command string // its first words, e.g. "data query --target-org"
	Name    string // sf's error name, e.g. "NamedOrgNotFoundError"
	Message string
}

func (e *sfError) Error() string {
	if e.Name != "" {
		return fmt.Sprintf("sf %s: %s: %s", e.Command, e.Name, e.Message)
	}
	return fmt.Sprintf("sf %s: %s", e.Command, e.Message)
}

// shell runs commands in dir with SF_TARGET_ORG set to the org.
func (o *Org) shell(ctx context.Context, dir, user string, commands []string) error {
	for _, command := range commands {
		c := exec.CommandContext(ctx, "sh", "-c", command)
		c.Dir = dir
		vars := map[string]string{"SF_TARGET_ORG": user, "SF_DISABLE_TELEMETRY": "true", "SF_AUTOUPDATE_DISABLE": "true", "SF_SKIP_NEW_VERSION_CHECK": "true"}
		c.Env = os.Environ()
		for _, k := range slices.Sorted(maps.Keys(vars)) {
			c.Env = append(c.Env, k+"="+vars[k])
		}
		var out bytes.Buffer
		c.Stdout, c.Stderr = &out, &out
		if err := c.Run(); err != nil {
			return fmt.Errorf("%s: %w\n%s", command, err, tail(out.String()))
		}
	}
	return nil
}

// sameID compares Salesforce IDs, which come in 15- and 18-character forms.
func sameID(a, b string) bool {
	return len(a) >= 15 && len(b) >= 15 && a[:15] == b[:15]
}

func tail(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 4096 {
		return "…" + s[len(s)-4096:]
	}
	return s
}
