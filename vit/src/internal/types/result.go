package types

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"
)

// Result types
// These structs define the JSON structure returned by each command
// and the strings returned by the cli (using the ToStringSlice() method)
// and are used to automatically generate Python TypedDict definitions
type Result interface {
	ToStringSlice() []string
}

// EmptyResult is returned by commands that don't produce output -------------
type EmptyResult struct{}

func (r *EmptyResult) ToStringSlice() []string {
	return []string{}
}

// StringResult return a simple string ---------------------------------------
type StringResult struct {
	String string `json:"string"`
}

func (r *StringResult) ToStringSlice() []string {
	return []string{r.String}
}

// StringListResult ----------------------------------------------------------
type StringListResult struct {
	StringList []string `json:"string_list"`
}

func (r *StringListResult) ToStringSlice() []string {
	return r.StringList
}

// HistoryLogResult is the project-wide activity log (newest first) ----------
type HistoryLogResult struct {
	Entries []HistoryEntry `json:"entries"`
}

func (r *HistoryLogResult) ToStringSlice() []string {
	out := make([]string, 0, len(r.Entries))
	for i := range r.Entries {
		e := r.Entries[i]
		line := fmt.Sprintf(
			"%s  %-12s %-12s %s",
			e.Timestamp.Local().Format("2006-01-02 15:04"),
			e.User,
			e.Command,
			e.AssetPath,
		)
		if e.Details != "" {
			line += "  " + e.Details
		}
		if e.Message != "" {
			line += fmt.Sprintf("  %q", e.Message)
		}
		out = append(out, line)
	}
	return out
}

// AttrResult lists the live attributes of a tree node, sorted by key -------
type AttrResult struct {
	Path  string      `json:"path"`
	Attrs []AttrEntry `json:"attrs"`
}

type AttrEntry struct {
	Key   string    `json:"key"`
	Value string    `json:"value"`
	User  string    `json:"user"`
	TS    time.Time `json:"ts"`
}

func (r *AttrResult) ToStringSlice() []string {
	out := make([]string, 0, len(r.Attrs))
	for _, a := range r.Attrs {
		out = append(out, fmt.Sprintf("%s=%s  %s  %s", a.Key, a.Value, a.User, a.TS.Local().Format("2006-01-02 15:04")))
	}
	return out
}

type MetaResult struct {
	Ref  string                     `json:"ref"`
	Meta map[string]json.RawMessage `json:"meta"`
}

func (r *MetaResult) ToStringSlice() []string {
	keys := make([]string, 0, len(r.Meta))
	for k := range r.Meta {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		out = append(out, k+"="+string(r.Meta[k]))
	}
	return out
}

// LsResult ------------------------------------------------------------------
type LsResult struct {
	Kind        string            `json:"kind"` // "dir" | "asset" | "object" | "subasset" | "folder" | "file" | "path"
	Path        string            `json:"path"`
	AbsPath     string            `json:"abs_path,omitempty"` // an object or a part of one: its path in the object's presented folder
	Children    []LsChild         `json:"children,omitempty"`
	Branches    []string          `json:"branches,omitempty"`
	TagFamilies []LsTagFamily     `json:"tag_families,omitempty"`
	Mount       string            `json:"mount,omitempty"`     // asset: the name of its mount, none for master
	Classes     ClassRules        `json:"classes,omitempty"`   // asset: its class rules
	Subassets   SubassetRules     `json:"subassets,omitempty"` // asset: its subasset rules
	Object      *LsObject         `json:"object,omitempty"`
	Subasset    *DetectedSubasset `json:"subasset,omitempty"` // subasset: a part of an object, ref#name
	Entries     []LsEntry         `json:"entries,omitempty"`  // folder: a folder of an object, ref::path
	File        *LsFile           `json:"file,omitempty"`     // file: a file of an object, ref::path
}

// LsEntry is a file or a folder of a folder of an object.
type LsEntry struct {
	Name  string `json:"name"`
	IsDir bool   `json:"is_dir,omitempty"`
	Size  int64  `json:"size,omitempty"`
}

// LsFile is a file of an object: its size, path relative to the object's folder, subasset and class.
type LsFile struct {
	Path     string           `json:"path"`
	Size     int64            `json:"size"`
	Subasset string           `json:"subasset,omitempty"`
	Class    string           `json:"class"`
	Policy   VersioningPolicy `json:"policy"`
}

type LsChild struct {
	Name  string `json:"name"`
	Type  string `json:"type"`            // "dir" | "asset"
	Mount string `json:"mount,omitempty"` // asset: the name of its mount, none for master
}

type LsTagFamily struct {
	Family string `json:"family"`
	Latest string `json:"latest"` // highest version name in the family (may be "")
}

