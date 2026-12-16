package scratchorg

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// PrepareOptions turn on preparing the project before it's deployed, for
// metadata retrieved in full from an org that was built by clicking. Such a
// retrieve also brings back what a new org can't take: org-wide settings,
// standard profiles, Salesforce's own apps, objects nobody customised. Deploy
// then deploys a copy without those, and the source stays what was retrieved.
//
// The rules that hold for any org are built in (prepare_rules.go has each
// with its reason). What depends on one org, its edition and its features is
// given here. Paths are relative to the project (the directory holding
// sfdx-project.json), with slashes, and name a file or a whole directory.
//
// The rules are a starting point, not a guarantee: read the report, and
// build an org from nothing to prove the result.
type PrepareOptions struct {
	// Absent is what the project names and the scratch org doesn't have.
	Absent Absent
	// LeaveOut are further paths to leave out.
	LeaveOut []LeaveOut
	// Keep are paths the built-in rules must leave alone.
	Keep []string
	// Patches are further changes inside files.
	Patches []Patch
	// Dir is where the copy is kept for a person to look at, in a directory
	// named after the environment, with the full report in report.txt. Each
	// deploy replaces it. It must be outside the project's package
	// directories. "" = a temporary directory, removed after the deploy.
	Dir string
	// Log gets a summary of every deploy's changes, and what Retrieve
	// didn't bring back; nil = standard error.
	Log io.Writer
}

// Absent lists components of Salesforce's own, by API name, that the source
// org has and a scratch org lacks, because they come with an edition or a
// feature. Profiles and permission sets name them, and one missing name
// fails the whole profile. Those references are taken out, and so are the
// components themselves where the project holds them. An absent object takes
// its fields, layouts and record types along.
type Absent struct {
	Objects         []string `json:"object,omitempty"`
	Fields          []string `json:"field,omitempty"`       // Object.Field
	Applications    []string `json:"application,omitempty"` // standard__Name
	Tabs            []string `json:"tab,omitempty"`         // standard-Name
	Layouts         []string `json:"layout,omitempty"`      // Object-Layout Name
	RecordTypes     []string `json:"recordType,omitempty"`  // Object.RecordType
	ApexClasses     []string `json:"apexClass,omitempty"`
	ApexPages       []string `json:"apexPage,omitempty"`
	Flows           []string `json:"flow,omitempty"`
	UserPermissions []string `json:"userPermission,omitempty"`
}

// LeaveOut is a file or directory to leave out, and why.
type LeaveOut struct {
	Path, Reason string
}

// Patch changes elements inside files of one kind. Elements named Element,
// at any depth, whose XML matches Pattern are removed; with Replace set, the
// matches in them are replaced instead.
type Patch struct {
	// Files is the files' suffix without "-meta.xml": "layout", "report",
	// "reportType".
	Files string
	// Element is the element's tag, such as "relatedLists".
	Element string
	// Pattern is a regular expression; "." also matches a line break.
	Pattern string
	// Replace may use $1 for Pattern's groups.
	Replace string
	Reason  string
}

// Report is what Prepare left out or changed, by reason.
type Report struct {
	LeftOut map[string][]string // reason → files, or directories left out whole
	Changed map[string][]string // reason → files
	// Warnings are what needs a person: a profile the deploy will refuse, or
	// options that match nothing.
	Warnings []string
}

func (r *Report) add(m map[string][]string, reason, item string) {
	if !slices.Contains(m[reason], item) {
		m[reason] = append(m[reason], item)
	}
}

// count counts each file once, however many reasons it has.
func count(m map[string][]string) int {
	items := map[string]bool{}
	for _, group := range m {
		for _, i := range group {
			items[i] = true
		}
	}
	return len(items)
}

// Summary is the report's counts, one line per reason.
func (r *Report) Summary() string { return r.format(false) }

// String is the whole report.
func (r *Report) String() string { return r.format(true) }

func (r *Report) totals() string {
	return fmt.Sprintf("%d left out, %d changed", count(r.LeftOut), count(r.Changed))
}

