package scratchorg

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Tight-Line/hinziel/deploy"
	"github.com/Tight-Line/hinziel/env"
)

const warehouse = "profiles/Warehouse.profile-meta.xml"

func access(field, editable, readable string) string {
	return "<fieldPermissions>\n        <editable>" + editable + "</editable>\n        <field>" + field + "</field>\n        <readable>" + readable + "</readable>\n    </fieldPermissions>"
}

func permission(name, enabled string) string {
	return "<userPermissions>\n        <enabled>" + enabled + "</enabled>\n        <name>" + name + "</name>\n    </userPermissions>"
}

// The source's profile, and how the org returns it after the deploy: it adds
// a standard field and a permission of its own, and turns down a package's
// field.
var (
	profileSource = meta("Profile", "<custom>true</custom>", access("Case.Language", "true", "true"), access("Case.Tier__c", "true", "true"),
		access("Case.pkg__Score__c", "true", "true"), layoutOf("Case-Case Layout"), permission("RunReports", "true"))
	profileDeployed = meta("Profile", "<custom>true</custom>", access("Case.Origin", "false", "false"), access("Case.Tier__c", "true", "true"),
		access("Case.pkg__Score__c", "false", "true"), layoutOf("Case-Case Layout"), permission("AllowViewKnowledge", "true"), permission("RunReports", "true"))
)

// profileFixture deploys the profile to an org that returns it its own way.
func profileFixture(t *testing.T) (*fixture, *env.Environment, string, *bytes.Buffer) {
	t.Helper()
	f, e, src, log := preparedFixture(t, map[string]string{
		warehouse: profileSource,
		"objects/Case/fields/Tier__c.field-meta.xml": meta("CustomField", "<fullName>Tier__c</fullName>"),
		"objects/Order/Order.object-meta.xml":        meta("CustomObject", "<label>Order</label>"),
		"objects/Order/fields/Status.field-meta.xml": meta("CustomField", "<fullName>Status</fullName>"),
		"layouts/Case-Case Layout.layout-meta.xml":   meta("Layout", related("RelatedFiles")),
		"classes/Picker.cls":                         "class Picker {}",
		"classes/Picker.cls-meta.xml":                meta("ApexClass", "<status>Active</status>"),
	}, shopOptions())
	f.setProfile(e.State[StateUsername], "Warehouse", profileDeployed)
	f.deploy(e, src)
	log.Reset()
	return f, e, filepath.Join(src.Workdir, "sf", defaultDir), log
}

// change changes the profile in the org: what it returns with the recorded
// manifest, and what a tracked retrieve writes.
func (f *fixture) changeProfile(e *env.Environment, full, tracked string) {
	f.setProfile(e.State[StateUsername], "Warehouse", full)
	f.clickIn(e.State[StateUsername], defaultDir+warehouse, tracked)
}

func (f *fixture) retrieveProfile(e *env.Environment, dir string) string {
	f.t.Helper()
	workdir := strings.TrimSuffix(dir, "/sf/"+strings.TrimSuffix(defaultDir, "/"))
	if err := f.org.Retrieve(f.ctx, e, workdir); err != nil {
		f.t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(dir, warehouse))
	if err != nil {
		f.t.Fatal(err)
	}
	return string(data)
}

