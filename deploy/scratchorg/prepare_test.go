package scratchorg

import (
	"bytes"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Tight-Line/hinziel/deploy"
	"github.com/Tight-Line/hinziel/env"
)

const defaultDir = "force-app/main/default/"

// meta is a metadata file with the given elements, indented as sf writes it.
func meta(root string, elements ...string) string {
	return `<?xml version="1.0" encoding="UTF-8"?>` + "\n<" + root + ` xmlns="http://soap.sforce.com/2006/04/metadata">` +
		"\n    " + strings.Join(elements, "\n    ") + "\n</" + root + ">\n"
}

// project writes a DX project; paths are below force-app/main/default.
func project(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	writeProject(t, dir, files)
	return dir
}

func writeProject(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	all := map[string]string{"sfdx-project.json": `{"packageDirectories":[{"path":"force-app","default":true}],"sourceApiVersion":"64.0"}`}
	for f, text := range files {
		all[defaultDir+f] = text
	}
	for f, text := range all {
		if err := writeFile(filepath.Join(dir, f), text); err != nil {
			t.Fatal(err)
		}
	}
}

// runPrepare prepares files and returns the copy's, named the same way, and
// fails if the source changed.
func runPrepare(t *testing.T, files map[string]string, opts PrepareOptions) (map[string]string, *Report) {
	t.Helper()
	dir := project(t, files)
	before := readTree(dir)
	dst := filepath.Join(t.TempDir(), "copy")
	rep, err := Prepare(dir, dst, opts)
	if err != nil {
		t.Fatal(err)
	}
	if !maps.Equal(before, readTree(dir)) {
		t.Error("the source must stay as it was")
	}
	out := map[string]string{}
	for f, text := range readTree(dst) {
		out[strings.TrimPrefix(f, defaultDir)] = text
	}
	return out, rep
}

