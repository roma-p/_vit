package fsutil

import (
	"errors"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Vit supports windows and linux / mac meaning:
// - vit shall works normally on all those platform
// - a repo build on a posix system should work on windows and vice versa.
//
// So windows "\" paths and posix "/" path has to be handled.
//
// Internally, all paths are stored as posix path in the db.
// Only converted to Os path (either windows or posix) when needed.
//
// !! Don't use path.* or filepath.* directly if an helper is defined below!!
// (for code clarity)
//
// Usage rule: every public function with a path as argument shall normalize it
// (either to Internal or OS), for safety reason. A "normalize path" guard.
// private functions trust their callers.

// --- Join --- (can also be used to convert any path to OS / Internal.

func PathInternal(parts ...string) string {
	for i, p := range parts {
		parts[i] = filepath.ToSlash(p)
	}
	return path.Join(parts...)
}

func PathOS(parts ...string) string {
	for i, p := range parts {
		parts[i] = filepath.FromSlash(p)
	}
	return filepath.Join(parts...)
}

// --- Dir ---

func DirOS(p string) string { return filepath.Dir(filepath.FromSlash(p)) }

func DirInternal(p string) string { return path.Dir(filepath.ToSlash(p)) }

// --- Base ---

func BaseOS(p string) string { return filepath.Base(filepath.FromSlash(p)) }

func BaseInternal(p string) string { return path.Base(filepath.ToSlash(p)) }

// --- Ext ---

func ExtOS(p string) string { return filepath.Ext(filepath.FromSlash(p)) }

// --- Abs ---

func AbsOS(p string) (string, error) { return filepath.Abs(filepath.FromSlash(p)) }

func IsAbsOS(p string) bool { return filepath.IsAbs(filepath.FromSlash(p)) }

// --- Split ---

func SplitInternal(p string) []string {
	p = path.Clean(filepath.ToSlash(p))
	if p == "" || p == "." || p == "/" {
		return nil
	}
	return strings.Split(strings.TrimPrefix(p, "/"), "/")
}

// --- Rel ---

func RelInternal(base, target string) (string, error) {
	rel, err := filepath.Rel(filepath.FromSlash(base), filepath.FromSlash(target))
	if err != nil {
		return "", err
	}
	return filepath.ToSlash(rel), nil
}

// IsWithinOS tells whether p is dir or a path under it, both absolute OS paths.
func IsWithinOS(dir, p string) bool {
	rel, err := filepath.Rel(filepath.Clean(dir), filepath.Clean(p))
	if err != nil {
		return false
	}
	isOutside := rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel)
	return !isOutside
}

// MatchGlob tells whether the glob pattern matches the internal path p, or one of the folders holding it:
// a pattern naming a folder matches everything under it. In a segment, * is any run of characters but /
// and ? one character; a segment ** is any number of segments, none included. Both are relative.
func MatchGlob(pattern, p string) bool {
	patternSegments := globSegments(pattern)
	pathSegments := SplitInternal(p)
	for depth := 1; depth <= len(pathSegments); depth++ {
		if matchSegments(patternSegments, pathSegments[:depth]) {
			return true
		}
	}
	return false
}

// CheckGlob refuses a pattern MatchGlob cannot take: empty, absolute, holding . or .. or an empty
// segment, or a segment of bad syntax.
func CheckGlob(pattern string) error {
	if pattern == "" {
		return errors.New("an empty pattern")
	}
	if strings.HasPrefix(pattern, "/") {
		return errors.New("an absolute pattern: " + pattern)
	}
	for _, segment := range globSegments(pattern) {
		isNotASegment := segment == "" || segment == "." || segment == ".."
		if isNotASegment {
			return errors.New("a pattern holds an empty, . or .. segment: " + pattern)
		}
		if _, err := path.Match(segment, ""); err != nil {
			return errors.New("a pattern of bad syntax: " + pattern)
		}
	}
	return nil
}

// MayMatchUnder tells whether the glob pattern may match a path strictly under the folder dir: whether a
// file there could take the class of a rule of that pattern.
func MayMatchUnder(pattern, dir string) bool {
	patternSegments := globSegments(pattern)
	dirSegments := SplitInternal(dir)
	for len(patternSegments) > 0 {
		if patternSegments[0] == "**" {
			return true
		}
		if len(dirSegments) == 0 {
			return true
		}
		if isMatch, _ := path.Match(patternSegments[0], dirSegments[0]); !isMatch {
			return false
		}
		patternSegments, dirSegments = patternSegments[1:], dirSegments[1:]
	}
	return false
}

func globSegments(pattern string) []string {
	return strings.Split(strings.TrimSuffix(pattern, "/"), "/")
}

func matchSegments(pattern, segments []string) bool {
	for len(pattern) > 0 {
		if pattern[0] == "**" {
			for skipped := 0; skipped <= len(segments); skipped++ {
				if matchSegments(pattern[1:], segments[skipped:]) {
					return true
				}
			}
			return false
		}
		if len(segments) == 0 {
			return false
		}
		if isMatch, _ := path.Match(pattern[0], segments[0]); !isMatch {
			return false
		}
		pattern, segments = pattern[1:], segments[1:]
	}
	return len(segments) == 0
}

