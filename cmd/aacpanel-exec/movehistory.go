package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"

	"aacpanel/internal/executor"
)

func runMoveHistory(in io.Reader, out, errs io.Writer) int {
	if os.Geteuid() == 0 {
		fmt.Fprintln(errs, "aacpanel-exec: moving a history as root is not allowed")
		return 2
	}
	var task executor.MoveTask
	if err := json.NewDecoder(io.LimitReader(in, 1<<20)).Decode(&task); err != nil {
		fmt.Fprintf(errs, "aacpanel-exec: the move was not parsed: %v\n", err)
		return 2
	}
	if err := executor.MoveHistory(context.Background(), task); err != nil {
		fmt.Fprintf(errs, "aacpanel-exec: %v\n", err)
		return 1
	}
	fmt.Fprintln(out, "{}")
	return 0
}