func TestPrepareLeavesOut(t *testing.T) {
	empty := meta("X", "<label>x</label>")
	customField := meta("CustomField", "<fullName>Tier__c</fullName>")
	for _, tc := range []struct {
		name        string
		files       map[string]string
		opts        PrepareOptions
		left, stays []string
		reason      string // of the first in left
	}{
		{
			name: "kinds a scratch org can't take",
			files: map[string]string{
				"settings/Case.settings-meta.xml":                                 empty,
				"installedPackages/acme.installedPackage-meta.xml":                empty,
				"flowDefinitions/Intake.flowDefinition-meta.xml":                  empty,
				"flows/Intake.flow-meta.xml":                                      empty,
				"profilePasswordPolicies/P1.profilePasswordPolicy-meta.xml":       empty,
				"profileSessionSettings/P1.profileSessionSetting-meta.xml":        empty,
				"cleanDataServices/DataCloudX.cleanDataService-meta.xml":          empty,
				"appMenus/AppSwitcher.appMenu-meta.xml":                           empty,
				"notificationTypeConfig/NotificationTypeConfig.config-meta.xml":   empty,
				"ObjectHierarchyRelationship/Plan.settings-meta.xml":              empty,
				"lwc/settings/settings.js-meta.xml":                               empty,
				"staticresources/site/objects/Order/Order.settings-meta.xml":      empty,
				"customMetadata/Pricing_Settings.Default.md-meta.xml":             empty,
				"LeadConvertSettings/LeadConvertSettings.LeadConvertSetting-meta": empty,
			},
			left: []string{
				"settings/Case.settings-meta.xml", "installedPackages/acme.installedPackage-meta.xml", "flowDefinitions/Intake.flowDefinition-meta.xml",
				"profilePasswordPolicies/P1.profilePasswordPolicy-meta.xml", "profileSessionSettings/P1.profileSessionSetting-meta.xml",
				"cleanDataServices/DataCloudX.cleanDataService-meta.xml", "appMenus/AppSwitcher.appMenu-meta.xml",
				"notificationTypeConfig/NotificationTypeConfig.config-meta.xml",
			},
			reason: leftOutKinds["settings"],
		},
		{
			name: "Salesforce's own components, not the org's of the same kind",
			files: map[string]string{
				"managedContentTypes/news.managedContentType-meta.xml":                     empty,
				"managedContentTypes/recipe.managedContentType-meta.xml":                   empty,
				"communities/Internal Zone.community-meta.xml":                             empty,
				"entitlementProcesses/standard case.entitlementProcess-meta.xml":           empty,
				"entitlementProcesses/gold support.entitlementProcess-meta.xml":            empty,
				"objects/Idea/recordTypes/InternalIdeasIdeaRecordType.recordType-meta.xml": empty,
			},
			left: []string{
				"managedContentTypes/news.managedContentType-meta.xml", "communities/Internal Zone.community-meta.xml",
				"entitlementProcesses/standard case.entitlementProcess-meta.xml",
				"objects/Idea/recordTypes/InternalIdeasIdeaRecordType.recordType-meta.xml",
			},
			reason: leftOutNames["managedContentType/news"],
		},
		{
			name: "standard profiles",
			files: map[string]string{
				"profiles/Standard.profile-meta.xml":  meta("Profile", "<custom>false</custom>"),
				"profiles/Warehouse.profile-meta.xml": meta("Profile", "<custom>true</custom>"),
			},
			left:   []string{"profiles/Standard.profile-meta.xml"},
			reason: reasonProfile,
		},
		{
			name: "namespaces",
			files: map[string]string{
				"applications/standard__Sales.app-meta.xml":                             empty,
				"applications/Shop_Floor.app-meta.xml":                                  empty,
				"permissionsets/sfdcInternalInt__x.permissionset-meta.xml":              empty,
				"permissionsets/my_pkg__Reader.permissionset-meta.xml":                  empty,
				"permissionsets/Packer.permissionset-meta.xml":                          empty,
				"permissionsets/pkg__Split/pkg__Split.permissionset-meta.xml":           empty,
				"permissionsets/pkg__Split/objectSettings/Case.objectSettings-meta.xml": empty,
				"permissionsetgroups/force__Seller.permissionsetgroup-meta.xml":         empty,
				"objects/Machine__c/Machine__c.object-meta.xml":                         empty,
				"objects/Machine__c/listViews/pkg__Broken.listView-meta.xml":            empty,
				"objects/Machine__c/listViews/All.listView-meta.xml":                    empty,
				"objects/Machine__c/webLinks/pkg__Repair.webLink-meta.xml":              empty,
				"layouts/pkg__Part__c-pkg__Part Layout.layout-meta.xml":                 empty,
				"objects/Machine__c/fields/pkg__Serial__c.field-meta.xml":               customField,
			},
			left: []string{
				"applications/standard__Sales.app-meta.xml", "permissionsets/sfdcInternalInt__x.permissionset-meta.xml",
				"permissionsets/my_pkg__Reader.permissionset-meta.xml", "permissionsets/pkg__Split/pkg__Split.permissionset-meta.xml",
				"permissionsets/pkg__Split/objectSettings/Case.objectSettings-meta.xml",
				"permissionsetgroups/force__Seller.permissionsetgroup-meta.xml",
				"objects/Machine__c/listViews/pkg__Broken.listView-meta.xml", "objects/Machine__c/webLinks/pkg__Repair.webLink-meta.xml",
			},
			reason: reasonNamespace,
		},
		{
			name: "standard objects nobody customised, with what belongs to them",
			files: map[string]string{
				"objects/Order/Order.object-meta.xml":                             meta("CustomObject", "<actionOverrides>\n        <actionName>New</actionName>\n        <type>Default</type>\n    </actionOverrides>"),
				"objects/Order/fields/Status.field-meta.xml":                      empty,
				"objects/Order/listViews/AllOrders.listView-meta.xml":             empty,
				"objects/Order/webLinks/pkg__Ship.webLink-meta.xml":               empty,
				"layouts/Order-Order Layout.layout-meta.xml":                      empty,
				"layouts/OrderItem-Order Product Layout.layout-meta.xml":          empty,
				"objectTranslations/Order-de/Order-de.objectTranslation-meta.xml": empty,
				"topicsForObjects/Order.topicsForObjects-meta.xml":                empty,
				"matchingRules/Order.matchingRule-meta.xml":                       empty,
				"duplicateRules/Order.Standard.duplicateRule-meta.xml":            empty,
				"objects/Case/fields/Tier__c.field-meta.xml":                      customField,
				"layouts/Case-Case Layout.layout-meta.xml":                        empty,
				"objects/Asset/compactLayouts/Short.compactLayout-meta.xml":       empty,
				"objects/Lead/Lead.object-meta.xml":                               meta("CustomObject", "<actionOverrides>\n        <actionName>View</actionName>\n        <content>Lead_Page</content>\n        <type>Flexipage</type>\n    </actionOverrides>"),
				"objects/Campaign/Campaign.object-meta.xml":                       empty,
				"sharingRules/Campaign.sharingRules-meta.xml":                     meta("SharingRules", "<sharingOwnerRules>\n        <fullName>All</fullName>\n    </sharingOwnerRules>"),
				"objects/Machine__c/Machine__c.object-meta.xml":                   empty,
				"objects/Product2/Product2.object-meta.xml":                       empty,
				"layouts/Product2-Product Layout.layout-meta.xml":                 empty,
			},
			opts: PrepareOptions{Keep: []string{defaultDir + "objects/Product2"}},
			left: []string{
				"objects/Order/Order.object-meta.xml", "objects/Order/fields/Status.field-meta.xml", "objects/Order/listViews/AllOrders.listView-meta.xml",
				"objects/Order/webLinks/pkg__Ship.webLink-meta.xml", "layouts/Order-Order Layout.layout-meta.xml",
				"objectTranslations/Order-de/Order-de.objectTranslation-meta.xml", "topicsForObjects/Order.topicsForObjects-meta.xml",
				"matchingRules/Order.matchingRule-meta.xml", "duplicateRules/Order.Standard.duplicateRule-meta.xml",
			},
			reason: reasonObject,
		},
		{
			name: "sharing rules files without rules",
			files: map[string]string{
				"sharingRules/Machine__c.sharingRules-meta.xml": `<SharingRules xmlns="http://soap.sforce.com/2006/04/metadata"/>`,
				"sharingRules/Part__c.sharingRules-meta.xml":    meta("SharingRules", "<sharingCriteriaRules>\n        <fullName>All</fullName>\n    </sharingCriteriaRules>"),
			},
			left:   []string{"sharingRules/Machine__c.sharingRules-meta.xml"},
			reason: reasonSharing,
		},
		{
			name: "what the project says the org lacks",
			files: map[string]string{
				"objects/Visit/fields/Route__c.field-meta.xml":       customField,
				"layouts/Visit-Visit Layout.layout-meta.xml":         empty,
				"layouts/Image-Image %28Old%29.layout-meta.xml":      empty,
				"objects/Case/fields/Language.field-meta.xml":        empty,
				"objects/Case/fields/Tier__c.field-meta.xml":         customField,
				"objects/Case/recordTypes/Robot.recordType-meta.xml": empty,
			},
			opts: PrepareOptions{Absent: Absent{Objects: []string{"Visit"}, Layouts: []string{"Image-Image (Old)"},
				Fields: []string{"Case.Language"}, RecordTypes: []string{"Case.Robot"}}},
			left: []string{"objects/Visit/fields/Route__c.field-meta.xml", "layouts/Visit-Visit Layout.layout-meta.xml", "layouts/Image-Image %28Old%29.layout-meta.xml",
				"objects/Case/fields/Language.field-meta.xml", "objects/Case/recordTypes/Robot.recordType-meta.xml"},
			reason: reasonAbsent,
		},
		{
			name: "the project's own paths, files and directories",
			files: map[string]string{
				"flows/Robot.flow-meta.xml":        empty,
				"flows/Robot_Arm.flow-meta.xml":    empty,
				"lwc/robot/robot.js":               "x",
				"lwc/robotArm/robotArm.js":         "x",
				"settings/Case.settings-meta.xml":  empty,
				"settings/Quote.settings-meta.xml": empty,
			},
			opts: PrepareOptions{
				LeaveOut: []LeaveOut{{defaultDir + "lwc/robot", "needs the robot"}, {defaultDir + "flows/Robot.flow-meta.xml", "needs the robot"}},
				Keep:     []string{defaultDir + "settings/Quote.settings-meta.xml"},
			},
			left:   []string{"lwc/robot/robot.js", "flows/Robot.flow-meta.xml", "settings/Case.settings-meta.xml"},
			reason: "needs the robot",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, rep := runPrepare(t, tc.files, tc.opts)
			for f, text := range tc.files {
				got, there := out[f]
				if want := !slices.Contains(tc.left, f); there != want {
					t.Errorf("%s in the copy: %v, want %v", f, there, want)
				} else if there && got != text {
					t.Errorf("%s changed:\n%s", f, got)
				}
			}
			if !slices.ContainsFunc(rep.LeftOut[tc.reason], func(i string) bool { return under(defaultDir+tc.left[0], i) }) {
				t.Errorf("the report must give %q for %s:\n%s", tc.reason, tc.left[0], rep)
			}
			if len(rep.Warnings) > 0 {
				t.Errorf("warnings %q", rep.Warnings)
			}
		})
	}
}

