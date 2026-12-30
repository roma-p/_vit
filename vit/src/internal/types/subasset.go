package types

import (
	"fmt"
	"slices"
	"strings"
)

// SubassetRule declares subassets of an asset: the files its Template matches, named Name. A template is
// a folder (ending with /: every file under it), a file, or a sequence (#### standing for the frame
// number); {var} stands for a part of one name, and Name may use the template's variables.
type SubassetRule struct {
	Name     string         `json:"name"`
	Template string         `json:"template"`
	Flags    []SubassetFlag `json:"flags,omitempty"`
}

// String writes the rule as the CLI reads it: name[flag,...]=template.
func (r SubassetRule) String() string {
	name := r.Name
	if len(r.Flags) > 0 {
		flags := make([]string, len(r.Flags))
		for i, f := range r.Flags {
			flags[i] = string(f)
		}
		name += "[" + strings.Join(flags, ",") + "]"
	}
	return name + "=" + r.Template
}

// SubassetRules are an asset's subasset rules, in order: the last one matching a file gives its subasset.
type SubassetRules []SubassetRule

// SubassetFlag marks a subasset for its readers: preview (a thumbnail to show), primary (the file to open).
type SubassetFlag string

const (
	SubassetPreview SubassetFlag = "preview"
	SubassetPrimary SubassetFlag = "primary"
)

type SubassetKind string

const (
	SubassetFolder   SubassetKind = "folder"
	SubassetFile     SubassetKind = "file"
	SubassetSequence SubassetKind = "sequence"
)

// DetectedSubasset is a subasset found in a content: its name and path resolved (a sequence's path keeps
// its ####), and for a sequence its frame range, its frame count and how many frames the range misses.
type DetectedSubasset struct {
	Name    string         `json:"name"`
	Kind    SubassetKind   `json:"kind"`
	Path    string         `json:"path"`
	Flags   []SubassetFlag `json:"flags,omitempty"`
	First   int            `json:"first,omitempty"`
	Last    int            `json:"last,omitempty"`
	Frames  int            `json:"frames,omitempty"`
	Missing int            `json:"missing,omitempty"`
}

// Describe writes the subasset on one line: name, kind, path, a sequence's range, frames and missing ones,
// its flags.
func (d DetectedSubasset) Describe() string {
	line := fmt.Sprintf("%-14s %-8s %s", d.Name, d.Kind, d.Path)
	if d.Kind == SubassetSequence {
		line += fmt.Sprintf("  %d-%d, %d frames", d.First, d.Last, d.Frames)
		if d.Missing > 0 {
			line += fmt.Sprintf(", %d missing", d.Missing)
		}
	}
	if len(d.Flags) > 0 {
		flags := make([]string, len(d.Flags))
		for i, f := range d.Flags {
			flags[i] = string(f)
		}
		line += "  [" + strings.Join(flags, ",") + "]"
	}
	return line
}

// ParseSubassetRules reads subasset rules name[flag,...]=template, separated by commas outside brackets,
// in their order. The error is plain: the caller says where the rules come from.
func ParseSubassetRules(s string) (SubassetRules, error) {
	var rules SubassetRules
	for _, item := range splitOutsideBrackets(s) {
		rule, err := ParseSubassetRule(item)
		if err != nil {
			return nil, err
		}
		rules = append(rules, rule)
	}
	return rules, nil
}

// ParseSubassetRule reads one subasset rule name[flag,...]=template; one without = or with a bracket
// unclosed is refused.
func ParseSubassetRule(item string) (SubassetRule, error) {
	left, template, ok := strings.Cut(item, "=")
	if !ok {
		return SubassetRule{}, fmt.Errorf("expected name[flags]=template, got %q", item)
	}
	name, flags, hasFlags := strings.Cut(left, "[")
	rule := SubassetRule{Name: strings.TrimSpace(name), Template: strings.TrimSpace(template)}
	if hasFlags {
		if !strings.HasSuffix(flags, "]") {
			return SubassetRule{}, fmt.Errorf("a bracket is not closed in %q", item)
		}
		for _, flag := range strings.Split(strings.TrimSuffix(flags, "]"), ",") {
			rule.Flags = append(rule.Flags, SubassetFlag(strings.TrimSpace(flag)))
		}
	}
	return rule, nil
}

// splitOutsideBrackets splits s on the commas that are not between brackets, dropping empty items.
func splitOutsideBrackets(s string) []string {
	var items []string
	depth, start := 0, 0
	for i, c := range s {
		switch {
		case c == '[':
			depth++
		case c == ']' && depth > 0:
			depth--
		case c == ',' && depth == 0:
			items = append(items, s[start:i])
			start = i + 1
		}
	}
	items = append(items, s[start:])
	return slices.DeleteFunc(items, func(item string) bool { return strings.TrimSpace(item) == "" })
}
