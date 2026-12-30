package scratchorg

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// The built-in rules: what a full retrieve brings back from any org that a
// new one can't take. What's true of one org or one edition isn't here, but
// in PrepareOptions.

// leftOutKinds are kinds of metadata, by file suffix, a scratch org can't
// take as retrieved.
var leftOutKinds = map[string]string{
	"installedPackage":      "installed package: deploying it installs the package; Options.Packages does that, by version",
	"settings":              "org-wide settings: the ones the project needs go in the scratch org definition",
	"flowDefinition":        "flow definition: names a version number from the source org's history, which a new org doesn't have",
	"profilePasswordPolicy": "password policy of a profile, tied to it by a generated name",
	"profileSessionSetting": "session settings of a profile, tied to it by a generated name",
	"cleanDataService":      "Data.com service, which Salesforce owns",
	"appMenu":               "app menu: lists the source org's connected apps and Salesforce's own",
	"config":                "notification settings: name notification types of features and apps a scratch org lacks",
}

// leftOutNames are components Salesforce creates itself and doesn't let a
// deploy change, by suffix and name.
var leftOutNames = map[string]string{
	"managedContentType/cms_document":             "content type Salesforce owns, which can't be updated",
	"managedContentType/cms_image":                "content type Salesforce owns, which can't be updated",
	"managedContentType/news":                     "content type Salesforce owns, which can't be updated",
	"community/Internal Zone":                     "the Ideas zone every org starts with; deploying it needs a portal",
	"entitlementProcess/standard case":            "the case process every org starts with; it can't be updated while in use",
	"recordType/Idea.InternalIdeasIdeaRecordType": "Idea record type Salesforce owns, which can't be changed",
}

const (
	reasonProfile      = "standard profile: Salesforce owns most of its permissions (the admin's record types and custom fields are deployed separately)"
	reasonNamespace    = "owned by Salesforce or a managed package (namespace prefix)"
	reasonObject       = "standard object nobody customised, and what belongs to it: many come from features a scratch org lacks"
	reasonSharing      = "sharing rules file without rules, which a deploy refuses"
	reasonAbsent       = "what the scratch org lacks (Prepare.Absent)"
	reasonMatchingRule = "matching rule owned by a managed package"
	reasonFolderShare  = "folder share with a named user, who isn't in a scratch org"
	reasonDefaultApp   = "profile without a default app, which a new profile needs (a retrieve omits apps that weren't retrieved with it): Lightning Sales made its default"
)