func app(name string, isDefault, visible bool) string {
	b := map[bool]string{true: "true", false: "false"}
	return "<applicationVisibilities>\n        <application>" + name + "</application>\n        <default>" + b[isDefault] + "</default>\n        <visible>" + b[visible] + "</visible>\n    </applicationVisibilities>"
}

func tab(name string) string {
	return "<tabVisibilities>\n        <tab>" + name + "</tab>\n        <visibility>DefaultOn</visibility>\n    </tabVisibilities>"
}

func fieldAccess(field string) string {
	return "<fieldPermissions>\n        <editable>true</editable>\n        <field>" + field + "</field>\n        <readable>true</readable>\n    </fieldPermissions>"
}

func recordType(name string) string {
	return "<recordTypeVisibilities>\n        <default>false</default>\n        <recordType>" + name + "</recordType>\n        <visible>true</visible>\n    </recordTypeVisibilities>"
}

func layoutOf(layout string) string {
	return "<layoutAssignments>\n        <layout>" + layout + "</layout>\n    </layoutAssignments>"
}

func share(to, kind string) string {
	return "<folderShares>\n        <accessLevel>View</accessLevel>\n        <sharedTo>" + to + "</sharedTo>\n        <sharedToType>" + kind + "</sharedToType>\n    </folderShares>"
}