func TestRetrieveBringsBackOnlyWhatChangedInAProfile(t *testing.T) {
	size := access("Case.Size__c", "true", "true")
	for _, tc := range []struct {
		name          string
		full, tracked string // "" = full
		want          string
		log           string // what it must say, "" = nothing
	}{
		{
			name: "touched but not changed", full: profileDeployed, want: profileSource,
		},
		{
			name:    "a field added, in a partial retrieve",
			full:    strings.Replace(profileDeployed, access("Case.Tier__c", "true", "true"), size+"\n    "+access("Case.Tier__c", "true", "true"), 1),
			tracked: meta("Profile", "<custom>true</custom>", access("Case.Origin", "false", "false"), size, permission("AllowViewKnowledge", "true")),
			want:    strings.Replace(profileSource, access("Case.Tier__c", "true", "true"), size+"\n    "+access("Case.Tier__c", "true", "true"), 1),
		},
		{
			name: "an element changed",
			full: strings.Replace(profileDeployed, access("Case.Tier__c", "true", "true"), access("Case.Tier__c", "false", "true"), 1),
			want: strings.Replace(profileSource, access("Case.Tier__c", "true", "true"), access("Case.Tier__c", "false", "true"), 1),
		},
		{
			name: "an element the org had added itself, changed later",
			full: strings.Replace(profileDeployed, access("Case.Origin", "false", "false"), access("Case.Origin", "false", "true"), 1),
			want: strings.Replace(profileSource, access("Case.Tier__c", "true", "true"), access("Case.Origin", "false", "true")+"\n    "+access("Case.Tier__c", "true", "true"), 1),
		},
		{
			name: "an element the org had turned down, changed later",
			full: strings.Replace(profileDeployed, access("Case.pkg__Score__c", "false", "true"), access("Case.pkg__Score__c", "false", "false"), 1),
			want: strings.Replace(profileSource, access("Case.pkg__Score__c", "true", "true"), access("Case.pkg__Score__c", "false", "false"), 1),
			log:  "Case.pkg__Score__c: changed in the org",
		},
		{
			name: "a permission turned off, and a field gone",
			full: strings.NewReplacer("\n    "+permission("RunReports", "true"), "", "\n    "+access("Case.Tier__c", "true", "true"), "").Replace(profileDeployed),
			want: strings.NewReplacer(permission("RunReports", "true"), permission("RunReports", "false"), "\n    "+access("Case.Tier__c", "true", "true"), "").Replace(profileSource),
		},
		{
			name:    "something the recorded manifest doesn't cover",
			full:    profileDeployed,
			tracked: meta("Profile", "<custom>true</custom>", access("Order.Status", "true", "true")),
			want:    profileSource,
			log:     "1 elements differ from the source, but may have since the deploy; not brought back: fieldPermissions Order.Status",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, e, dir, log := profileFixture(t)
			if tc.tracked == "" {
				tc.tracked = tc.full
			}
			f.changeProfile(e, tc.full, tc.tracked)
			for range 2 { // the second finds nothing new
				if got := f.retrieveProfile(e, dir); got != tc.want {
					t.Errorf("got\n%s\nwant\n%s", got, tc.want)
				}
			}
			if (tc.log == "") != (log.Len() == 0) || !strings.Contains(log.String(), tc.log) {
				t.Errorf("log %q, want %q", log, tc.log)
			}
		})
	}
}

// Access to a component made in the org after the deploy can't be in the
// record, and is in the tracked retrieve only.
func TestRetrieveBringsBackAccessToCreatedComponents(t *testing.T) {
	for _, recorded := range []bool{true, false} {
		f, e, dir, log := profileFixture(t)
		if !recorded {
			file, _ := profileRecordFile(e.ID)
			if err := os.Remove(file); err != nil {
				t.Fatal(err)
			}
		}
		user := e.State[StateUsername]
		f.clickIn(user, defaultDir+"objects/Robot__c/Robot__c.object-meta.xml", meta("CustomObject", "<label>Robot</label>"))
		f.clickIn(user, defaultDir+"objects/Robot__c/fields/Arms__c.field-meta.xml", meta("CustomField", "<fullName>Arms__c</fullName>"))
		arms := access("Robot__c.Arms__c", "true", "true")
		f.clickIn(user, defaultDir+warehouse, meta("Profile", "<custom>true</custom>", access("Case.Origin", "false", "false"), arms))
		want := strings.Replace(profileSource, "\n    "+layoutOf("Case-Case Layout"), "\n    "+arms+"\n    "+layoutOf("Case-Case Layout"), 1)
		if got := f.retrieveProfile(e, dir); got != want {
			t.Errorf("recorded %v: got\n%s\nwant\n%s", recorded, got, want)
		}
		if !recorded && (!strings.Contains(log.String(), "no record of the profiles") || !strings.Contains(log.String(), "Case.Origin")) {
			t.Errorf("without a record, the log must say what isn't brought back: %s", log)
		}
	}
}

