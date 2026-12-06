package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"

	"aacpanel/internal/launcher"
)

// runAgyUsage tells agy's quota as agy says it. What agy said is the report
// whatever it was, a failure of agy's included: the executor reads it, and
// only a request it cannot read or a report it cannot send ends this with an
// error.
func runAgyUsage(in io.Reader, out, errs io.Writer) int {
	if os.Geteuid() == 0 {
		fmt.Fprintln(errs, "aacpanel-exec: reading agy's quota as root is not allowed")
		return 2
	}
	var spec launcher.AgyUsageSpec
	if err := json.NewDecoder(io.LimitReader(in, 64<<10)).Decode(&spec); err != nil {
		fmt.Fprintf(errs, "aacpanel-exec: the request for agy's quota was not parsed: %v\n", err)
		return 2
	}
	if err := json.NewEncoder(out).Encode(launcher.AgyUsage(context.Background(), spec)); err != nil {
		fmt.Fprintf(errs, "aacpanel-exec: agy's quota was not sent: %v\n", err)
		return 1
	}
	return 0
}

// runAgyModels lists available Gemini models via `agy models` on the desktop
// bus and prints the filtered JSON report.
func runAgyModels(in io.Reader, out, errs io.Writer) int {
	if os.Geteuid() == 0 {
		fmt.Fprintln(errs, "aacpanel-exec: listing agy models as root is not allowed")
		return 2
	}
	var spec launcher.AgyModelsSpec
	if err := json.NewDecoder(io.LimitReader(in, 64<<10)).Decode(&spec); err != nil {
		fmt.Fprintf(errs, "aacpanel-exec: the request for agy's models was not parsed: %v\n", err)
		return 2
	}
	if err := json.NewEncoder(out).Encode(launcher.AgyModels(context.Background(), spec)); err != nil {
		fmt.Fprintf(errs, "aacpanel-exec: agy's models were not sent: %v\n", err)
		return 1
	}
	return 0
}