func related(list string) string {
	return "<relatedLists>\n        <fields>NAME</fields>\n        <relatedList>" + list + "</relatedList>\n    </relatedLists>"
}

func TestPrepareChangesFiles(t *testing.T) {
	const custom = "<custom>true</custom>"
	permission := func(n string) string {
		return "<userPermissions>\n        <enabled>true</enabled>\n        <name>" + n + "</name>\n    </userPermissions>"
	}
	absent := Absent{Objects: []string{"Visit"}, Fields: []string{"Case.Language"}, Layouts: []string{"Image-Image (Old)"},
		Applications: []string{"standard__Robots"}, UserPermissions: []string{"RunRobots"}}
	for _, tc := range []struct {
		name, file, in, want string
		opts                 PrepareOptions
		reason               string
	}{
		{
			name: "absent references in a profile",
			file: "profiles/Warehouse.profile-meta.xml",
			in: meta("Profile", app("Shop_Floor", true, true), app("standard__Robots", false, true), custom,
				fieldAccess("Case.Language"), fieldAccess("Case.Tier__c"), fieldAccess("Visit.Name"),
				layoutOf("Case-Case Layout"), layoutOf("Image-Image %28Old%29"), permission("RunReports"), permission("RunRobots")),
			want: meta("Profile", app("Shop_Floor", true, true), custom, fieldAccess("Case.Tier__c"), layoutOf("Case-Case Layout"), permission("RunReports")),
			opts: PrepareOptions{Absent: absent}, reason: reasonAbsent,
		},
		{
			name: "absent references in a permission set",
			file: "permissionsets/Packer.permissionset-meta.xml",
			in:   meta("PermissionSet", fieldAccess("Case.Language"), fieldAccess("Case.Tier__c"), "<label>Packer</label>"),
			want: meta("PermissionSet", fieldAccess("Case.Tier__c"), "<label>Packer</label>"),
			opts: PrepareOptions{Absent: absent}, reason: reasonAbsent,
		},
		{
			name:   "no default app",
			file:   "profiles/Warehouse.profile-meta.xml",
			in:     meta("Profile", app("Shop_Floor", false, true), app("standard__LightningSales", false, true), custom),
			want:   meta("Profile", app("Shop_Floor", false, true), app("standard__LightningSales", true, true), custom),
			reason: reasonDefaultApp,
		},
		{
			name: "the project's own default app",
			file: "profiles/Warehouse.profile-meta.xml",
			in:   meta("Profile", app("Shop_Floor", false, true), app("standard__LightningSales", false, true), custom),
			want: meta("Profile", app("Shop_Floor", true, true), app("standard__LightningSales", false, true), custom),
			opts: PrepareOptions{Patches: []Patch{{Files: "profile", Element: "applicationVisibilities",
				Pattern: `(<application>Shop_Floor</application>.*<default>)false`, Replace: "${1}true", Reason: "default app"}}},
			reason: "default app",
		},
		{
			name:   "folder shares with a user",
			file:   "reports/Stock.reportFolder-meta.xml",
			in:     meta("ReportFolder", share("Managers", "Role"), share("ana@example.com", "User"), share("Staff", "Group"), "<name>Stock</name>"),
			want:   meta("ReportFolder", share("Managers", "Role"), share("Staff", "Group"), "<name>Stock</name>"),
			reason: reasonFolderShare,
		},
		{
			name:   "a package's matching rules",
			file:   "matchingRules/Machine__c.matchingRule-meta.xml",
			in:     meta("MatchingRules", "<matchingRules>\n        <fullName>pkg__By_Serial</fullName>\n    </matchingRules>", "<matchingRules>\n        <fullName>By_Name</fullName>\n    </matchingRules>"),
			want:   meta("MatchingRules", "<matchingRules>\n        <fullName>By_Name</fullName>\n    </matchingRules>"),
			reason: reasonMatchingRule,
		},
		{
			name:   "a patch that removes one of several elements",
			file:   "layouts/Machine__c-Machine Layout.layout-meta.xml",
			in:     meta("Layout", related("RelatedParts"), related("RelatedRobots"), related("RelatedFiles")),
			want:   meta("Layout", related("RelatedParts"), related("RelatedFiles")),
			opts:   PrepareOptions{Patches: []Patch{{Files: "layout", Element: "relatedLists", Pattern: "<relatedList>RelatedRobots</relatedList>", Reason: "robots"}}},
			reason: "robots",
		},
		{
			name:   "a patch inside a nested element, across lines",
			file:   "reports/Stock/Parts.report-meta.xml",
			in:     meta("Report", "<filter>\n        <criteriaItems>\n            <column>KIND</column>\n            <value>,Bolt</value>\n        </criteriaItems>\n        <criteriaItems>\n            <column>NAME</column>\n            <value>,A</value>\n        </criteriaItems>\n    </filter>"),
			want:   meta("Report", "<filter>\n        <criteriaItems>\n            <column>KIND</column>\n            <value>Bolt</value>\n        </criteriaItems>\n        <criteriaItems>\n            <column>NAME</column>\n            <value>,A</value>\n        </criteriaItems>\n    </filter>"),
			opts:   PrepareOptions{Patches: []Patch{{Files: "report", Element: "criteriaItems", Pattern: "(<column>KIND</column>.*<value>),", Replace: "$1", Reason: "blank kind"}}},
			reason: "blank kind",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, rep := runPrepare(t, map[string]string{tc.file: tc.in}, tc.opts)
			if out[tc.file] != tc.want {
				t.Errorf("got\n%s\nwant\n%s", out[tc.file], tc.want)
			}
			if !slices.Contains(rep.Changed[tc.reason], defaultDir+tc.file) {
				t.Errorf("the report must give %q:\n%s", tc.reason, rep)
			}
		})
	}
}