type LsObject struct {
	Ref           *Ref   `json:"ref"`
	WorkspacePath string `json:"workspace_path,omitempty"`
	Mount         string `json:"mount,omitempty"` // the name of its asset's mount, none for master
	// Subassets are the object's: a commit's or a tag's recorded, a branch's detected when asked.
	Subassets []DetectedSubasset `json:"subassets,omitempty"`
	Author    string             `json:"author"`
	Timestamp time.Time          `json:"timestamp"`
	Size      int64              `json:"size"`
	// Dependencies is the object's forward graph: both its sources (inputs it
	// consumes) and its products (outputs it produces into).
	Dependencies *DepGraph `json:"dependencies,omitempty"`
	// UsedBy is the downstream dataflow closure: objects that consume this one,
	// transitively, crossing products (the consumers of what it produced).
	UsedBy []*Ref `json:"used_by,omitempty"`
	// ProducedBy names the origin objects that declare this asset as a product
	// output (the inverse of a forward product edge); direct, not transitive.
	ProducedBy []*Ref `json:"produced_by,omitempty"`
	// Lineage is the provenance of the object and of what it consumes: who
	// produced each of them, and transitively what those producers consumed and
	// who produced that. Computed on demand, never cached.
	Lineage *DepGraph `json:"lineage,omitempty"`
}

func (r *LsResult) ToStringSlice() []string {
	switch r.Kind {
	case "dir":
		out := make([]string, 0, len(r.Children))
		for _, c := range r.Children {
			switch {
			case c.Type == "dir":
				out = append(out, c.Name+"/")
			case c.Mount != "":
				out = append(out, c.Name+"  ["+c.Mount+"]")
			default:
				out = append(out, c.Name)
			}
		}
		return out
	case "asset":
		out := make([]string, 0, len(r.Branches)+len(r.TagFamilies)+1)
		if r.Mount != "" {
			out = append(out, "mount   "+r.Mount)
		}
		if len(r.Classes) > 0 {
			rules := make([]string, len(r.Classes))
			for i, rule := range r.Classes {
				rules[i] = rule.Pattern + "=" + rule.Class
			}
			out = append(out, "classes "+strings.Join(rules, ", "))
		}
		if len(r.Subassets) > 0 {
			rules := make([]string, len(r.Subassets))
			for i, rule := range r.Subassets {
				rules[i] = rule.String()
			}
			out = append(out, "subassets "+strings.Join(rules, ", "))
		}
		for _, b := range r.Branches {
			out = append(out, "branch  "+b)
		}
		for _, f := range r.TagFamilies {
			line := "tag     " + f.Family
			if f.Latest != "" {
				line += "  (latest: " + f.Latest + ")"
			}
			out = append(out, line)
		}
		return out
	case "path":
		return []string{r.AbsPath}
	case "subasset":
		s := r.Subasset
		out := []string{r.Path, "  kind   : " + string(s.Kind), "  path   : " + orRelative(r.AbsPath, s.Path)}
		if s.Kind == SubassetSequence {
			frames := fmt.Sprintf("  frames : %d-%d, %d frames", s.First, s.Last, s.Frames)
			if s.Missing > 0 {
				frames += fmt.Sprintf(", %d missing", s.Missing)
			}
			out = append(out, frames)
		}
		if len(s.Flags) > 0 {
			flags := make([]string, len(s.Flags))
			for i, f := range s.Flags {
				flags[i] = string(f)
			}
			out = append(out, "  flags  : "+strings.Join(flags, ","))
		}
		return out
	case "folder":
		out := make([]string, 0, len(r.Entries))
		for _, e := range r.Entries {
			if e.IsDir {
				out = append(out, e.Name+"/")
				continue
			}
			out = append(out, fmt.Sprintf("%-24s %s", e.Name, humanSize(e.Size)))
		}
		return out
	case "file":
		f := r.File
		out := []string{r.Path, "  path     : " + orRelative(r.AbsPath, f.Path), "  size     : " + humanSize(f.Size)}
		if f.Subasset != "" {
			out = append(out, "  subasset : "+f.Subasset)
		}
		return append(out, fmt.Sprintf("  class    : %s (%s)", f.Class, f.Policy))
	case "object":
		o := r.Object
		if o == nil {
			return nil
		}
		out := []string{o.Ref.SnapshotPath()}
		if o.WorkspacePath != "" {
			out = append(out, fmt.Sprintf("  path   : %s", o.WorkspacePath))
		}
		if o.Mount != "" {
			out = append(out, fmt.Sprintf("  mount  : %s", o.Mount))
		}
		if len(o.Subassets) > 0 {
			out = append(out, "  subassets:")
			for _, s := range o.Subassets {
				out = append(out, "    "+s.Describe())
			}
		}
		out = append(out,
			fmt.Sprintf("  author : %s", o.Author),
			fmt.Sprintf("  date   : %s", o.Timestamp.Local().Format("2006-01-02 15:04")),
			fmt.Sprintf("  size   : %s", humanSize(o.Size)),
		)
		if o.Dependencies != nil {
			if hasDepOfType(o.Dependencies, o.Ref, AssetDependencySource) {
				out = append(out, "  sources:")
				appendSourceTree(&out, o.Dependencies, o.Ref, 1)
			}
			if hasDepOfType(o.Dependencies, o.Ref, AssetDependencyProduct) {
				out = append(out, "  products:")
				appendProductList(&out, o.Dependencies, o.Ref)
			}
		}
		if len(o.ProducedBy) > 0 {
			out = append(out, "  produced by:")
			for _, r := range o.ProducedBy {
				out = append(out, "    "+r.RelativePath())
			}
		}
		if o.Lineage != nil {
			out = append(out, "  lineage:")
			for i := range o.Lineage.Edges {
				e := o.Lineage.Edges[i]
				if e.Type == AssetDependencyProduct {
					out = append(out, fmt.Sprintf("    %s\t<- %s",
						e.Provider.RelativePath(), e.Consumer.RelativePath()))
				}
			}
		}
		if len(o.UsedBy) > 0 {
			out = append(out, "  used by:")
			for _, r := range o.UsedBy {
				out = append(out, "    "+r.RelativePath())
			}
		}
		return out
	}
	return nil
}