func TestProfileRecord(t *testing.T) {
	f, e, dir, log := profileFixture(t)
	file, _ := profileRecordFile(e.ID)
	r, err := readProfileRecord(e.ID, e.State[stateRevision])
	if err != nil {
		t.Fatal(err)
	}
	for metadataType, want := range map[string][]string{
		"Profile": {"Warehouse"}, "CustomObject": {"Case"}, "Layout": {"Case-Case Layout"}, "ApexClass": {"Picker"},
	} {
		if !slices.Equal(r.Members[metadataType], want) {
			t.Errorf("manifest %s: %v, want %v", metadataType, r.Members[metadataType], want)
		}
	}
	if info, _ := os.Stat(file); info.Mode().Perm() != 0o600 {
		t.Errorf("the record must be private: %v", info.Mode())
	}
	calls := f.calls("project retrieve start")
	if len(calls) != 1 {
		t.Fatalf("a deploy retrieves the profiles once: %v", calls)
	}
	cwd, _, _ := strings.Cut(calls[0], "|")
	if strings.HasPrefix(dir, cwd) {
		t.Errorf("retrieved in the checkout: %s", cwd)
	}
	if _, err := os.Stat(cwd); !os.IsNotExist(err) {
		t.Errorf("%s must be gone", cwd)
	}

	// A retrieve without profiles in it doesn't fetch them.
	f.retrieveProfile(e, dir)
	if n := len(f.calls("project retrieve start")); n != 2 {
		t.Errorf("%d retrieves, want only the tracked one more", n)
	}

	// A record of another deploy isn't used.
	if _, err := readProfileRecord(e.ID, "1"); err == nil || !strings.Contains(err.Error(), "another deploy") {
		t.Errorf("got %v", err)
	}

	// Failing to read them now fails the retrieve and keeps the source.
	f.changeProfile(e, profileDeployed, profileDeployed)
	st := f.fake()
	st.Orgs[0].ProfilesFail = true
	f.save(st)
	workdir := strings.TrimSuffix(dir, "/sf/"+strings.TrimSuffix(defaultDir, "/"))
	if err := f.org.Retrieve(f.ctx, e, workdir); err == nil || !strings.Contains(err.Error(), "too many files") {
		t.Errorf("got %v", err)
	}
	if data, _ := os.ReadFile(filepath.Join(dir, warehouse)); string(data) != profileSource {
		t.Errorf("the profile must stay as it was:\n%s", data)
	}

	// Failing to record them doesn't fail the deploy, but is said.
	log.Reset()
	if _, err := f.org.Deploy(f.ctx, e, &deploy.Source{Workdir: workdir, Commit: "1"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(log.String(), "wasn't recorded") {
		t.Errorf("log %s", log)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Error("the old record must be gone")
	}
}

// A kept profile no patch changes is recorded like any other.
func TestProfileRecordOfAKeptProfile(t *testing.T) {
	f, e, src, _ := preparedFixture(t, map[string]string{warehouse: profileSource},
		PrepareOptions{Keep: []string{defaultDir + warehouse}})
	f.setProfile(e.State[StateUsername], "Warehouse", profileDeployed)
	f.deploy(e, src)
	r, err := readProfileRecord(e.ID, e.State[stateRevision])
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(r.Members["Profile"], []string{"Warehouse"}) {
		t.Errorf("manifest: %v", r.Members)
	}
}

func TestDestroyForgetsTheProfiles(t *testing.T) {
	f, e, _, _ := profileFixture(t)
	if err := f.org.Destroy(f.ctx, e); err != nil {
		t.Fatal(err)
	}
	file, _ := profileRecordFile(e.ID)
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Errorf("%s must be gone", file)
	}
}

func TestRetrieveKeepsDeletionsInTheOrg(t *testing.T) {
	empty := meta("X", "<label>x</label>")
	files := map[string]string{
		"layouts/Case-Case Layout.layout-meta.xml":                 shopFiles["layouts/Case-Case Layout.layout-meta.xml"], // changed for the deploy
		"flows/Intake.flow-meta.xml":                               empty,                                                 // deployed as it is
		"settings/Case.settings-meta.xml":                          empty,                                                 // left out
		"objects/Robot__c/Robot__c.object-meta.xml":                empty,
		"objects/Robot__c/listViews/pkg__Broken.listView-meta.xml": empty, // left out of an object that's deleted
		"objects/Case/fields/Tier__c.field-meta.xml":               meta("CustomField", "<fullName>Tier__c</fullName>"),
		"objects/Case/listViews/pkg__Old.listView-meta.xml":        empty, // left out of one that isn't
	}
	f, e, src, log := preparedFixture(t, files, shopOptions())
	f.deploy(e, src)
	log.Reset()
	for _, p := range []string{"layouts/Case-Case Layout.layout-meta.xml", "flows/Intake.flow-meta.xml", "settings/Case.settings-meta.xml",
		"objects/Robot__c", "objects/Case/listViews/pkg__Old.listView-meta.xml"} {
		f.deleteIn(e.State[StateUsername], defaultDir+p)
	}
	if err := f.org.Retrieve(f.ctx, e, src.Workdir); err != nil {
		t.Fatal(err)
	}
	got := readTree(filepath.Join(src.Workdir, "sf", defaultDir))
	for name := range files {
		_, there := got[name]
		want := name == "settings/Case.settings-meta.xml" || strings.HasPrefix(name, "objects/Case/")
		if there != want {
			t.Errorf("%s there: %v, want %v", name, there, want)
		}
	}
	if n := strings.Count(log.String(), "kept as it was"); n != 2 {
		t.Errorf("the log must name the two files put back:\n%s", log)
	}
}