// What a rule doesn't touch stays as it is, however it's written.
func TestPrepareKeepsTheRestByteForByte(t *testing.T) {
	in := "<?xml version='1.0' encoding=\"UTF-8\"?>\r\n<!-- by hand -->\r\n<ReportFolder   xmlns=\"http://soap.sforce.com/2006/04/metadata\">\r\n" +
		"\t<!-- why --><name>A &amp; &#66;</name>\r\n  <folderShares><sharedToType>User</sharedToType></folderShares>\r\n\r\n\t<empty/>\r\n</ReportFolder>"
	want := strings.Replace(in, "\r\n  <folderShares><sharedToType>User</sharedToType></folderShares>", "", 1)
	out, _ := runPrepare(t, map[string]string{"reports/Odd.reportFolder-meta.xml": in}, PrepareOptions{})
	if got := out["reports/Odd.reportFolder-meta.xml"]; got != want {
		t.Errorf("got %q\nwant %q", got, want)
	}
}

func TestPrepareWarns(t *testing.T) {
	_, rep := runPrepare(t, map[string]string{
		"profiles/Blind.profile-meta.xml": meta("Profile", app("Shop_Floor", false, true), "<custom>true</custom>"),
	}, PrepareOptions{
		LeaveOut: []LeaveOut{{"force-app/gone", "x"}},
		Keep:     []string{"force-app/lost"},
		Patches:  []Patch{{Files: "layout", Element: "relatedLists", Pattern: "x", Reason: "no such list"}},
	})
	text := rep.Summary()
	for _, want := range []string{"Blind.profile-meta.xml has no default app", "force-app/gone isn't", "force-app/lost isn't", "nothing matches no such list"} {
		if !strings.Contains(text, want) {
			t.Errorf("the summary must say %q:\n%s", want, text)
		}
	}
}

func TestPrepareCopiesWhatTheProjectNeeds(t *testing.T) {
	dir := t.TempDir()
	for f, text := range map[string]string{
		"sfdx-project.json": `{"packageDirectories":[{"path":"core"},{"path":"apps/sales"}],"replacements":[{"filename":"core/a.txt","stringToReplace":"x","replaceWithFile":"config/x.txt"}]}`,
		".forceignore":      "**/x", "config/x.txt": "1", "config/y.txt": "2", "data/people.json": "[]", ".git/HEAD": "x", ".sf/orgs/1.json": "x",
		"core/a.txt": "x", "core/node_modules/b.js": "x",
		"core/main/objects/Order/Order.object-meta.xml":              meta("CustomObject", "<label>Order</label>"),
		"apps/sales/objects/Order/fields/Discount__c.field-meta.xml": meta("CustomField", "<fullName>Discount__c</fullName>"),
	} {
		writeFile(filepath.Join(dir, f), text)
	}
	dst := filepath.Join(t.TempDir(), "copy")
	if _, err := Prepare(dir, dst, PrepareOptions{}); err != nil {
		t.Fatal(err)
	}
	want := []string{".forceignore", "apps/sales/objects/Order/fields/Discount__c.field-meta.xml", "config/x.txt", "core/a.txt", "core/main/objects/Order/Order.object-meta.xml", "sfdx-project.json"}
	if got := slices.Sorted(maps.Keys(readTree(dst))); !slices.Equal(got, want) {
		t.Errorf("copied %q\nwant %q (an object customised in another package directory stays)", got, want)
	}
	if _, err := Prepare(dir, dst, PrepareOptions{}); err == nil || !strings.Contains(err.Error(), "isn't empty") {
		t.Errorf("a copy over another must fail: %v", err)
	}
	if _, err := Prepare(dir, filepath.Join(dir, "core", "build"), PrepareOptions{}); err == nil || !strings.Contains(err.Error(), "can't be inside") {
		t.Errorf("a copy in the source must fail: %v", err)
	}
}

