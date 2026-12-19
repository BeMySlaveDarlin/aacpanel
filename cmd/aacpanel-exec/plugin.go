package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"aacpanel/internal/executor"
	"aacpanel/internal/plugin"
)

func runPlugin(args []string, out, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "usage: aacpanel-exec plugin check <path> | new <name> | dev <path> --contour <contour>")
		return 2
	}
	switch args[0] {
	case "check":
		return runPluginCheck(args[1:], out, stderr)
	case "new":
		return runPluginNew(args[1:], out, stderr)
	case "dev":
		return runPluginDev(args[1:], out, stderr)
	default:
		fmt.Fprintf(stderr, "unknown plugin command %q (expected check, new, or dev)\n", args[0])
		return 2
	}
}

func runPluginCheck(args []string, out, stderr io.Writer) int {
	flags := flag.NewFlagSet("plugin check", flag.ContinueOnError)
	flags.SetOutput(stderr)
	timeout := flags.Duration("timeout", 15*time.Second, "per-request timeout for the plugin MCP server")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if flags.NArg() != 1 {
		fmt.Fprintln(stderr, "usage: aacpanel-exec plugin check [-timeout 15s] <path>")
		return 2
	}
	if *timeout <= 0 {
		fmt.Fprintln(stderr, "plugin check: -timeout must be positive")
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	report := plugin.Check(ctx, flags.Arg(0), plugin.CheckOptions{Timeout: *timeout})
	report.WriteText(out)
	if !report.Passed {
		return 1
	}
	return 0
}

func runPluginNew(args []string, out, stderr io.Writer) int {
	flags := flag.NewFlagSet("plugin new", flag.ContinueOnError)
	flags.SetOutput(stderr)
	dir := flags.String("dir", "", "target directory (defaults to ./<name>)")
	noBuild := flags.Bool("no-build", false, "write starter files without compiling bin/server")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if flags.NArg() != 1 {
		fmt.Fprintln(stderr, "usage: aacpanel-exec plugin new [-dir path] [-no-build] <name>")
		return 2
	}
	name := flags.Arg(0)
	targetDir := *dir
	if targetDir == "" {
		targetDir = name
	}
	if err := plugin.Scaffold(plugin.ScaffoldOptions{
		Name:  name,
		Dir:   targetDir,
		Build: !*noBuild,
	}); err != nil {
		fmt.Fprintf(stderr, "plugin new: %v\n", err)
		return 1
	}
	fmt.Fprintf(out, "created plugin %s in %s\n", name, targetDir)
	if *noBuild {
		fmt.Fprintf(out, "next: cd %s && go build -o bin/server . && aacpanel-exec plugin check .\n", targetDir)
	} else {
		fmt.Fprintf(out, "next: aacpanel-exec plugin check %s\n", targetDir)
	}
	return 0
}

// reorderDevArgs moves flags before positional arguments so both
// `plugin dev <path> --contour <name>` and `plugin dev --contour <name> <path>` work.
func reorderDevArgs(args []string) []string {
	var flagsOut, posOut []string
	valueFlags := map[string]bool{
		"-contour": true, "--contour": true,
		"-socket": true, "--socket": true,
		"-interval": true, "--interval": true,
	}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			posOut = append(posOut, args[i+1:]...)
			break
		}
		if strings.HasPrefix(arg, "-") {
			flagsOut = append(flagsOut, arg)
			if valueFlags[arg] && i+1 < len(args) {
				i++
				flagsOut = append(flagsOut, args[i])
			}
			continue
		}
		posOut = append(posOut, arg)
	}
	return append(flagsOut, posOut...)
}

func runPluginDev(args []string, out, stderr io.Writer) int {
	flags := flag.NewFlagSet("plugin dev", flag.ContinueOnError)
	flags.SetOutput(stderr)
	contour := flags.String("contour", "", "contour name (or slug/id) to expose the dev plugin on")
	socket := flags.String("socket", defaultSocket(), "path to the executor unix socket")
	interval := flags.Duration("interval", 400*time.Millisecond, "source watch poll interval")
	if err := flags.Parse(reorderDevArgs(args)); err != nil {
		return 2
	}
	if flags.NArg() != 1 || strings.TrimSpace(*contour) == "" {
		fmt.Fprintln(stderr, "usage: aacpanel-exec plugin dev <path> --contour <contour> [--socket path] [--interval 400ms]")
		return 2
	}
	if *interval <= 0 {
		fmt.Fprintln(stderr, "plugin dev: --interval must be positive")
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := executor.RunPluginDev(ctx, executor.PluginDevOptions{
		Dir:          flags.Arg(0),
		Contour:      *contour,
		Socket:       *socket,
		PollInterval: *interval,
		Out:          out,
		Err:          stderr,
	}); err != nil {
		fmt.Fprintf(stderr, "plugin dev: %v\n", err)
		return 1
	}
	return 0
}
