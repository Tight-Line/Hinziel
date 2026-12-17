package scratchorg

import (
	"archive/zip"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// An org doesn't return a profile the way it was deployed: it adds defaults,
// drops what it can't honour, and returns only the parts that belong to
// what is retrieved with the profile. Creating one field changes every
// profile, so nearly every retrieve brings profiles back, and taking them as
// they come would change the source's permissions.
//
// So Deploy records how the org returns the deployed profiles, retrieved
// with a fixed manifest. When a retrieve brings profiles back, they're
// retrieved again with that same manifest: what differs between those two
// was changed in the org, and only that goes into the source.

// profileRecord is how an org returned its profiles after a deploy.
type profileRecord struct {
	Revision string              `json:"revision"` // Deploy's source tracking revision
	Version  string              `json:"version"`  // API version of the manifest
	Members  map[string][]string `json:"members"`  // the manifest, by metadata type
	Profiles map[string]string   `json:"profiles"` // name → content
}

// profileRecordFile is where an org's record is kept: on the factory's host,
// because it's too large for the environment's State.
func profileRecordFile(orgID string) (string, error) {
	if orgID == "" || !filepath.IsLocal(orgID) {
		return "", fmt.Errorf("org ID %q can't name a file", orgID)
	}
	return profileRecordFileNamed(orgID[:min(15, len(orgID))])
}

func profileRecordFileNamed(name string) (string, error) {
	state := os.Getenv("XDG_STATE_HOME")
	if state == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		state = filepath.Join(home, ".local", "state")
	}
	return filepath.Join(state, "hinziel", "scratchorg", name+"-profiles.json"), nil
}

func forgetProfiles(orgID string) error {
	file, err := profileRecordFile(orgID)
	if err != nil {
		return nil // never recorded
	}
	if err := os.Remove(file); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// recordProfiles keeps how the org returns the deployed profiles. The
// project is deployed by now, so a failure is logged and doesn't fail the
// deploy; Retrieve then finds no record. shared names a record other orgs
// made from the same snapshot can use too, which is kept; "" = none.
func (o *Org) recordProfiles(ctx context.Context, orgID, shared, user, rev string, p *plan) {
	err := func() error {
		if err := forgetProfiles(orgID); err != nil {
			return err
		}
		r := profileRecord{Revision: rev, Members: p.profileMembers()}
		if len(r.Members) == 0 {
			return nil
		}
		file, err := profileRecordFile(orgID)
		if err != nil {
			return err
		}
		if r.Version, err = p.apiVersion(); err != nil {
			return err
		}
		if r.Profiles = sharedProfiles(shared, &r); r.Profiles != nil {
			return r.save(file)
		}
		if r.Profiles, err = o.fetchProfiles(ctx, user, r.Version, r.Members); err != nil {
			return err
		}
		changed, err := o.profilesChanged(ctx, user, rev, r.Members)
		if err != nil {
			return err
		}
		if changed {
			return errors.New("the org was changed at the same time")
		}
		if shared != "" {
			sharedFile, err := profileRecordFileNamed(shared)
			if err != nil {
				return err
			}
			if err := r.save(sharedFile); err != nil {
				return err
			}
		}
		return r.save(file)
	}()
	if err != nil {
		o.opts.Prepare.log(fmt.Sprintf("warning: how the org returns its profiles wasn't recorded, so until the next deploy a retrieve can't bring back all changes to them: %v\n", err))
	}
}

// profilesChanged reports whether anything a profile is made of changed after
// rev. Other changes don't count: Salesforce itself adds its default
// DigitalExperience content to an org a minute or two after creating it.
func (o *Org) profilesChanged(ctx context.Context, user, rev string, members map[string][]string) (bool, error) {
	types := slices.AppendSeq([]string{"CustomField", "RecordType"}, maps.Keys(members))
	slices.Sort(types)
	last, err := o.revision(ctx, user, types...)
	if err != nil {
		return false, err
	}
	was, err := strconv.ParseInt(rev, 10, 64)
	if err != nil {
		return false, err
	}
	now, err := strconv.ParseInt(last, 10, 64)
	return now > was, err
}

// sharedProfiles returns the profiles of the shared record, if there is one
// made with r's manifest.
func sharedProfiles(shared string, r *profileRecord) map[string]string {
	if shared == "" {
		return nil
	}
	file, err := profileRecordFileNamed(shared)
	if err != nil {
		return nil
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return nil
	}
	var s profileRecord
	if json.Unmarshal(data, &s) != nil || s.Version != r.Version || !maps.EqualFunc(s.Members, r.Members, slices.Equal) {
		return nil
	}
	return s.Profiles
}

func (r *profileRecord) save(file string) error {
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(file), filepath.Base(file)+".*.tmp") // mode 0600
	if err != nil {
		return err
	}
	_, err = tmp.Write(data)
	if err = errors.Join(err, tmp.Close()); err == nil {
		err = os.Rename(tmp.Name(), file)
	}
	if err != nil {
		os.Remove(tmp.Name())
	}
	return err
}

