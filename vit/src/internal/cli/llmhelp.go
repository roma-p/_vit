package cli

import (
	_ "embed"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"vit/internal/fsutil"
)

//go:embed llmhelp.md
var llmGuide string

const helpLLMFlag = "--help-llm"

var flagKinds = map[string]string{"bool": "", "string": " <value>", "commastring": " <a,b,...>"}

// llmHelp is the guide for agents: its hand-written parts, then every command from the command tree.
func llmHelp() (string, error) {
	schema, err := rootCmd.BuildSchema()
	if err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString(llmGuide)
	b.WriteString("\n")
	for _, c := range schema.Commands {
		usage := []string{"vit", c.Command}
		for _, a := range c.Args {
			switch {
			case a.Variadic:
				usage = append(usage, fmt.Sprintf("[%s...]", a.Name))
			case a.Required:
				usage = append(usage, fmt.Sprintf("<%s>", a.Name))
			default:
				usage = append(usage, fmt.Sprintf("[%s]", a.Name))
			}
		}
		fmt.Fprintf(&b, "- `%s`: %s\n", strings.Join(usage, " "), c.Description)
		for _, a := range c.Args {
			if a.Usage != "" {
				fmt.Fprintf(&b, "  - `%s`: %s\n", a.Name, a.Usage)
			}
		}
		for _, f := range c.Flags {
			fmt.Fprintf(&b, "  - `--%s`%s: %s\n", f.Name, flagKinds[f.Type], f.Usage)
		}
	}
	return b.String(), nil
}

const skillFrontMatter = `---
name: vit
description: How to use vit, the versioning tool of this production (assets, branches, snapshots, tags, sources, products, attributes, meta). Read it before running vit commands or explaining vit to someone.
---

`

// writeSkill writes the guide as a skill (SKILL.md) and as AGENTS.md into dir.
func writeSkill(dir string) ([]string, error) {
	help, err := llmHelp()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	files := map[string]string{
		fsutil.PathOS(dir, "SKILL.md"):  skillFrontMatter + help,
		fsutil.PathOS(dir, "AGENTS.md"): help,
	}
	var written []string
	for _, path := range slices.Sorted(maps.Keys(files)) {
		if err := os.WriteFile(path, []byte(files[path]), 0o644); err != nil {
			return nil, err
		}
		written = append(written, path)
	}
	return written, nil
}