func TestPrepareAdminAccess(t *testing.T) {
	field := meta("CustomField", "<label>x</label>")
	files := map[string]string{
		"profiles/Admin.profile-meta.xml": meta("Profile", "<custom>false</custom>",
			fieldAccess("Case.Tier__c"), fieldAccess("Case.Gone__c"), fieldAccess("Case.pkg__Score__c"), fieldAccess("Case.Origin"),
			layoutOf("Case-Case Layout"), recordType("Case.Repair"), recordType("Idea.InternalIdeasIdeaRecordType"),
			app("Shop_Floor", false, true), app("Gone", false, true), tab("Part__c"), tab("Gone__c"), tab("standard-Case")),
		"applications/Shop_Floor.app-meta.xml":                                     meta("CustomApplication", "<label>Shop Floor</label>"),
		"tabs/Part__c.tab-meta.xml":                                                meta("CustomTab", "<customObject>true</customObject>"),
		"objects/Case/fields/Tier__c.field-meta.xml":                               field,
		"objects/Case/fields/Origin.field-meta.xml":                                field,
		"objects/Case/recordTypes/Repair.recordType-meta.xml":                      field,
		"objects/Idea/recordTypes/InternalIdeasIdeaRecordType.recordType-meta.xml": field,
	}
	out, _ := runPrepare(t, files, PrepareOptions{})
	want := meta("Profile", "<custom>false</custom>", fieldAccess("Case.Tier__c"), fieldAccess("Case.pkg__Score__c"), recordType("Case.Repair"),
		app("Shop_Floor", false, true), tab("Part__c"))
	if got := out[adminAccessDir+"/profiles/Admin.profile"]; got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	if p := out[adminAccessDir+"/package.xml"]; !strings.Contains(p, "<version>64.0</version>") {
		t.Errorf("package.xml must have the project's API version:\n%s", p)
	}
	delete(files, "profiles/Admin.profile-meta.xml")
	if out, _ = runPrepare(t, files, PrepareOptions{}); out[adminAccessDir+"/package.xml"] != "" {
		t.Error("without an admin profile there is nothing to deploy")
	}
}

// prepared is a fixture whose org prepares, and a checkout with files.
func preparedFixture(t *testing.T, files map[string]string, opts PrepareOptions) (*fixture, *env.Environment, *deploy.Source, *bytes.Buffer) {
	t.Helper()
	f := newFixture(t)
	log := &bytes.Buffer{}
	opts.Log = log
	f.org.opts.Prepare = &opts
	e, err := f.org.Ensure(f.ctx, env.Spec{Name: "hz-sf-t-1"})
	if err != nil {
		t.Fatal(err)
	}
	src := f.checkout()
	writeProject(t, filepath.Join(src.Workdir, "sf"), files)
	return f, e, src, log
}

var shopFiles = map[string]string{
	"settings/Case.settings-meta.xml":            meta("CaseSettings", "<emailToCase>true</emailToCase>"),
	"profiles/Admin.profile-meta.xml":            meta("Profile", "<custom>false</custom>", fieldAccess("Case.Tier__c"), layoutOf("Case-Case Layout")),
	"profiles/Warehouse.profile-meta.xml":        meta("Profile", app("standard__LightningSales", false, true), "<custom>true</custom>", fieldAccess("Case.Language"), fieldAccess("Case.Tier__c"), layoutOf("Case-Case Layout"), "<userLicense>Salesforce</userLicense>"),
	"objects/Case/fields/Tier__c.field-meta.xml": meta("CustomField", "<fullName>Tier__c</fullName>"),
	"layouts/Case-Case Layout.layout-meta.xml":   meta("Layout", related("RelatedParts"), related("RelatedRobots"), related("RelatedFiles"), "<showHighlights>false</showHighlights>"),
	"reports/Stock.reportFolder-meta.xml":        meta("ReportFolder", share("ana@example.com", "User"), share("Staff", "Group"), "<name>Stock</name>"),
	"reports/Stock/Parts.report-meta.xml":        meta("Report", "<filter>\n        <value>,Bolt</value>\n    </filter>", "<name>Parts</name>"),
}

func shopOptions() PrepareOptions {
	return PrepareOptions{
		Absent: Absent{Fields: []string{"Case.Language"}},
		Patches: []Patch{
			{Files: "layout", Element: "relatedLists", Pattern: "RelatedRobots", Reason: "robots"},
			{Files: "report", Element: "filter", Pattern: "<value>,", Replace: "<value>", Reason: "blank kind"},
		},
	}
}