func readProfileRecord(orgID, rev string) (*profileRecord, error) {
	file, err := profileRecordFile(orgID)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, errors.New("this host has no record of the profiles after the last deploy")
	}
	if err != nil {
		return nil, err
	}
	var r profileRecord
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	if r.Revision != rev {
		return nil, errors.New("this host's record of the profiles is from another deploy")
	}
	return &r, nil
}

// fetchProfiles retrieves profiles with a manifest. It asks for the metadata
// format, which sf doesn't track, and runs in a project of its own, so
// neither a checkout nor its source tracking is touched.
func (o *Org) fetchProfiles(ctx context.Context, user, version string, members map[string][]string) (map[string]string, error) {
	dir, err := os.MkdirTemp("", "hinziel-profiles-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	for _, d := range []string{"force-app", "out"} {
		if err := os.Mkdir(filepath.Join(dir, d), 0o700); err != nil {
			return nil, err
		}
	}
	project, err := json.Marshal(map[string]any{
		"packageDirectories": []map[string]any{{"path": "force-app", "default": true}}, "sourceApiVersion": version,
	})
	if err != nil {
		return nil, err
	}
	if err := writeFile(filepath.Join(dir, "sfdx-project.json"), string(project)); err != nil {
		return nil, err
	}
	if err := writeFile(filepath.Join(dir, "package.xml"), manifest(version, members)); err != nil {
		return nil, err
	}
	var res struct {
		Status       string `json:"status"`
		ErrorMessage string `json:"errorMessage"`
	}
	if err := o.sf(ctx, dir, &res, "project", "retrieve", "start", "--target-org", user, "--manifest", "package.xml",
		"--target-metadata-dir", "out", "--wait", o.waitMinutes()); err != nil {
		return nil, fmt.Errorf("retrieving profiles: %w", err)
	}
	if res.Status != "Succeeded" { // sf exits 0 for a retrieve the org failed
		return nil, fmt.Errorf("retrieving profiles: %s %s", res.Status, res.ErrorMessage)
	}
	z, err := zip.OpenReader(filepath.Join(dir, "out", "unpackaged.zip"))
	if err != nil {
		return nil, fmt.Errorf("retrieving profiles: %w", err)
	}
	defer z.Close()
	out := map[string]string{}
	for _, f := range z.File {
		name, ok := strings.CutSuffix(path.Base(f.Name), ".profile")
		if !ok || path.Base(path.Dir(f.Name)) != "profiles" {
			continue
		}
		r, err := f.Open()
		if err != nil {
			return nil, err
		}
		data, err := io.ReadAll(r)
		r.Close()
		if err != nil {
			return nil, fmt.Errorf("%s: %w", f.Name, err)
		}
		out[unescape(name)] = string(data)
	}
	return out, nil
}

func manifest(version string, members map[string][]string) string {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n" + `<Package xmlns="http://soap.sforce.com/2006/04/metadata">` + "\n")
	for _, t := range slices.Sorted(maps.Keys(members)) {
		b.WriteString("    <types>\n")
		for _, m := range members[t] {
			b.WriteString("        <members>")
			xml.EscapeText(&b, []byte(m))
			b.WriteString("</members>\n")
		}
		b.WriteString("        <name>" + t + "</name>\n    </types>\n")
	}
	b.WriteString("    <version>" + version + "</version>\n</Package>\n")
	return b.String()
}

// profileRefs are the elements of a profile that belong to a component: the
// component's file suffix, and the metadata type to retrieve for the profile
// to have the element. Fields and record types come with their object.
var profileRefs = map[string]struct{ kind, metadataType string }{
	"applicationVisibilities":    {"app", "CustomApplication"},
	"classAccesses":              {"cls", "ApexClass"},
	"customMetadataTypeAccesses": {"object", "CustomObject"},
	"customPermissions":          {"customPermission", "CustomPermission"},
	"customSettingAccesses":      {"object", "CustomObject"},
	"externalDataSourceAccesses": {"dataSource", "ExternalDataSource"},
	"fieldPermissions":           {"field", "CustomObject"},
	"flowAccesses":               {"flow", "Flow"},
	"layoutAssignments":          {"layout", "Layout"},
	"objectPermissions":          {"object", "CustomObject"},
	"pageAccesses":               {"page", "ApexPage"},
	"recordTypeVisibilities":     {"recordType", "CustomObject"},
	"tabVisibilities":            {"tab", "CustomTab"},
}