// Template is a parsed path template: segments of literal text, {var} (a part of one name) and #### (a
// frame number, at least as many digits as #), relative to an asset's root; a folder template ends with /.
type Template struct {
	text     string
	segments []*regexp.Regexp
	vars     []string // in order of appearance in each segment, repeats included
	isFolder bool
	hasFrame bool
}

// TemplateMatch is what a path gives a template: its variables' values and, for a sequence, its frame.
type TemplateMatch struct {
	Vars  map[string]string
	Frame int
}

var templateVarPattern = regexp.MustCompile(`^[a-z0-9_]+$`)

// ParseTemplate parses a path template, refusing one empty, absolute, holding . or .. or an empty
// segment, with a brace unclosed or a variable not made of a-z, 0-9 and _, or a #### twice, in a folder
// name or in a folder template.
func ParseTemplate(text string) (*Template, error) {
	if text == "" || strings.HasPrefix(text, "/") {
		return nil, errors.New("an empty or absolute template: " + text)
	}
	t := &Template{text: text, isFolder: strings.HasSuffix(text, "/")}
	names := strings.Split(strings.TrimSuffix(text, "/"), "/")
	for i, name := range names {
		isNotAName := name == "" || name == "." || name == ".."
		if isNotAName {
			return nil, errors.New("a template holds an empty, . or .. name: " + text)
		}
		isFileName := i == len(names)-1 && !t.isFolder
		pattern, err := t.parseName(name, isFileName)
		if err != nil {
			return nil, errors.New(err.Error() + ": " + text)
		}
		t.segments = append(t.segments, pattern)
	}
	return t, nil
}

// Vars returns the template's variables, each once, in order of appearance.
func (t *Template) Vars() []string {
	var vars []string
	for _, v := range t.vars {
		if !slices.Contains(vars, v) {
			vars = append(vars, v)
		}
	}
	return vars
}

func (t *Template) IsFolder() bool { return t.isFolder }
func (t *Template) HasFrame() bool { return t.hasFrame }
func (t *Template) String() string { return t.text }

// Match tells whether the internal path p matches the template, a folder template matching every path
// under it; the variables appearing twice must have the same value.
func (t *Template) Match(p string) (TemplateMatch, bool) {
	names := SplitInternal(p)
	isUnderTheFolder := t.isFolder && len(names) > len(t.segments)
	isTheFile := !t.isFolder && len(names) == len(t.segments)
	if !isUnderTheFolder && !isTheFile {
		return TemplateMatch{}, false
	}
	match := TemplateMatch{Vars: map[string]string{}}
	at := 0
	for i, segment := range t.segments {
		groups := segment.FindStringSubmatch(names[i])
		if groups == nil {
			return TemplateMatch{}, false
		}
		for _, name := range segment.SubexpNames()[1:] {
			value := groups[segment.SubexpIndex(name)]
			if name == "frame" {
				match.Frame, _ = strconv.Atoi(value)
				continue
			}
			v := t.vars[at]
			at++
			if previous, isSet := match.Vars[v]; isSet && previous != value {
				return TemplateMatch{}, false
			}
			match.Vars[v] = value
		}
	}
	return match, true
}

// Expand replaces the {var} of text by their values in vars.
func Expand(text string, vars map[string]string) string {
	for name, value := range vars {
		text = strings.ReplaceAll(text, "{"+name+"}", value)
	}
	return text
}

func (t *Template) parseName(name string, isFileName bool) (*regexp.Regexp, error) {
	var pattern strings.Builder
	pattern.WriteString("^")
	for i := 0; i < len(name); {
		switch {
		case name[i] == '{':
			end := strings.IndexByte(name[i:], '}')
			if end < 0 {
				return nil, errors.New("a brace is not closed")
			}
			v := name[i+1 : i+end]
			if !templateVarPattern.MatchString(v) {
				return nil, errors.New("a variable is made of a-z, 0-9 and _: {" + v + "}")
			}
			t.vars = append(t.vars, v)
			pattern.WriteString(`(?P<v` + strconv.Itoa(len(t.vars)) + `>.+?)`)
			i += end + 1
		case name[i] == '#':
			width := len(name[i:]) - len(strings.TrimLeft(name[i:], "#"))
			if !isFileName || t.hasFrame {
				return nil, errors.New("#### stands once, in a file name")
			}
			t.hasFrame = true
			pattern.WriteString(`(?P<frame>\d{` + strconv.Itoa(width) + `,})`)
			i += width
		default:
			end := strings.IndexAny(name[i:], "{#")
			if end < 0 {
				end = len(name) - i
			}
			pattern.WriteString(regexp.QuoteMeta(name[i : i+end]))
			i += end
		}
	}
	pattern.WriteString("$")
	return regexp.Compile(pattern.String())
}
