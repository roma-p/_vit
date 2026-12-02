package cli

import (
	_ "embed"
	"fmt"
	"strings"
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