// member is the manifest entry an element of a profile belongs to, with the
// name as the profile spells it; "" if it belongs to none.
func member(e *element) (metadataType, name string) {
	ref, ok := profileRefs[e.tag]
	if !ok {
		return "", ""
	}
	name = e.child(profileParts[e.tag])
	if ref.kind == "field" || ref.kind == "recordType" {
		name, _, _ = strings.Cut(name, ".")
	}
	return ref.metadataType, name
}

// memberTypes are the metadata types by file suffix.
func memberTypes() map[string]string {
	out := map[string]string{}
	for _, r := range profileRefs {
		out[r.kind] = r.metadataType
	}
	return out
}

// profileMembers is the manifest to retrieve the deployed profiles with: the
// profiles, what they name, and the project's components a profile could
// name. Empty if no profile was deployed.
func (p *plan) profileMembers() map[string][]string {
	members := map[string]map[string]bool{}
	add := func(metadataType, name string) {
		if metadataType == "" || name == "" {
			return
		}
		if members[metadataType] == nil {
			members[metadataType] = map[string]bool{}
		}
		members[metadataType][name] = true
	}
	types := memberTypes()
	profiles := false
	for _, f := range p.files {
		if _, left := p.leftOut[f]; left {
			continue
		}
		c := componentOf(f)
		file := strings.TrimSuffix(path.Base(f), "-meta.xml")
		file = strings.TrimSuffix(file, path.Ext(file)) // encoded, as in a manifest
		switch {
		case isProfile(f):
			profiles = true
			add("Profile", file)
			root, err := parseXML(p.docs[f].text())
			if err != nil {
				continue // it was parsed before
			}
			for _, e := range root.children {
				add(member(e))
			}
		case c.object != "" && c.kind != "objectTranslation":
			add("CustomObject", c.object)
		default:
			add(types[c.kind], file)
		}
	}
	if !profiles {
		return nil
	}
	out := map[string][]string{}
	for t, names := range members {
		out[t] = slices.Sorted(maps.Keys(names))
	}
	return out
}

// mergeProfiles puts what changed in the org's profiles since the deploy
// into the project's. profiles is what a retrieve made of their files, which
// are back to what they were. The notes are what a person should look at.
func (o *Org) mergeProfiles(ctx context.Context, orgID, user, rev string, p *plan, profiles map[string]string) ([]string, error) {
	var notes []string
	var now map[string]string
	record, err := readProfileRecord(orgID, rev)
	if err != nil {
		notes = append(notes, fmt.Sprintf("profiles: %v, so only access to components created in the org is brought back; deploy again to record them", err))
		record = &profileRecord{}
	} else if now, err = o.fetchProfiles(ctx, user, record.Version, record.Members); err != nil {
		return nil, err
	}
	created, err := p.createdSince(record.Members)
	if err != nil {
		return nil, err
	}
	var errs []error
	for _, f := range slices.Sorted(maps.Keys(profiles)) {
		name := componentOf(f).name
		was, recorded := record.Profiles[name]
		is, there := now[name]
		if !recorded || !there {
			if len(record.Profiles) > 0 {
				notes = append(notes, f+": the org didn't return this profile right after the deploy, or doesn't now")
			}
			was, is = "", ""
		}
		merged, n, err := p.docs[f].mergeProfile(was, is, profiles[f], created)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", f, err))
			continue
		}
		for _, s := range n {
			notes = append(notes, f+": "+s)
		}
		if err := writeFile(filepath.Join(p.dir, filepath.FromSlash(f)), merged); err != nil {
			errs = append(errs, err)
		}
	}
	return notes, errors.Join(errs...)
}

