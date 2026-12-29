package types

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
)

// An asset is stored with its distinct dependencies in one table: each object's dependencies are
// indices into it, and a row is compact (["s", "<asset><object>", "<object>", "<commit if not the
// resolved one>"]) when that round-trips, the full object otherwise.

type assetDoc struct {
	AssetUID  string                                        `json:"asset-uid"`
	Mount     string                                        `json:"mount,omitempty"`
	Classes   ClassRules                                    `json:"classes,omitempty"`
	Subassets SubassetRules                                 `json:"subassets,omitempty"`
	Table     *dependencyTable                              `json:"dependency_table,omitempty"`
	Commits   map[string]*commitDoc                         `json:"commits"`
	Branches  map[string]*commitDoc                         `json:"branches"`
	Tags      map[TagFamily]map[SiteUID]map[TagName]*tagDoc `json:"tags,omitempty"`
}

type dependencyTable struct {
	Repo string            `json:"repo,omitempty"`
	Site string            `json:"site,omitempty"`
	Rows []json.RawMessage `json:"rows"`
}

type commitFields AssetCommit
type tagFields AssetTag

type commitDoc struct {
	commitFields
	Dependencies map[string]json.RawMessage `json:"dependencies,omitempty"`
}

type tagDoc struct {
	tagFields
	Dependencies map[string]json.RawMessage `json:"dependencies,omitempty"`
}

var depTypeCodes = map[AssetDependencyType]string{AssetDependencySource: "s", AssetDependencyProduct: "p"}

func (a Asset) MarshalJSON() ([]byte, error) {
	enc := newDependencyEncoder(&a)
	doc := assetDoc{
		AssetUID:  a.AssetUID,
		Mount:     a.Mount,
		Classes:   a.Classes,
		Subassets: a.Subassets,
		Commits:   map[string]*commitDoc{},
		Branches:  map[string]*commitDoc{},
	}
	for id, c := range a.Commits {
		doc.Commits[id] = &commitDoc{commitFields(*c), enc.indices(c.Dependencies)}
	}
	for name, c := range a.Branches {
		doc.Branches[name] = &commitDoc{commitFields(*c), enc.indices(c.Dependencies)}
	}
	for fam, bySite := range a.Tags {
		for site, byName := range bySite {
			for name, t := range byName {
				if doc.Tags == nil {
					doc.Tags = map[TagFamily]map[SiteUID]map[TagName]*tagDoc{}
				}
				if doc.Tags[fam] == nil {
					doc.Tags[fam] = map[SiteUID]map[TagName]*tagDoc{}
				}
				if doc.Tags[fam][site] == nil {
					doc.Tags[fam][site] = map[TagName]*tagDoc{}
				}
				doc.Tags[fam][site][name] = &tagDoc{tagFields(*t), enc.indices(t.Dependencies)}
			}
		}
	}
	if enc.err != nil {
		return nil, enc.err
	}
	if len(enc.table.Rows) > 0 {
		doc.Table = &enc.table
	}
	return json.Marshal(doc)
}

func (a *Asset) UnmarshalJSON(b []byte) error {
	var doc assetDoc
	strict := json.NewDecoder(bytes.NewReader(b))
	strict.DisallowUnknownFields()
	if err := strict.Decode(&doc); err != nil {
		return err
	}
	dec := dependencyDecoder{table: doc.Table}
	*a = Asset{
		AssetUID:  doc.AssetUID,
		Mount:     doc.Mount,
		Classes:   doc.Classes,
		Subassets: doc.Subassets,
		Commits:   map[string]*AssetCommit{},
		Branches:  map[string]*AssetCommit{},
	}
	for id, c := range doc.Commits {
		a.Commits[id] = dec.commit(c)
	}
	for name, c := range doc.Branches {
		a.Branches[name] = dec.commit(c)
	}
	for fam, bySite := range doc.Tags {
		for site, byName := range bySite {
			for name, t := range byName {
				tag := AssetTag(t.tagFields)
				tag.Dependencies = dec.dependencies(t.Dependencies)
				a.SetTag(fam, site, name, &tag)
			}
		}
	}
	return dec.err
}

type dependencyEncoder struct {
	table dependencyTable
	index map[string]int // dependency key -> row
	err   error
}

func newDependencyEncoder(a *Asset) *dependencyEncoder {
	repos, sites := map[string]int{}, map[string]int{}
	count := func(deps AssetDependencies) {
		for _, d := range deps {
			if d.RefSpec != nil {
				repos[d.RefSpec.RepoUID]++
				if d.RefSpec.RefType == RefTypeTag {
					sites[d.RefSpec.Site]++
				}
			}
		}
	}
	for _, c := range a.Commits {
		count(c.Dependencies)
	}
	for _, c := range a.Branches {
		count(c.Dependencies)
	}
	for _, bySite := range a.Tags {
		for _, byName := range bySite {
			for _, t := range byName {
				count(t.Dependencies)
			}
		}
	}
	return &dependencyEncoder{table: dependencyTable{Repo: mostCommon(repos), Site: mostCommon(sites)}, index: map[string]int{}}
}

func dependencyKey(d *AssetDependency) string {
	ref := func(r *Ref) string {
		if r == nil {
			return "-"
		}
		return strings.Join([]string{
			r.RepoUID,
			r.AssetPath,
			string(r.RefType),
			r.BranchName,
			r.TagFamily,
			r.TagName,
			r.Site,
			r.CommitID}, "\x00",
		)
	}
	return strings.Join([]string{string(d.Type), ref(d.RefSpec), ref(d.RefResolved), d.Commit}, "\x01")
}

