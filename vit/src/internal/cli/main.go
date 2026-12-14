package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"vit"
	"vit/internal/cli/clicore"
	"vit/internal/fsutil"
)

// Main runs the CLI and returns an exit code
func Main() int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	isSession := len(os.Args) == 2 && os.Args[1] == sessionCommand
	if isSession {
		return Session(ctx, os.Stdin, os.Stdout)
	}
	return Run(ctx, Request{Args: os.Args[1:], Stdout: os.Stdout, Stderr: os.Stderr})
}

// Run runs one command and returns its exit code. It touches no state of the process (its arguments, its
// current directory, its standard output): a session runs many at once.
func Run(ctx context.Context, r Request) int {
	if r.Dir != "" {
		ctx = fsutil.WithWorkDir(ctx, r.Dir)
	}
	if len(r.Args) == 1 && r.Args[0] == helpLLMFlag {
		return handleHelpLLM(r)
	}

	findRet := cmdDefinition.FindCmdTree(r.Args)

	// handling command errors / edge case.
	switch findRet.Code {
	case clicore.CmdFoundButNoArgs:
		return handleCmdFoundButNoArgs(r, &findRet)
	case clicore.CmdFoundAndHelpAsked:
		return handleCmdFoundAndHelpAsked(r, &findRet)
	case clicore.OnCmdBranchButNoArgs:
		return handleOnBranchButNoArgs(r, &findRet)
	case clicore.OnCmdBranchAndHelpAsked:
		return handleOnBranchAndHelpAsked(r, &findRet)
	case clicore.CmdNotFound:
		return handleCmdNotFound(r, &findRet)
	case clicore.CmdFound:
		{
		} // normal scenario handled below.
	default:
		panic("unreachable")
	}

	subcmdparser := findRet.CmdParser.Clone()
	usageErr := subcmdparser.Parse(findRet.Args)

	output := clicore.NewOutput(clicore.OutputOpt{
		JSON:    *subcmdparser.GetFlag("json").(*bool),
		Debug:   *subcmdparser.GetFlag("debug").(*bool),
		Verbose: *subcmdparser.GetFlag("v").(*bool),
		Stdout:  r.Stdout,
		Stderr:  r.Stderr,
	})

	if usageErr != nil {
		return handleCmdError(buildMinimalOutput(r), usageErr)
	}

	client := r.Client
	if client == nil {
		var err error
		if client, err = vit.NewClient(ctx, output.Logger, output); err != nil {
			return output.Process(nil, err)
		}
	} else {
		client = client.WithOutput(output.Logger, output)
	}

	cliResult, err := findRet.CmdFunc(ctx, client, subcmdparser)
	output.Logger.Debug("lock waits", "waits", fsutil.LockWaits())
	client.Dispose()
	if usageErr, ok := err.(*clicore.UsageError); ok {
		return handleCmdError(output, usageErr)
	}
	if err != nil {
		err = clicore.NewCliError(findRet.CmdName, err)
	}
	output.Paged = subcmdparser.UsePager // run func may have requested paging
	return output.Process(cliResult, err)
}

// Request is one command to run: its arguments (without the program name), the directory its relative
// paths are read from (the current directory of the process when empty), and the writers of its output.
// Client, when given, is shared with other commands: its caches outlive the command.
type Request struct {
	Args   []string
	Dir    string
	Stdout io.Writer
	Stderr io.Writer
	Client *vit.Client
}

func handleCmdFoundButNoArgs(r Request, findRet *clicore.FindCmdResult) int {
	return buildMinimalOutput(r).ProcessUsageError(
		usageNoArgs, findRet.CmdParser.Usage, "command", findRet.CmdName,
	)
}

func handleCmdFoundAndHelpAsked(r Request, findRet *clicore.FindCmdResult) int {
	output := buildMinimalOutput(r)
	output.HumanReadableToStd(findRet.CmdParser.Usage, false)
	return clicore.ExitSuccess
}

func handleOnBranchButNoArgs(r Request, findRet *clicore.FindCmdResult) int {
	return buildMinimalOutput(r).ProcessUsageError(
		usageNoSubcommand, rootHelpFooter(findRet), "command", findRet.CmdName,
	)
}

func handleOnBranchAndHelpAsked(r Request, findRet *clicore.FindCmdResult) int {
	output := buildMinimalOutput(r)
	output.HumanReadableToStd(rootHelpFooter(findRet), false)
	return clicore.ExitSuccess
}

func handleHelpLLM(r Request) int {
	help, err := llmHelp()
	output := buildMinimalOutput(r)
	if err != nil {
		return output.Process(nil, err)
	}
	output.HumanReadableToStd(strings.Split(strings.TrimSuffix(help, "\n"), "\n"), false)
	return clicore.ExitSuccess
}

func rootHelpFooter(findRet *clicore.FindCmdResult) []string {
	if findRet.CmdName != cmdDefinition.Name {
		return findRet.Usage
	}
	return append(findRet.Usage, "",
		"For agents: vit "+helpLLMFlag+" (concepts, rules and every command)",
		"For programs running many commands: vit "+sessionCommand+" (JSON-RPC on stdin, see vit "+helpLLMFlag+")",
	)
}

func handleCmdNotFound(r Request, findRet *clicore.FindCmdResult) int {
	output := buildMinimalOutput(r)
	output.Logger.Error("invalid command", "command", findRet.CmdName)
	message := append([]string{fmt.Sprintf("unknown command: %s", findRet.CmdName)}, findRet.Usage...)
	return output.ProcessUsageError(usageUnknownCommand, message, "command", findRet.CmdName)
}

func handleCmdError(output *clicore.Output, err *clicore.UsageError) int {
	output.Logger.Error(
		"invalid command",
		"command", err.Command,
		"errorType", err.ErrorType,
	)
	return output.ProcessUsageError(string(err.ErrorType), []string{err.Message}, "command", err.Command)
}

func buildMinimalOutput(r Request) *clicore.Output {
	// minimal output use to capture basic flagset
	// to try to catch stderr/out/log related flags in case of error.
	return clicore.NewOutput(clicore.OutputOpt{
		JSON:    hasFlag(r.Args, "json"),
		Debug:   hasFlag(r.Args, "debug"),
		Verbose: hasFlag(r.Args, "v"),
		Stdout:  r.Stdout,
		Stderr:  r.Stderr,
	})
}

// sessionCommand runs vit as a session: see Session.
const sessionCommand = "session"

const (
	usageNoArgs         = "NoArgs"
	usageNoSubcommand   = "NoSubcommand"
	usageUnknownCommand = "UnknownCommand"
)

func hasFlag(args []string, name string) bool {
	for _, arg := range args {
		if arg == "--" {
			return false
		}
		isFlag := strings.HasPrefix(arg, "-")
		if !isFlag {
			continue
		}
		flag := strings.TrimLeft(arg, "-")
		if flag == name || flag == name+"=true" {
			return true
		}
	}
	return false
}