// hasDepOfType reports whether cur has at least one forward edge of the given type.
func hasDepOfType(g *DepGraph, cur *Ref, t AssetDependencyType) bool {
	for i := range g.Edges {
		if g.Edges[i].Type == t && sameRefObject(g.Edges[i].Consumer, cur) {
			return true
		}
	}
	return false
}

// appendProductList renders an object's products flat (non-recursive): a product
// is an output the object produces into, not a tree to descend.
func appendProductList(out *[]string, g *DepGraph, cur *Ref) {
	for i := range g.Edges {
		e := g.Edges[i]
		if e.Type != AssetDependencyProduct || !sameRefObject(e.Consumer, cur) {
			continue
		}
		// Provider = the produced version (a pinned commit, or the live target
		// branch on a branch head); nil = nothing produced for this version.
		target := "(not produced)"
		if e.Provider != nil {
			target = e.Provider.RelativePath()
		} else if e.RefSpec != nil {
			target = e.RefSpec.RelativePath() + " (not produced)"
		}
		*out = append(*out, fmt.Sprintf("    %s\t-> %s", e.Name, target))
	}
}

func appendSourceTree(out *[]string, g *DepGraph, cur *Ref, depth int) {
	if depth > 32 { // safety net (cycles are rejected at source-add)
		return
	}
	for i := range g.Edges {
		e := g.Edges[i]
		if e.Type != AssetDependencySource || !sameRefObject(e.Consumer, cur) {
			continue
		}
		spec := "?"
		if e.RefSpec != nil {
			spec = e.RefSpec.RelativePath()
		}
		// <name> :: <requested spec> -> <resolved>   (tabs for column alignment)
		*out = append(*out, fmt.Sprintf("%s%s\t:: %s\t-> %s",
			strings.Repeat("  ", depth+1), e.Name, spec, resolvedLabel(e.Provider)))
		appendSourceTree(out, g, e.Provider, depth+1)
	}
}

func resolvedLabel(r *Ref) string {
	switch r.RefType {
	case RefTypeCommit:
		return "commit=" + r.CommitID
	case RefTypeTag:
		if r.TagName != "" {
			return "name=" + r.TagName
		}
		return "tag=" + r.TagFamily
	case RefTypeBranch:
		return "branch=" + r.BranchName
	default:
		return r.ObjectPath()
	}
}

func sameRefObject(a, b *Ref) bool {
	return a.RepoUID == b.RepoUID && a.AssetPath == b.AssetPath && a.ObjectPath() == b.ObjectPath()
}

func orRelative(abs, rel string) string {
	if abs != "" {
		return abs
	}
	return rel
}

func humanSize(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "KMGTPE"[exp])
}

// StatusResult --------------------------------------------------------------

type StatusResult ChangeRecord

func (c *StatusResult) HasChange() bool { return (*ChangeRecord)(c).HasChange() }