func (e *dependencyEncoder) indices(deps AssetDependencies) map[string]json.RawMessage {
	if len(deps) == 0 {
		return nil
	}
	out := make(map[string]json.RawMessage, len(deps))
	for name, d := range deps {
		key := dependencyKey(d)
		i, ok := e.index[key]
		if !ok {
			row, err := e.row(d)
			if err != nil {
				e.err = err
				return nil
			}
			i = len(e.table.Rows)
			e.index[key] = i
			e.table.Rows = append(e.table.Rows, row)
		}
		out[name] = json.RawMessage(fmt.Sprint(i))
	}
	return out
}

func (e *dependencyEncoder) row(d *AssetDependency) (json.RawMessage, error) {
	if code, ok := depTypeCodes[d.Type]; ok && d.RefSpec != nil && d.RefResolved != nil {
		row := []string{code, e.ref(d.RefSpec, ""), e.ref(d.RefResolved, d.RefSpec.AssetPath)}
		if d.Commit != d.RefResolved.CommitID {
			row = append(row, d.Commit)
		}
		b, err := json.Marshal(row)
		if err != nil {
			return nil, err
		}
		dec := dependencyDecoder{table: &e.table}
		if back := dec.row(b); dec.err == nil && reflect.DeepEqual(back, d) {
			return b, nil
		}
	}
	return json.Marshal(d)
}

func (e *dependencyEncoder) ref(r *Ref, sameAsset string) string {
	s := r.ObjectPath()
	if r.AssetPath != sameAsset {
		s = r.AssetPath + s
	}
	if (r.RefType == RefTypeTag && r.Site != e.table.Site) || (r.RefType != RefTypeTag && r.Site != "") {
		s += "@site=" + r.Site
	}
	return s
}

type dependencyDecoder struct {
	table *dependencyTable
	rows  map[int]*AssetDependency
	err   error
}

func (d *dependencyDecoder) commit(c *commitDoc) *AssetCommit {
	commit := AssetCommit(c.commitFields)
	commit.Dependencies = d.dependencies(c.Dependencies)
	return &commit
}

func (d *dependencyDecoder) dependencies(raw map[string]json.RawMessage) AssetDependencies {
	if len(raw) == 0 {
		return nil
	}
	deps := make(AssetDependencies, len(raw))
	for name, v := range raw {
		var i int
		if json.Unmarshal(v, &i) != nil {
			deps[name] = d.row(v)
			continue
		}
		if d.table == nil || i < 0 || i >= len(d.table.Rows) {
			d.err = fmt.Errorf("dependency %s: no row %s in the dependency table", name, v)
			return nil
		}
		if d.rows == nil {
			d.rows = map[int]*AssetDependency{}
		}
		dep, ok := d.rows[i]
		if !ok {
			dep = d.row(d.table.Rows[i])
			d.rows[i] = dep
		}
		deps[name] = cloneDependency(dep)
	}
	return deps
}

func (d *dependencyDecoder) row(b json.RawMessage) *AssetDependency {
	var row []string
	if json.Unmarshal(b, &row) != nil {
		var dep AssetDependency
		if err := json.Unmarshal(b, &dep); err != nil {
			d.err = err
		}
		return &dep
	}
	if len(row) < 3 {
		d.err = fmt.Errorf("short dependency row %s", b)
		return &AssetDependency{}
	}
	var typ AssetDependencyType
	for t, code := range depTypeCodes {
		if code == row[0] {
			typ = t
		}
	}
	spec := d.ref(row[1], "")
	resolved := d.ref(row[2], spec.AssetPath)
	dep := &AssetDependency{Type: typ, RefSpec: spec, RefResolved: resolved, Commit: resolved.CommitID}
	if len(row) > 3 {
		dep.Commit = row[3]
	}
	return dep
}

func (d *dependencyDecoder) ref(s, sameAsset string) *Ref {
	r := &Ref{RepoUID: d.table.Repo}
	if rest, site, ok := strings.Cut(s, "@site="); ok {
		s, r.Site = rest, site
	} else if strings.Contains(s, "@tag=") {
		r.Site = d.table.Site
	}
	asset, object, _ := strings.Cut(s, "@")
	if asset == "" {
		asset = sameAsset
	}
	r.AssetPath = asset
	kind, value, _ := strings.Cut(object, "=")
	r.RefType = RefType(kind)
	switch r.RefType {
	case RefTypeBranch:
		r.BranchName = value
	case RefTypeCommit:
		r.CommitID = value
	case RefTypeTag:
		family, name, named := strings.Cut(value, "@name=")
		r.TagFamily = family
		if named {
			r.TagName = name
		}
	}
	return r
}

func cloneDependency(d *AssetDependency) *AssetDependency {
	c := *d
	if d.RefSpec != nil {
		spec := *d.RefSpec
		c.RefSpec = &spec
	}
	if d.RefResolved != nil {
		resolved := *d.RefResolved
		c.RefResolved = &resolved
	}
	return &c
}

func mostCommon(counts map[string]int) string {
	best, n := "", 0
	for k, c := range counts {
		if c > n || (c == n && k < best) {
			best, n = k, c
		}
	}
	return best
}