func TestDeployWithPrepareDeploysACopy(t *testing.T) {
	f, e, src, log := preparedFixture(t, shopFiles, shopOptions())
	before := readTree(src.Workdir)
	dep := f.deploy(e, src)

	call := f.calls("project deploy start")
	if len(call) != 2 {
		t.Fatalf("want the project and the admin's access deployed: %v", call)
	}
	cwd, _, _ := strings.Cut(call[0], "|")
	if strings.HasPrefix(cwd, src.Workdir) {
		t.Errorf("deployed from the checkout, not a copy: %s", cwd)
	}
	if _, err := os.Stat(cwd); !os.IsNotExist(err) {
		t.Errorf("the copy %s must be gone after the deploy", cwd)
	}
	o := f.fake().Orgs[0]
	if o.Deployed[defaultDir+"settings/Case.settings-meta.xml"] != "" || o.Deployed[defaultDir+"objects/Case/fields/Tier__c.field-meta.xml"] == "" ||
		strings.Contains(o.Deployed[defaultDir+"layouts/Case-Case Layout.layout-meta.xml"], "RelatedRobots") {
		t.Errorf("deployed %v", o.Deployed)
	}
	if !strings.Contains(o.AdminAccess["profiles/Admin.profile"], "Case.Tier__c") {
		t.Errorf("admin access %v", o.AdminAccess)
	}
	if !maps.Equal(before, readTree(src.Workdir)) {
		t.Error("the checkout must stay as it was")
	}
	if dep.Info["prepared"] != "2 left out, 4 changed" || !strings.Contains(log.String(), "1 left out: org-wide settings") {
		t.Errorf("info %v, log\n%s", dep.Info, log)
	}
	if e.State[stateRevision] != "4" {
		t.Errorf("revision %s: the admin's access must not come back as a change", e.State[stateRevision])
	}
}

func TestDeployWithoutPrepareDeploysTheCheckout(t *testing.T) {
	f, e, src, log := preparedFixture(t, shopFiles, shopOptions())
	f.org.opts.Prepare = nil
	dep := f.deploy(e, src)
	calls := f.calls("project deploy start")
	if len(calls) != 1 || !strings.HasPrefix(calls[0], filepath.Join(src.Workdir, "sf")+"|") {
		t.Errorf("deploys %v", calls)
	}
	deployed := f.fake().Orgs[0].Deployed
	for name, text := range shopFiles {
		if deployed[defaultDir+name] != text {
			t.Errorf("%s must be deployed as it is", name)
		}
	}
	if _, ok := dep.Info["prepared"]; ok || log.Len() > 0 {
		t.Errorf("nothing may be prepared: %v, %s", dep.Info, log)
	}
	// And a retrieve overwrites, as it always did.
	f.clickIn(e.State[StateUsername], defaultDir+"settings/Case.settings-meta.xml", "clicked")
	if err := f.org.Retrieve(f.ctx, e, src.Workdir); err != nil {
		t.Fatal(err)
	}
	if got := readTree(filepath.Join(src.Workdir, "sf"))[defaultDir+"settings/Case.settings-meta.xml"]; got != "clicked" {
		t.Errorf("settings %q", got)
	}
}

func TestDeployKeepsTheCopyInDir(t *testing.T) {
	opts := shopOptions()
	opts.Dir = filepath.Join(t.TempDir(), "prepared")
	f, e, src, _ := preparedFixture(t, shopFiles, opts)
	f.deploy(e, src)
	os.Remove(filepath.Join(src.Workdir, "sf", defaultDir, "objects/Case/fields/Tier__c.field-meta.xml"))
	f.deploy(e, src)
	tree := readTree(filepath.Join(opts.Dir, e.Name))
	if tree["sfdx-project.json"] == "" || tree[defaultDir+"objects/Case/fields/Tier__c.field-meta.xml"] != "" {
		t.Errorf("the second deploy's copy must replace the first's: %v", slices.Sorted(maps.Keys(tree)))
	}
	if !strings.Contains(tree["report.txt"], defaultDir+"settings/Case.settings-meta.xml\n") {
		t.Errorf("report.txt must name every file:\n%s", tree["report.txt"])
	}
	os.Remove(filepath.Join(opts.Dir, e.Name, "report.txt"))
	if _, err := f.org.Deploy(f.ctx, e, src); err == nil || !strings.Contains(err.Error(), "isn't a prepared copy") {
		t.Errorf("only a prepared copy may be deleted: %v", err)
	}
}

