package types

import (
	"fmt"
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