// namespaced matches the name of a component in a namespace: "npsp__X",
// "standard__X". Component names can't hold two underscores themselves, only
// end in one of the suffixes (X__c), which the kinds this is used on don't.
var namespaced = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*?__[A-Za-z]`)

// belongsTo are the kinds that belong to the object their name starts with,
// and what ends the object's name.
var belongsTo = map[string]string{
	"layout": "-", "sharingRules": ".", "topicsForObjects": ".", "matchingRule": ".", "duplicateRule": ".",
}

// customParts are the parts of an object that exist only once somebody
// customised it. List views aren't: standard objects come with some.
var customParts = []string{"recordType", "validationRule", "fieldSet", "webLink", "businessProcess", "compactLayout"}

// component is what a file's path says about it.
type component struct {
	file   string
	kind   string // the suffix before "-meta.xml": "profile", "field"
	name   string // decoded; "Object.Part" for a part of an object
	object string // the object it's part of
	dir    string // the directory holding the whole component, "" if the file is all of it
}

var (
	objectPath      = regexp.MustCompile(`^((?:.*/)?objects/([^/]+))/`)
	translationPath = regexp.MustCompile(`^((?:.*/)?objectTranslations/([^/]+))/`)
	permsetPath     = regexp.MustCompile(`^((?:.*/)?permissionsets/([^/]+))/`)
	codePath        = regexp.MustCompile(`(^|/)(lwc|aura|staticresources|experiences|digitalExperiences|waveTemplates|uiBundles)/`)
)

func componentOf(file string) component {
	c := component{file: file}
	if codePath.MatchString(file) {
		return c
	}
	base, ok := strings.CutSuffix(path.Base(file), "-meta.xml")
	if !ok {
		return c
	}
	c.kind = strings.TrimPrefix(path.Ext(base), ".")
	c.name = unescape(strings.TrimSuffix(base, path.Ext(base)))
	if c.kind == "settings" && path.Base(path.Dir(file)) != "settings" {
		c.kind = "" // other types share the suffix, such as ObjectHierarchyRelationship
	}
	if m := objectPath.FindStringSubmatch(file); m != nil {
		c.dir, c.object = m[1], m[2]
		if c.kind != "object" {
			c.name = c.object + "." + c.name
		}
	} else if m := translationPath.FindStringSubmatch(file); m != nil {
		c.kind, c.dir = "objectTranslation", m[1]
		c.object = m[2]
		if i := strings.LastIndex(m[2], "-"); i > 0 {
			c.object = m[2][:i]
		}
	} else if m := permsetPath.FindStringSubmatch(file); m != nil {
		c.kind, c.name, c.dir = "permissionset", m[2], m[1] // decomposed into a file per part
	}
	return c
}

// apply works out the plan: what to leave out, then what to change in the
// rest.
func (p *plan) apply(opts PrepareOptions) error {
	absent := newAbsentSet(opts.Absent)
	var comps []component
	for _, f := range p.files {
		comps = append(comps, componentOf(f))
	}
	kept := func(f string) bool {
		return slices.ContainsFunc(opts.Keep, func(k string) bool { return under(f, k) })
	}

	// Parts with a name of their own first: they say nothing about whether
	// somebody customised the object they're on.
	reason := map[string]string{}
	item := map[string]string{} // what the report names, if not the file
	for _, c := range comps {
		if i := slices.IndexFunc(opts.LeaveOut, func(l LeaveOut) bool { return under(c.file, l.Path) }); i >= 0 {
			reason[c.file], item[c.file] = opts.LeaveOut[i].Reason, path.Clean(opts.LeaveOut[i].Path)
			continue
		}
		if kept(c.file) {
			continue
		}
		_, name, _ := strings.Cut(c.name, ".")
		switch {
		case absent.component(c):
			reason[c.file] = reasonAbsent
			if absent["object"][c.owner()] {
				item[c.file] = c.dir
			}
		case leftOutKinds[c.kind] != "":
			reason[c.file] = leftOutKinds[c.kind]
		case leftOutNames[c.kind+"/"+c.name] != "":
			reason[c.file] = leftOutNames[c.kind+"/"+c.name]
		case slices.Contains([]string{"app", "permissionset", "permissionsetgroup"}, c.kind) && namespaced.MatchString(c.name),
			slices.Contains([]string{"listView", "webLink"}, c.kind) && namespaced.MatchString(name):
			reason[c.file] = reasonNamespace
			if c.object == "" {
				item[c.file] = c.dir
			}
		}
	}

	// Standard objects nobody customised, and what belongs to them.
	customised := map[string]bool{}
	standard := map[string]bool{}
	for _, c := range comps {
		if c.object != "" && c.kind != "objectTranslation" && !strings.Contains(c.object, "__") {
			standard[c.object] = true
		}
		var custom bool
		switch {
		case kept(c.file):
			custom = true
		case reason[c.file] != "":
		case c.kind == "field":
			custom = strings.HasSuffix(c.name, "__c")
		case c.kind == "object", c.kind == "sharingRules":
			root, err := p.parse(c.file)
			if err != nil {
				return err
			}
			custom = c.kind == "object" && overridden(root) || c.kind == "sharingRules" && hasSharingRules(root)
		default:
			custom = slices.Contains(customParts, c.kind)
		}
		if custom {
			customised[c.owner()] = true
		}
	}
	for _, c := range comps {
		owner := c.owner()
		if reason[c.file] == "" && !kept(c.file) && standard[owner] && !customised[owner] {
			reason[c.file], item[c.file] = reasonObject, c.dir
		}
	}

	for _, c := range comps {
		if reason[c.file] == "" && !kept(c.file) && (c.kind == "profile" || c.kind == "sharingRules") {
			root, err := p.parse(c.file)
			if err != nil {
				return err
			}
			if c.kind == "profile" && root.child("custom") != "true" {
				reason[c.file] = reasonProfile
			} else if c.kind == "sharingRules" && !hasSharingRules(root) {
				reason[c.file] = reasonSharing
			}
		}
	}

	used := map[string]bool{}
	for _, c := range comps {
		if r := reason[c.file]; r != "" {
			data, err := os.ReadFile(filepath.Join(p.dir, filepath.FromSlash(c.file)))
			if err != nil {
				return err
			}
			p.leftOut[c.file] = data
			name := item[c.file]
			if name == "" {
				name = c.file
			}
			p.report.add(p.report.LeftOut, r, name)
			continue
		}
		if err := p.changeFile(c, opts, absent, kept(c.file), used); err != nil {
			return err
		}
	}
	for _, l := range opts.LeaveOut {
		if !slices.ContainsFunc(p.files, func(f string) bool { return under(f, l.Path) }) {
			p.report.Warnings = append(p.report.Warnings, "Prepare.LeaveOut "+l.Path+" isn't in the project")
		}
	}
	for _, k := range opts.Keep {
		if !slices.ContainsFunc(p.files, func(f string) bool { return under(f, k) }) {
			p.report.Warnings = append(p.report.Warnings, "Prepare.Keep "+k+" isn't in the project")
		}
	}
	for _, pt := range opts.Patches {
		if !used[pt.Reason] {
			p.report.Warnings = append(p.report.Warnings, "Prepare.Patches: nothing matches "+pt.Reason)
		}
	}
	return nil
}

func (p *plan) parse(file string) (*element, error) {
	data, err := os.ReadFile(filepath.Join(p.dir, filepath.FromSlash(file)))
	if err != nil {
		return nil, err
	}
	root, err := parseXML(string(data))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	return root, nil
}

// owner is the object a component is part of or belongs to, "" for none.
func (c component) owner() string {
	if c.object != "" {
		return c.object
	}
	if sep := belongsTo[c.kind]; sep != "" {
		owner, _, _ := strings.Cut(c.name, sep)
		return owner
	}
	return ""
}

func hasSharingRules(root *element) bool {
	return slices.ContainsFunc(root.children, func(e *element) bool {
		return strings.HasPrefix(e.tag, "sharing") && strings.HasSuffix(e.tag, "Rules")
	})
}

// overridden reports whether an object's actions open pages of the org's own.
func overridden(object *element) bool {
	return slices.ContainsFunc(object.children, func(e *element) bool {
		return e.tag == "actionOverrides" && e.child("content") != ""
	})
}

// changeFile applies the rules that change a file's content.
func (p *plan) changeFile(c component, opts PrepareOptions, absent absentSet, kept bool, used map[string]bool) error {
	type rule struct {
		reason string
		edits  func(string, *element) []edit
		patch  bool
	}
	var rules []rule
	if !kept {
		switch c.kind {
		case "profile", "permissionset", "mutingpermissionset":
			rules = append(rules, rule{reasonAbsent, absent.references, false})
		case "matchingRule":
			rules = append(rules, rule{reasonMatchingRule, packagedMatchingRules, false})
		case "reportFolder", "dashboardFolder":
			rules = append(rules, rule{reasonFolderShare, userShares, false})
		}
	}
	for _, pt := range opts.Patches {
		if pt.Files == c.kind {
			rules = append(rules, rule{pt.Reason, pt.edits, true})
		}
	}
	if c.kind == "profile" && !kept {
		rules = append(rules, rule{reasonDefaultApp, defaultApp, false})
	}
	if len(rules) == 0 && c.kind != "profile" { // docs has every profile, also one that's kept
		return nil
	}
	data, err := os.ReadFile(filepath.Join(p.dir, filepath.FromSlash(c.file)))
	if err != nil {
		return err
	}
	d, err := parseDocument(string(data))
	if err != nil {
		return fmt.Errorf("%s: %w", c.file, err)
	}
	changed := false
	for _, r := range rules {
		ok, err := d.change(r.edits)
		if err != nil {
			return fmt.Errorf("%s: %s: %w", c.file, r.reason, err)
		}
		if ok {
			changed = true
			p.report.add(p.report.Changed, r.reason, c.file)
			if r.patch {
				used[r.reason] = true
			}
		}
	}
	if changed || c.kind == "profile" {
		p.docs[c.file] = d
	}
	if c.kind == "profile" && !kept {
		if root, err := parseXML(d.text()); err == nil && lacksDefaultApp(root) {
			p.report.Warnings = append(p.report.Warnings, c.file+" has no default app and can't see Lightning Sales: a deploy refuses it until a Prepare.Patches entry gives it one")
		}
	}
	return nil
}

// edits finds the elements the patch changes.
func (pt Patch) edits(text string, root *element) []edit {
	re, err := pt.regexp()
	if err != nil {
		return nil // check refuses it before
	}
	var out []edit
	var walk func(e *element)
	walk = func(e *element) {
		for _, c := range e.children {
			s := text[c.start:c.end]
			switch {
			case c.tag != pt.Element || !re.MatchString(s):
				walk(c)
			case pt.Replace == "":
				out = append(out, remove(text, c))
			default:
				if n := re.ReplaceAllString(s, pt.Replace); n != s {
					out = append(out, edit{c.start, c.end, n})
				}
			}
		}
	}
	walk(root)
	return out
}

func packagedMatchingRules(text string, root *element) []edit {
	var out []edit
	for _, e := range root.children {
		if e.tag == "matchingRules" && namespaced.MatchString(e.child("fullName")) {
			out = append(out, remove(text, e))
		}
	}
	return out
}

func userShares(text string, root *element) []edit {
	var out []edit
	for _, e := range root.children {
		if e.tag == "folderShares" && e.child("sharedToType") == "User" {
			out = append(out, remove(text, e))
		}
	}
	return out
}

func lacksDefaultApp(root *element) bool {
	apps := false
	for _, e := range root.children {
		if e.tag == "applicationVisibilities" {
			apps = true
			if e.child("default") == "true" {
				return false
			}
		}
	}
	return apps
}

func defaultApp(text string, root *element) []edit {
	if !lacksDefaultApp(root) {
		return nil
	}
	for _, e := range root.children {
		if e.tag != "applicationVisibilities" || e.child("application") != "standard__LightningSales" || e.child("visible") != "true" {
			continue
		}
		for _, c := range e.children {
			if c.tag == "default" {
				return []edit{{c.start, c.end, "<default>true</default>"}}
			}
		}
	}
	return nil
}

// profileParts are the elements of profiles and permission sets that name
// something, and the child that does.
var profileParts = map[string]string{
	"agentAccesses":                       "agentName",
	"applicationVisibilities":             "application",
	"categoryGroupVisibilities":           "dataCategoryGroup",
	"classAccesses":                       "apexClass",
	"customMetadataTypeAccesses":          "name",
	"customPermissions":                   "name",
	"customSettingAccesses":               "name",
	"externalCredentialPrincipalAccesses": "externalCredentialPrincipal",
	"externalDataSourceAccesses":          "externalDataSource",
	"fieldPermissions":                    "field",
	"flowAccesses":                        "flow",
	"layoutAssignments":                   "layout",
	"loginHours":                          "",
	"loginIpRanges":                       "startAddress",
	"objectPermissions":                   "object",
	"pageAccesses":                        "apexPage",
	"recordTypeVisibilities":              "recordType",
	"tabSettings":                         "tab",
	"tabVisibilities":                     "tab",
	"userPermissions":                     "name",
}

// profileKey identifies an element of a profile. One of a kind that isn't
// known is identified by all it says. Keys sort the way profiles are written.
func profileKey(e *element) string {
	if len(e.children) == 0 {
		return e.tag
	}
	tag, ok := profileParts[e.tag]
	if !ok {
		return e.tag + "\x00" + e.canonical()
	}
	name := e.child(tag)
	if e.tag == "layoutAssignments" {
		// An object has one layout per record type: that's what a change
		// replaces.
		name, _, _ = strings.Cut(name, "-")
		name += "\x00" + e.child("recordType")
	}
	return e.tag + "\x00" + name
}

// absentSet is Absent by the child element that names each kind.
type absentSet map[string]map[string]bool

func newAbsentSet(a Absent) absentSet {
	s := absentSet{}
	for tag, names := range map[string][]string{
		"object": a.Objects, "field": a.Fields, "application": a.Applications, "tab": a.Tabs, "layout": a.Layouts,
		"recordType": a.RecordTypes, "apexClass": a.ApexClasses, "apexPage": a.ApexPages, "flow": a.Flows, "userPermission": a.UserPermissions,
	} {
		s[tag] = map[string]bool{}
		for _, n := range names {
			s[tag][n] = true
		}
	}
	return s
}

func (s absentSet) has(tag, name string) bool {
	name = unescape(name)
	if s[tag][name] {
		return true
	}
	switch tag {
	case "field", "recordType":
		object, _, _ := strings.Cut(name, ".")
		return s["object"][object]
	case "layout":
		object, _, _ := strings.Cut(name, "-")
		return s["object"][object]
	}
	return false
}

// component reports whether the component itself is absent.
func (s absentSet) component(c component) bool {
	if s["object"][c.owner()] {
		return true
	}
	switch c.kind {
	case "field", "recordType", "layout":
		return s.has(c.kind, c.name)
	case "app":
		return s.has("application", c.name)
	}
	return false
}

// references finds the elements of a profile or permission set that name
// something absent.
func (s absentSet) references(text string, root *element) []edit {
	var out []edit
	for _, e := range root.children {
		tag := profileParts[e.tag]
		kind := tag
		if e.tag == "userPermissions" {
			kind = "userPermission"
		}
		if tag == "" || s[kind] == nil {
			continue
		}
		if s.has(kind, e.child(tag)) || e.tag == "layoutAssignments" && s.has("recordType", e.child("recordType")) {
			out = append(out, remove(text, e))
		}
	}
	return out
}