func (c *StatusResult) ToStringSlice() []string {
	if !c.HasChange() {
		return []string{"Branch clean, no change to commit"}
	}

	var ret []string
	if len(c.Dependencies) > 0 {
		ret = append(ret, "* dependencies:")
		for _, d := range c.Dependencies {
			ret = append(ret, fmt.Sprintf("%s %s %s%s", d.Change, d.Type, d.Name, dependencyChangeSides(d)))
		}
		ret = append(ret, "")
	}
	if len(c.Files) == 0 {
		return ret
	}

	var added []string
	var edited []string
	var removed []string

	var sizeAdded int64
	var sizeRemoved int64
	for _, f := range c.Files {
		switch f.Type {
		case FileChangeAdded:
			added = append(added, f.Path)
			sizeAdded += f.Size
		case FileChangeRemoved:
			removed = append(removed, f.Path)
			sizeRemoved += f.Size
		case FileChangeEdited:
			edited = append(edited, f.Path)
			sizeAdded += f.Size
		default:
			panic("unreachable")
		}
	}

	ret = append(ret, "* added:")
	ret = append(ret, added...)
	ret = append(ret, "")
	ret = append(ret, "* removed:")
	ret = append(ret, removed...)
	ret = append(ret, "")
	ret = append(ret, "* edited:")
	ret = append(ret, edited...)
	ret = append(ret, "")
	ret = append(ret, fmt.Sprintf("+ %s  - %s", humanSize(sizeAdded), humanSize(sizeRemoved)))

	// TODO: formatter for sequence!

	return ret
}

// dependencyChangeSides tells what a dependency change moved from and to.
func dependencyChangeSides(d DependencyChange) string {
	switch {
	case d.From != nil && d.To != nil:
		return ": " + d.From.RelativePath() + " -> " + d.To.RelativePath()
	case d.To != nil:
		return ": " + d.To.RelativePath()
	case d.From != nil:
		return ": " + d.From.RelativePath()
	}
	return ""
}

// Source Update Result ------------------------------------------------------

type SourcePullResult struct {
	Consumer *Ref           `json:"consumer"`
	Updates  []SourceUpdate `json:"updates"`
}

func (r *SourcePullResult) ToStringSlice() []string {
	if len(r.Updates) == 0 {
		return []string{fmt.Sprintf("No source update done on: %s", r.Consumer.RelativePath())}
	}

	ret := []string{fmt.Sprintf("source updates on: %s", r.Consumer.RelativePath())}
	for _, u := range r.Updates {
		ret = append(ret, fmt.Sprintf(
			" - %s\t: %s -> %s",
			u.Name,
			u.OldTarget.RelativePath(),
			u.NewTarget.RelativePath(),
		))
	}
	return ret
}

type SourcePushResult struct {
	Producer    *Ref                 `json:"producer"`
	Consumers   []SourcePullResult   `json:"consumers"`
	Unreachable []UnreachableReaders `json:"unreachable,omitempty"`
}

// UnreachableReaders are the assets reading the producer in a repo that cannot be reached: their
// branches were not moved.
type UnreachableReaders struct {
	Repo    string `json:"repo"`
	Readers int    `json:"readers"`
}

func (r *SourcePushResult) ToStringSlice() []string {
	var moved int
	for _, c := range r.Consumers {
		if len(c.Updates) > 0 {
			moved++
		}
	}
	var ret []string
	if moved == 0 {
		ret = append(ret, fmt.Sprintf("push %s: no consumer updated", r.Producer.RelativePath()))
	} else {
		ret = append(ret, fmt.Sprintf("push %s -> %d consumer(s) updated:", r.Producer.RelativePath(), moved))
		for _, c := range r.Consumers {
			ret = append(ret, c.ToStringSlice()...)
		}
	}
	for _, u := range r.Unreachable {
		ret = append(ret, fmt.Sprintf("  %d reader(s) in %s not reachable: not moved", u.Readers, u.Repo))
	}
	return ret
}

// Class Result ---------------------------------------------------------------

type ClassResult struct {
	Classes []AssetClass `json:"classes"`
}

func (r *ClassResult) ToStringSlice() []string {
	lines := make([]string, 0, len(r.Classes))
	for _, c := range r.Classes {
		lines = append(lines, fmt.Sprintf("%-16s %s", c.Name, c.Policy))
	}
	return lines
}

// Mount Result ---------------------------------------------------------------

type MountResult struct {
	Mounts []MountResultData `json:"mounts"`
}

type MountResultData struct {
	Mount
	Status string `json:"status"`
}

func (r *MountResult) ToStringSlice() []string {
	lines := make([]string, 0, len(r.Mounts))
	for _, m := range r.Mounts {
		line := fmt.Sprintf("%-12s %-10s %s", m.Name, m.UID, m.Path)
		if m.Status != MountOK {
			line += "  (" + m.Status + ")"
		}
		lines = append(lines, line)
	}
	return lines
}

const (
	MountOK       = "ok"
	MountMissing  = "missing"
	MountUnmarked = "unmarked"
)