// createdSince returns whether a profile's element belongs to a component
// that didn't exist at the deploy, so that all access to it is new: one the
// last retrieve added to the project, or one the project has and the
// deploy's manifest (if there is one) lacks.
func (p *plan) createdSince(members map[string][]string) (func(*element) bool, error) {
	after, err := listFiles(p.dir, p.pkgDirs)
	if err != nil {
		return nil, err
	}
	before := map[string]bool{}
	for _, f := range p.files {
		before[f] = true
	}
	types := memberTypes()
	added := map[string]bool{}   // "field/Case.Size__c"
	present := map[string]bool{} // "CustomObject/Case"
	for _, f := range after {
		c := componentOf(f)
		if c.kind == "objectTranslation" {
			continue
		}
		if !before[f] {
			added[c.kind+"/"+c.name] = true
		}
		if _, left := p.leftOut[f]; !left && types[c.kind] != "" {
			if c.object != "" {
				present["CustomObject/"+c.object] = true
			} else {
				present[types[c.kind]+"/"+c.name] = true
			}
		}
	}
	covered := map[string]bool{}
	for t, names := range members {
		for _, n := range names {
			covered[t+"/"+unescape(n)] = true
		}
	}
	return func(e *element) bool {
		metadataType, name := member(e)
		if metadataType == "" {
			return false
		}
		part := unescape(e.child(profileParts[e.tag]))
		id := metadataType + "/" + unescape(name)
		return added[profileRefs[e.tag].kind+"/"+part] ||
			metadataType == "CustomObject" && added["object/"+unescape(name)] ||
			len(members) > 0 && present[id] && !covered[id]
	}, nil
}

// mergeProfile returns the source's profile with what changed in the org
// between was and is, the profile as the org returned it after the deploy
// and as it does now, with the same manifest. Both are "" if there's nothing
// to compare. retrieved is the profile as the tracked retrieve wrote it,
// with another manifest: of it, only access to created components counts.
func (d *document) mergeProfile(was, is, retrieved string, created func(*element) bool) (string, []string, error) {
	parse := func(text string) (map[string]part, []string, error) {
		parts := map[string]part{}
		if text == "" {
			return parts, nil, nil
		}
		doc, err := parseDocument(text)
		if err != nil {
			return nil, nil, err
		}
		var keys []string
		for _, p := range doc.parts {
			k := profileKey(p.element)
			parts[k] = p
			keys = append(keys, k)
		}
		return parts, keys, nil
	}
	before, beforeKeys, err := parse(was)
	if err != nil {
		return "", nil, err
	}
	now, nowKeys, err := parse(is)
	if err != nil {
		return "", nil, err
	}
	got, gotKeys, err := parse(retrieved)
	if err != nil {
		return "", nil, err
	}

	source := slices.Clone(d.parts)
	sent := map[string]string{}
	for i, p := range source {
		sent[profileKey(p.element)] = canonicalPart(p.now)
		source[i].now = p.was
	}
	find := func(key string) int {
		return slices.IndexFunc(source, func(p part) bool { return profileKey(p.element) == key })
	}
	same := func(key string, p part) bool {
		i := find(key)
		return i >= 0 && canonicalPart(source[i].now) == p.element.canonical()
	}
	set := func(key string, p part) {
		if i := find(key); i >= 0 {
			source[i] = p
			return
		}
		i := slices.IndexFunc(source, func(q part) bool { return profileKey(q.element) > key })
		if i < 0 {
			i = len(source)
		}
		source = slices.Insert(source, i, p)
	}
	label := func(key string) string { return strings.TrimSpace(strings.ReplaceAll(key, "\x00", " ")) }

	var notes []string
	for _, k := range nowKeys {
		b, recorded := before[k]
		if recorded && b.element.canonical() == now[k].element.canonical() || same(k, now[k]) {
			continue
		}
		if find(k) >= 0 && (!recorded || !same(k, b)) {
			notes = append(notes, label(k)+": changed in the org, and taken over as the org has it, but the org already differed from the source in it after the deploy; check it")
		}
		set(k, now[k])
	}
	for _, k := range beforeKeys {
		i := find(k)
		if _, ok := now[k]; ok || i < 0 {
			continue
		}
		if source[i].element.tag != "userPermissions" {
			source = slices.Delete(source, i, i+1)
			continue
		}
		// An org doesn't list permissions that are off, and deploying a
		// profile that doesn't mention one leaves it on.
		source[i].now = strings.Replace(source[i].now, "<enabled>true</enabled>", "<enabled>false</enabled>", 1)
	}
	var unclear []string
	for _, k := range gotKeys {
		if _, ok := now[k]; ok || same(k, got[k]) || sent[k] == got[k].element.canonical() {
			continue
		}
		if created(got[k].element) {
			set(k, got[k])
		} else {
			unclear = append(unclear, label(k))
		}
	}
	if len(unclear) > 0 {
		list := strings.Join(unclear[:min(5, len(unclear))], ", ")
		if len(unclear) > 5 {
			list += ", …"
		}
		notes = append(notes, fmt.Sprintf("%d elements differ from the source, but may have since the deploy; not brought back: %s", len(unclear), list))
	}
	var b strings.Builder
	b.WriteString(d.head)
	for _, p := range source {
		b.WriteString(p.now)
	}
	return b.String() + d.tail, notes, nil
}
