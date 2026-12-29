package blob

import (
	"maps"
	"slices"
	"strings"

	"vit/internal/fsutil"
	"vit/internal/types"
)

// CheckSubassetRules refuses rules with a template ParseTemplate refuses, a name using a variable its
// template has not or holding a reserved character (/ , = [ ]), or an unknown flag; and a primary rule
// (the file to open) unless it is the only one, on a file, with no variable: a commit has one primary.
func CheckSubassetRules(rules types.SubassetRules) error {
	primaries := 0
	for _, r := range rules {
		template, err := fsutil.ParseTemplate(r.Template)
		if err != nil {
			return newErrSubassetRule(err.Error(), r)
		}
		if r.Name == "" || strings.ContainsAny(r.Name, "/,=[]") {
			return newErrSubassetRule("a subasset name is not empty and holds no / , = [ ]: "+r.Name, r)
		}
		nameTemplate, err := fsutil.ParseTemplate(r.Name)
		if err != nil {
			return newErrSubassetRule(err.Error(), r)
		}
		for _, v := range nameTemplate.Vars() {
			if !slices.Contains(template.Vars(), v) {
				return newErrSubassetRule("the subasset name uses {"+v+"}, its template has not", r)
			}
		}
		for _, flag := range r.Flags {
			isKnown := flag == types.SubassetPreview || flag == types.SubassetPrimary
			if !isKnown {
				return newErrSubassetRule("a subasset flag is preview or primary: "+string(flag), r)
			}
		}
		if !slices.Contains(r.Flags, types.SubassetPrimary) {
			continue
		}
		primaries++
		if primaries > 1 {
			return newErrSubassetRule("an asset has one primary subasset at most", r)
		}
		isOneFile := kindOf(template) == types.SubassetFile && len(template.Vars()) == 0
		if !isOneFile {
			return newErrSubassetRule("the primary subasset is one file, with no variable: "+r.Template, r)
		}
	}
	return nil
}

// DetectSubassets finds the subassets of a content, the paths of its files: each file goes to the
// subasset of the last rule matching it, named and resolved from the values the file gives the template's
// variables. A sequence gathers its frames: its range, count and the frames the range misses.
func DetectSubassets(rules types.SubassetRules, paths []string) ([]types.DetectedSubasset, error) {
	templates := make([]*fsutil.Template, len(rules))
	for i, r := range rules {
		t, err := fsutil.ParseTemplate(r.Template)
		if err != nil {
			return nil, newErrSubassetRule(err.Error(), r)
		}
		templates[i] = t
	}
	byName := map[string]*types.DetectedSubasset{}
	frames := map[string]map[int]bool{}
	for _, path := range paths {
		for i := len(rules) - 1; i >= 0; i-- {
			match, isMatching := templates[i].Match(path)
			if !isMatching {
				continue
			}
			name := fsutil.Expand(rules[i].Name, match.Vars)
			if byName[name] == nil {
				byName[name] = &types.DetectedSubasset{
					Name:  name,
					Kind:  kindOf(templates[i]),
					Path:  fsutil.Expand(rules[i].Template, match.Vars),
					Flags: rules[i].Flags,
				}
				frames[name] = map[int]bool{}
			}
			if templates[i].HasFrame() {
				frames[name][match.Frame] = true
			}
			break
		}
	}
	detected := make([]types.DetectedSubasset, 0, len(byName))
	for _, name := range slices.Sorted(maps.Keys(byName)) {
		d := byName[name]
		if d.Kind == types.SubassetSequence {
			numbers := slices.Sorted(maps.Keys(frames[name]))
			d.First, d.Last, d.Frames = numbers[0], numbers[len(numbers)-1], len(numbers)
			d.Missing = d.Last - d.First + 1 - d.Frames
		}
		detected = append(detected, *d)
	}
	return detected, nil
}

// -- FILE LOCAL -------------------------------------------------------------

func kindOf(t *fsutil.Template) types.SubassetKind {
	switch {
	case t.IsFolder():
		return types.SubassetFolder
	case t.HasFrame():
		return types.SubassetSequence
	default:
		return types.SubassetFile
	}
}

func newErrSubassetRule(message string, r types.SubassetRule) error {
	return types.NewVitError(types.ErrInvalidInut, []string{message}, []any{"subasset", r.Name, "template", r.Template})
}
