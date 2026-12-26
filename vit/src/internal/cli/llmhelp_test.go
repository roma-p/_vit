package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	testutils "vit/internal/testhelpers"
)

// The steps the guide only describes in a comment, done by hand between its commands.
var llmGuideSteps = map[string]func(t *testing.T){
	"# a second disk is mounted at ../slow on every workstation:": func(t *testing.T) {
		if err := os.MkdirAll(filepath.Join("..", "slow"), 0o755); err != nil {
			t.Fatal(err)
		}
	},
	"# edit the files of shot/sh010/lgt/branches/branch-base, then:": func(t *testing.T) {
		appendFile(t, "shot/sh010/lgt/branches/branch-base/scene.hip", "edit\n")
	},
	"# render into shot/sh010/lgt/branches/branch-base/beauty, then snapshot or tag the origin": func(t *testing.T) {
		appendFile(t, "shot/sh010/lgt/branches/branch-base/beauty/beauty.1001.exr", "frame\n")
		if out, code := runVit(t, "tag", "shot/sh010/lgt@branch=base", "publish", "beauty"); code != 0 {
			t.Fatalf("tag after render: exit %d: %s", code, out)
		}
	},
}

// Every command of the guide's workflow runs on a real repository: the guide cannot state a command
// that does not work.
func TestTheGuideWorkflowRuns(t *testing.T) {
	guide, err := os.ReadFile("llmhelp.md")
	if err != nil {
		t.Fatal(err)
	}
	_, block, _ := strings.Cut(string(guide), "```sh\n")
	block, _, _ = strings.Cut(block, "```")

	dir, cleanup := testutils.TempDir(t, "vit-guide-*")
	t.Cleanup(cleanup)
	t.Chdir(dir)
	if out, code := runVit(t, "init", "repo"); code != 0 {
		t.Fatalf("init: exit %d: %s", code, out)
	}
	t.Chdir("repo")
	appendFile(t, "scene/scene.hip", "scene\n")

	for _, line := range strings.Split(block, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case line == "":
		case strings.HasPrefix(line, "#"):
			step, ok := llmGuideSteps[line]
			if !ok {
				t.Fatalf("the guide asks for a step the test does not know: %q", line)
			}
			step(t)
		default:
			args := shellWords(t, line)
			if args[0] != "vit" {
				t.Fatalf("not a vit command: %q", line)
			}
			if out, code := runVit(t, args[1:]...); code != 0 {
				t.Errorf("%s: exit %d: %s", line, code, out)
			}
		}
	}
}

func runVit(t *testing.T, args ...string) (string, int) {
	t.Helper()
	out, err := os.CreateTemp(t.TempDir(), "out")
	if err != nil {
		t.Fatal(err)
	}
	defer out.Close()
	stdout, stderr, argv := os.Stdout, os.Stderr, os.Args
	os.Stdout, os.Stderr, os.Args = out, out, append([]string{"vit"}, args...)
	code := Main()
	os.Stdout, os.Stderr, os.Args = stdout, stderr, argv
	b, _ := os.ReadFile(out.Name())
	return string(b), code
}

// shellWords splits a command line like sh: words, '...' and "..." quoting, a trailing # comment.
func shellWords(t *testing.T, line string) []string {
	var words []string
	var cur strings.Builder
	inWord := false
	for i := 0; i < len(line); i++ {
		c := line[i]
		switch {
		case c == '\'' || c == '"':
			end := strings.IndexByte(line[i+1:], c)
			if end < 0 {
				t.Fatalf("unclosed quote: %q", line)
			}
			cur.WriteString(line[i+1 : i+1+end])
			i += end + 1
			inWord = true
		case c == '#' && !inWord:
			i = len(line)
		case c == ' ' || c == '\t':
			if inWord {
				words = append(words, cur.String())
				cur.Reset()
				inWord = false
			}
		default:
			cur.WriteByte(c)
			inWord = true
		}
	}
	if inWord {
		words = append(words, cur.String())
	}
	return words
}

func appendFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(content); err != nil {
		t.Fatal(err)
	}
}

func TestLLMHelpHoldsTheGuideAndEveryCommand(t *testing.T) {
	help, err := llmHelp()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(help, llmGuide) {
		t.Fatal("the guide is not first")
	}
	schema, err := rootCmd.BuildSchema()
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range schema.Commands {
		if !strings.Contains(help, "- `vit "+c.Command) {
			t.Errorf("command %q missing from the reference", c.Command)
		}
		for _, f := range c.Flags {
			if !strings.Contains(help, "`--"+f.Name) {
				t.Errorf("flag --%s of %q missing", f.Name, c.Command)
			}
		}
	}
}

func TestTheSkillIsTheGuideWithItsHeader(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "vit")
	if _, err := writeSkill(dir); err != nil {
		t.Fatal(err)
	}
	help, err := llmHelp()
	if err != nil {
		t.Fatal(err)
	}
	skill, _ := os.ReadFile(filepath.Join(dir, "SKILL.md"))
	agents, _ := os.ReadFile(filepath.Join(dir, "AGENTS.md"))
	if string(skill) != skillFrontMatter+help || !strings.HasPrefix(string(skill), "---\nname: vit\n") {
		t.Fatal("SKILL.md is not the guide under its header")
	}
	if string(agents) != help {
		t.Fatal("AGENTS.md is not the guide")
	}
}

// Every JSON key an agent reads is snake_case.
func TestResultKeysAreSnakeCase(t *testing.T) {
	schema, err := rootCmd.BuildSchema()
	if err != nil {
		t.Fatal(err)
	}
	for typ, fields := range schema.Types {
		for key := range fields {
			if key != strings.ToLower(key) {
				t.Errorf("%s.%s is not snake_case", typ, key)
			}
		}
	}
}