func (r *Report) format(items bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "prepared for a scratch org: %s\n", r.totals())
	for _, s := range []struct {
		title  string
		groups map[string][]string
	}{{"left out", r.LeftOut}, {"changed", r.Changed}} {
		reasons := slices.SortedFunc(maps.Keys(s.groups), func(a, b string) int {
			if d := len(s.groups[b]) - len(s.groups[a]); d != 0 {
				return d
			}
			return strings.Compare(a, b)
		})
		for _, reason := range reasons {
			fmt.Fprintf(&b, "%5d %s: %s\n", len(s.groups[reason]), s.title, reason)
			if items {
				for _, i := range slices.Sorted(slices.Values(s.groups[reason])) {
					fmt.Fprintf(&b, "        %s\n", i)
				}
			}
		}
	}
	for _, w := range r.Warnings {
		fmt.Fprintf(&b, "warning: %s\n", w)
	}
	return b.String()
}

// Prepare copies the Salesforce DX project in dir to dst, which must not
// exist or be empty, without what a scratch org can't take. The admin
// profile's access, which Deploy deploys separately, is in
// hinziel-admin-access. Deploy does all this by itself when Options.Prepare
// is set; call Prepare to see the result without an org. It never writes to
// dir.
func Prepare(dir, dst string, opts PrepareOptions) (*Report, error) {
	p, err := newPlan(dir, opts)
	if err != nil {
		return nil, err
	}
	if err := p.write(dst); err != nil {
		return nil, err
	}
	if _, err := p.writeAdminAccess(dst); err != nil {
		return nil, err
	}
	return p.report, nil
}

// plan is what preparing a project changes: worked out from the source,
// written into a copy by Deploy, and undone by Retrieve in what it brought
// back.
type plan struct {
	dir     string
	pkgDirs []string
	files   []string             // every file in the package directories
	leftOut map[string][]byte    // file → its content
	docs    map[string]*document // file → its content as changed; every profile is in here
	report  *Report
}