func TestRetrieveWithPreparePutsBackWhatWasLeftOut(t *testing.T) {
	f, e, src, log := preparedFixture(t, shopFiles, shopOptions())
	f.deploy(e, src)
	log.Reset()
	user := e.State[StateUsername]
	click := func(file, text string) { f.clickIn(user, defaultDir+file, text) }

	click("objects/Order/fields/Discount__c.field-meta.xml", "new")
	// Left out whole: the org's version is the scratch org's own.
	click("profiles/Admin.profile-meta.xml", meta("Profile", "<custom>false</custom>"))
	// An element changed next to the one that was taken out, and one added.
	click("layouts/Case-Case Layout.layout-meta.xml", meta("Layout", related("RelatedParts"), related("RelatedFiles"), related("RelatedVisits"), "<showHighlights>true</showHighlights>"))
	// Only touched.
	click("reports/Stock.reportFolder-meta.xml", meta("ReportFolder", share("Staff", "Group"), "<name>Stock</name>"))
	click("reports/Stock/Parts.report-meta.xml", meta("Report", "<filter>\n        <value>Bolt</value>\n    </filter>", "<name>All Parts</name>"))

	checkout := f.checkout().Workdir
	writeProject(t, filepath.Join(checkout, "sf"), shopFiles)
	want := maps.Clone(shopFiles)
	want["objects/Order/fields/Discount__c.field-meta.xml"] = "new"
	want["layouts/Case-Case Layout.layout-meta.xml"] = meta("Layout", related("RelatedParts"), related("RelatedRobots"), related("RelatedFiles"), related("RelatedVisits"), "<showHighlights>true</showHighlights>")
	want["reports/Stock/Parts.report-meta.xml"] = meta("Report", "<filter>\n        <value>,Bolt</value>\n    </filter>", "<name>All Parts</name>")

	// Twice: deploy retrieves again before it deploys what was committed,
	// and must find nothing new.
	for range 2 {
		if err := f.org.Retrieve(f.ctx, e, checkout); err != nil {
			t.Fatal(err)
		}
		got := readTree(filepath.Join(checkout, "sf", defaultDir))
		for name := range want {
			if got[name] != want[name] {
				t.Errorf("%s: got\n%s\nwant\n%s", name, got[name], want[name])
			}
		}
		if len(got) != len(want) {
			t.Errorf("files %v", slices.Sorted(maps.Keys(got)))
		}
	}
	if !strings.Contains(log.String(), "profiles/Admin.profile-meta.xml: changed or deleted in the org, but it was left out") {
		t.Errorf("the log must say what wasn't brought back:\n%s", log)
	}
	for _, c := range append(f.calls("project reset"), f.calls("project retrieve")...) {
		if !strings.HasPrefix(c, filepath.Join(checkout, "sf")+"|") && !strings.Contains(c, "--target-metadata-dir") {
			t.Errorf("retrieves belong in the checkout: %s", c)
		}
	}
}

func TestRetrieveWithPrepareRefusesToGuess(t *testing.T) {
	f, e, src, _ := preparedFixture(t, shopFiles, shopOptions())
	f.deploy(e, src)
	report := "reports/Stock/Parts.report-meta.xml"
	f.clickIn(e.State[StateUsername], defaultDir+report, meta("Report", "<filter>\n        <value>Bolt,Nut</value>\n    </filter>", "<name>Parts</name>"))
	err := f.org.Retrieve(f.ctx, e, src.Workdir)
	if err == nil || !strings.Contains(err.Error(), report) || !strings.Contains(err.Error(), "by hand") {
		t.Errorf("want an error naming the file, got %v", err)
	}
	file := filepath.Join(src.Workdir, "sf", defaultDir, report)
	if data, _ := os.ReadFile(file); string(data) != shopFiles[report] {
		t.Errorf("the file must stay as it was:\n%s", data)
	}
	// Made by hand, it's settled.
	byHand := strings.Replace(shopFiles[report], ",Bolt", ",Bolt,Nut", 1)
	os.WriteFile(file, []byte(byHand), 0o644)
	if err := f.org.Retrieve(f.ctx, e, src.Workdir); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(file); string(data) != byHand {
		t.Errorf("got\n%s", data)
	}
}

func TestCheckPrepare(t *testing.T) {
	f := newFixture(t)
	f.org.opts.Prepare = &PrepareOptions{
		LeaveOut: []LeaveOut{{Path: "force-app/x"}},
		Patches:  []Patch{{Files: "layout", Pattern: "(", Reason: "broken"}},
	}
	err := f.org.Check(f.ctx)
	for _, want := range []string{"needs a Path and a Reason", "needs Files, Element", "missing closing )"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("check must say %q: %v", want, err)
		}
	}
}

func TestAbsentFromJSON(t *testing.T) {
	var a Absent
	if err := json.Unmarshal([]byte(`{"object":["Visit"],"userPermission":["RunRobots"],"tab":["standard-Visit"]}`), &a); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(a.Objects, []string{"Visit"}) || len(a.UserPermissions) != 1 || len(a.Tabs) != 1 {
		t.Errorf("%+v", a)
	}
}
