package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"aacpanel/internal/plugin"
)

func runPlugin(args []string, out, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprintln(stderr, "usage: aacpanel-exec plugin check <path> | new <name>")
		return 2
	}
	switch args[0] {
	case "check":
		return runPluginCheck(args[1:], out, stderr)
	case "new":
		return runPluginNew(args[1:], out, stderr)
	default:
		fmt.Fprintf(stderr, "unknown plugin command %q (expected check or new)\n", args[0])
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
