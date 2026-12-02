package cli

import (
	"context"
	"fmt"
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

	if len(os.Args) == 2 && os.Args[1] == helpLLMFlag {
		return handleHelpLLM()
	}

	findRet := cmdDefinition.FindCmdTree(os.Args[1:])

	// handling command errors / edge case.
	switch findRet.Code {
	case clicore.CmdFoundButNoArgs:
		return handleCmdFoundButNoArgs(&findRet)
	case clicore.CmdFoundAndHelpAsked:
		return handleCmdFoundAndHelpAsked(&findRet)
	case clicore.OnCmdBranchButNoArgs:
		return handleOnBranchButNoArgs(&findRet)
	case clicore.OnCmdBranchAndHelpAsked:
		return handleOnBranchAndHelpAsked(&findRet)
	case clicore.CmdNotFound:
		return handleCmdNotFound(&findRet)
	case clicore.CmdFound:
		{
		} // normal scenario handled below.
	default:
		panic("unreachable")
	}

	subcmdparser := findRet.CmdParser
	usageErr := subcmdparser.Parse(findRet.Args)

	output := clicore.NewOutput(clicore.OutputOpt{
		JSON:    *subcmdparser.GetFlag("json").(*bool),
		Debug:   *subcmdparser.GetFlag("debug").(*bool),
		Verbose: *subcmdparser.GetFlag("v").(*bool),
	})

	if usageErr != nil {
		return handleCmdError(buildMinimalOutput(), usageErr)
	}

	client, err := vit.NewClient(ctx, output.Logger, output)
	if err != nil {
		return output.Process(nil, err)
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

func handleCmdFoundButNoArgs(findRet *clicore.FindCmdResult) int {
	return buildMinimalOutput().ProcessUsageError(
		usageNoArgs, findRet.CmdParser.Usage, "command", findRet.CmdName,
	)
}

func handleCmdFoundAndHelpAsked(findRet *clicore.FindCmdResult) int {
	output := buildMinimalOutput()
	output.HumanReadableToStd(findRet.CmdParser.Usage, false)
	return clicore.ExitSuccess
}

func handleOnBranchButNoArgs(findRet *clicore.FindCmdResult) int {
	return buildMinimalOutput().ProcessUsageError(
		usageNoSubcommand, rootHelpFooter(findRet), "command", findRet.CmdName,
	)
}

func handleOnBranchAndHelpAsked(findRet *clicore.FindCmdResult) int {
	output := buildMinimalOutput()
	output.HumanReadableToStd(rootHelpFooter(findRet), false)
	return clicore.ExitSuccess
}

func handleHelpLLM() int {
	help, err := llmHelp()
	output := buildMinimalOutput()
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
	return append(findRet.Usage, "", "For agents: vit "+helpLLMFlag+" (concepts, rules and every command)")
}

func handleCmdNotFound(findRet *clicore.FindCmdResult) int {
	output := buildMinimalOutput()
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

func buildMinimalOutput() *clicore.Output {
	// minimal output use to capture basic flagset
	// to try to catch stderr/out/log related flags in case of error.
	return clicore.NewOutput(clicore.OutputOpt{
		JSON:    hasFlag(os.Args[1:], "json"),
		Debug:   hasFlag(os.Args[1:], "debug"),
		Verbose: hasFlag(os.Args[1:], "v"),
	})
}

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