func newPlan(dir string, opts PrepareOptions) (*plan, error) {
	if err := opts.check(); err != nil {
		return nil, err
	}
	p := &plan{dir: dir, leftOut: map[string][]byte{}, docs: map[string]*document{},
		report: &Report{LeftOut: map[string][]string{}, Changed: map[string][]string{}}}
	var err error
	if p.pkgDirs, err = packageDirs(dir); err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for _, d := range p.pkgDirs {
		if !filepath.IsLocal(filepath.FromSlash(d)) {
			return nil, fmt.Errorf("package directory %s is outside the project", d)
		}
		err := filepath.WalkDir(filepath.Join(dir, filepath.FromSlash(d)), func(name string, e fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if e.IsDir() {
				if slices.Contains([]string{".git", ".sf", ".sfdx", "node_modules"}, e.Name()) {
					return fs.SkipDir
				}
				return nil
			}
			rel, err := filepath.Rel(dir, name)
			if err != nil {
				return err
			}
			if rel = filepath.ToSlash(rel); !seen[rel] {
				seen[rel] = true
				p.files = append(p.files, rel)
			}
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("package directory %s: %w", d, err)
		}
	}
	if err := p.apply(opts); err != nil {
		return nil, err
	}
	return p, nil
}

func (o *PrepareOptions) log(text string) {
	w := o.Log
	if w == nil {
		w = os.Stderr
	}
	io.WriteString(w, text)
}

func (o *PrepareOptions) check() error {
	var errs []error
	for _, l := range o.LeaveOut {
		if l.Path == "" || l.Reason == "" {
			errs = append(errs, fmt.Errorf("Prepare.LeaveOut %q needs a Path and a Reason", l.Path))
		}
	}
	for _, p := range o.Patches {
		if p.Files == "" || p.Element == "" || p.Pattern == "" || p.Reason == "" {
			errs = append(errs, fmt.Errorf("Prepare.Patches: %q needs Files, Element, Pattern and Reason", p.Reason))
		}
		if _, err := p.regexp(); err != nil {
			errs = append(errs, fmt.Errorf("Prepare.Patches: %q: %w", p.Reason, err))
		}
	}
	return errors.Join(errs...)
}

func (p *Patch) regexp() (*regexp.Regexp, error) { return regexp.Compile("(?s:" + p.Pattern + ")") }

// under reports whether file is p or in the directory p.
func under(file, p string) bool {
	p = strings.TrimSuffix(path.Clean(p), "/")
	return file == p || strings.HasPrefix(file, p+"/")
}

// write makes the copy: the package directories as changed, and the files
// of the project that sf reads with them.
func (p *plan) write(dst string) error {
	abs, err := filepath.Abs(dst)
	if err != nil {
		return err
	}
	for _, d := range p.pkgDirs {
		src, err := filepath.Abs(filepath.Join(p.dir, filepath.FromSlash(d)))
		if err != nil {
			return err
		}
		if rel, err := filepath.Rel(src, abs); err == nil && filepath.IsLocal(rel) {
			return fmt.Errorf("the prepared copy %s can't be inside the package directory %s", dst, d)
		}
	}
	if entries, err := os.ReadDir(dst); err == nil && len(entries) > 0 {
		return fmt.Errorf("%s isn't empty", dst)
	}
	extra, err := p.projectFiles()
	if err != nil {
		return err
	}
	for _, d := range p.pkgDirs {
		// sf refuses a project whose package directory doesn't exist.
		if err := os.MkdirAll(filepath.Join(dst, filepath.FromSlash(d)), 0o755); err != nil {
			return err
		}
	}
	for _, f := range append(extra, p.files...) {
		if _, ok := p.leftOut[f]; ok {
			continue
		}
		var data []byte
		if d := p.docs[f]; d != nil {
			data = []byte(d.text())
		} else if data, err = os.ReadFile(filepath.Join(p.dir, filepath.FromSlash(f))); err != nil {
			return err
		}
		to := filepath.Join(dst, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(to, data, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// projectFiles are the files outside the package directories that change
// what sf deploys: the project file, .forceignore, the project's own sf
// configuration, and the files sfdx-project.json replaces text with.
func (p *plan) projectFiles() ([]string, error) {
	data, err := os.ReadFile(filepath.Join(p.dir, "sfdx-project.json"))
	if err != nil {
		return nil, err
	}
	var project struct {
		Replacements []struct {
			File string `json:"replaceWithFile"`
		} `json:"replacements"`
	}
	if err := json.Unmarshal(data, &project); err != nil {
		return nil, fmt.Errorf("sfdx-project.json: %w", err)
	}
	names := []string{"sfdx-project.json", ".forceignore", ".sf/config.json"}
	for _, r := range project.Replacements {
		if filepath.IsLocal(filepath.FromSlash(r.File)) {
			names = append(names, path.Clean(filepath.ToSlash(r.File)))
		}
	}
	var out []string
	for _, n := range names {
		if fileInfo, err := os.Stat(filepath.Join(p.dir, filepath.FromSlash(n))); err == nil && fileInfo.Mode().IsRegular() && !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	return out, nil
}

// adminAccessDir is where a prepared copy holds the admin profile's access,
// as a metadata package of its own.
const adminAccessDir = "hinziel-admin-access"

// writeAdminAccess writes the part of the admin profile the org's own user
// needs into dst, and reports whether there is any. Standard profiles are
// left out, and without it that user, whom Setup loads data as, can't use the
// project's record types or see most of its custom fields.
func (p *plan) writeAdminAccess(dst string) (bool, error) {
	i := slices.IndexFunc(p.files, func(f string) bool {
		_, left := p.leftOut[f]
		return left && path.Base(f) == "Admin.profile-meta.xml"
	})
	if i < 0 {
		return false, nil
	}
	text := string(p.leftOut[p.files[i]])
	root, err := parseXML(text)
	if err != nil {
		return false, fmt.Errorf("%s: %w", p.files[i], err)
	}
	deployed := map[string]bool{}
	for _, f := range p.files {
		if _, left := p.leftOut[f]; !left {
			if c := componentOf(f); c.kind == "field" || c.kind == "recordType" {
				deployed[c.kind+"/"+c.name] = true
			}
		}
	}
	var parts strings.Builder
	for _, e := range root.children {
		var kind string
		switch e.tag {
		case "fieldPermissions":
			kind = "field"
		case "recordTypeVisibilities":
			kind = "recordType"
		default:
			continue
		}
		name := unescape(e.child(kind))
		_, part, _ := strings.Cut(name, ".")
		if kind == "field" && !strings.HasSuffix(part, "__c") {
			continue
		}
		// A package's are in the org although the project doesn't hold them.
		if deployed[kind+"/"+name] || namespaced.MatchString(strings.TrimSuffix(part, "__c")) {
			parts.WriteString("    " + text[e.start:e.end] + "\n")
		}
	}
	if parts.Len() == 0 {
		return false, nil
	}
	const head = `<?xml version="1.0" encoding="UTF-8"?>` + "\n"
	const ns = `xmlns="http://soap.sforce.com/2006/04/metadata"`
	dir := filepath.Join(dst, adminAccessDir)
	if err := writeFile(filepath.Join(dir, "profiles", "Admin.profile"),
		head+"<Profile "+ns+">\n    <custom>false</custom>\n"+parts.String()+"</Profile>\n"); err != nil {
		return false, err
	}
	version, err := p.apiVersion()
	if err != nil {
		return false, err
	}
	return true, writeFile(filepath.Join(dir, "package.xml"),
		head+"<Package "+ns+">\n    <types>\n        <members>Admin</members>\n        <name>Profile</name>\n    </types>\n    <version>"+version+"</version>\n</Package>\n")
}

// apiVersion is the project's, or one that knows everything the admin's
// access uses.
func (p *plan) apiVersion() (string, error) {
	var project struct {
		Version string `json:"sourceApiVersion"`
	}
	data, err := os.ReadFile(filepath.Join(p.dir, "sfdx-project.json"))
	if err != nil {
		return "", err
	}
	if err := json.Unmarshal(data, &project); err != nil {
		return "", fmt.Errorf("sfdx-project.json: %w", err)
	}
	if project.Version == "" {
		return "60.0", nil
	}
	return project.Version, nil
}

// unescape decodes a name as metadata files and their names spell it
// ("Layout %281%29").
func unescape(name string) string {
	if s, err := url.PathUnescape(name); err == nil {
		return s
	}
	return name
}

// restore undoes the plan in what a retrieve wrote into the project. The org
// never had what the copy left out, so its version of these files says
// nothing about the source's: they go back to what they were. A changed file
// keeps the org's changes and gets back what was taken out of it. The notes
// are changes in the org that weren't brought back.
func (p *plan) restore() ([]string, error) {
	var notes []string
	var errs []error
	for _, f := range slices.Sorted(maps.Keys(p.leftOut)) {
		name := filepath.Join(p.dir, filepath.FromSlash(f))
		now, err := os.ReadFile(name)
		if err == nil && string(now) == string(p.leftOut[f]) {
			continue
		}
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
			continue
		}
		if err := writeFile(name, string(p.leftOut[f])); err != nil {
			errs = append(errs, err)
			continue
		}
		notes = append(notes, f+": changed in the org, but it was left out of the deploy; kept as it was")
	}
	for _, f := range slices.Sorted(maps.Keys(p.docs)) {
		name := filepath.Join(p.dir, filepath.FromSlash(f))
		d := p.docs[f]
		was := d.original()
		now, err := os.ReadFile(name)
		if errors.Is(err, fs.ErrNotExist) || string(now) == was {
			continue // deleted in the org, or not retrieved
		}
		var merged string
		if err == nil {
			var n []string
			if strings.HasSuffix(f, ".profile-meta.xml") {
				merged, n, err = d.mergeProfile(string(now))
			} else {
				merged, err = d.merge(string(now))
			}
			for _, s := range n {
				notes = append(notes, f+": "+s)
			}
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w; the file is as it was before: make the org's change in it by hand, and commit it", f, err))
			merged = was
		}
		if err := writeFile(name, merged); err != nil {
			errs = append(errs, err)
		}
	}
	return notes, errors.Join(errs...)
}

func writeFile(name, text string) error {
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		return err
	}
	return os.WriteFile(name, []byte(text), 0o644)
}

func (d *document) original() string {
	var b strings.Builder
	b.WriteString(d.head)
	for _, p := range d.parts {
		b.WriteString(p.was)
	}
	return b.String() + d.tail
}

// canonicalPart is a part's element without formatting, "" if it has none.
func canonicalPart(s string) string {
	e, err := parseXML(s)
	if err != nil {
		return ""
	}
	return e.canonical()
}

// merge returns the org's version of the file with the plan's changes
// undone: what was removed is put back after what it followed, and what was
// changed is changed back. It fails if the org changed the same element.
func (d *document) merge(org string) (string, error) {
	o, err := parseDocument(org)
	if err != nil {
		return "", err
	}
	type entry struct{ text, canonical string }
	var got []entry
	for _, p := range o.parts {
		got = append(got, entry{p.now, p.element.canonical()})
	}
	same := len(got) > 0
	var sent []string
	for _, p := range d.parts {
		if c := canonicalPart(p.now); c != "" {
			sent = append(sent, c)
		}
	}
	for i := range got {
		same = same && len(sent) == len(got) && got[i].canonical == sent[i]
	}
	if same {
		return d.original(), nil // only deployed, not changed
	}
	at := -1 // where the part before this one is in got
	for _, p := range d.parts {
		was, now := p.element.canonical(), canonicalPart(p.now)
		find := func(c string) int {
			if i := slices.IndexFunc(got[at+1:], func(e entry) bool { return e.canonical == c }); i >= 0 {
				return at + 1 + i
			}
			return slices.IndexFunc(got, func(e entry) bool { return e.canonical == c })
		}
		i := find(now)
		switch {
		case was == now:
			if i >= 0 {
				at = i
			}
		case find(was) >= 0:
			at = find(was) // the org has it after all
		case now == "":
			at++
			got = slices.Insert(got, at, entry{p.was, was})
		case i >= 0:
			got[i] = entry{p.was, was}
			at = i
		default:
			return "", fmt.Errorf("the org changed a %q element that was also changed for the deploy", p.element.tag)
		}
	}
	var b strings.Builder
	b.WriteString(o.head)
	for _, e := range got {
		b.WriteString(e.text)
	}
	return b.String() + o.tail, nil
}

// mergeProfile merges the org's version of a profile. A retrieve returns
// only the parts of a profile that belong to what else was retrieved, so a
// part it lacks means nothing: parts are added or replaced, never removed.
// The notes are changes it left alone.
func (d *document) mergeProfile(org string) (string, []string, error) {
	o, err := parseDocument(org)
	if err != nil {
		return "", nil, err
	}
	var notes []string
	parts := slices.Clone(d.parts)
	for i := range parts {
		parts[i].now = parts[i].was
	}
	for _, p := range o.parts {
		key, known := profileKey(p.element)
		if !known {
			notes = append(notes, "a "+p.element.tag+" element retrieved from the org was not merged")
			continue
		}
		i := slices.IndexFunc(parts, func(q part) bool { k, _ := profileKey(q.element); return k == key })
		if i < 0 {
			// Profiles are sorted by element, then by what it names.
			i = slices.IndexFunc(parts, func(q part) bool { k, _ := profileKey(q.element); return k > key })
			if i < 0 {
				i = len(parts)
			}
			parts = slices.Insert(parts, i, p)
			continue
		}
		q := parts[i]
		sent := slices.IndexFunc(d.parts, func(r part) bool { return r.element == q.element })
		if sent < 0 || d.parts[sent].was == d.parts[sent].now {
			if p.element.canonical() != q.element.canonical() {
				parts[i] = p
			}
			continue
		}
		if c := canonicalPart(d.parts[sent].now); c != "" && c != p.element.canonical() && p.element.canonical() != q.element.canonical() {
			notes = append(notes, strings.ReplaceAll(key, "\x00", " ")+": changed in the org, but also changed for the deploy; kept as it was")
		}
	}
	var b strings.Builder
	b.WriteString(d.head)
	for _, p := range parts {
		b.WriteString(p.now)
	}
	return b.String() + d.tail, notes, nil
}
