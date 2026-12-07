// Command agy-contract checks the ACP protocol of the installed agy against
// what the panel reads and sends of it.
//
//	go run ./cmd/agy-contract [-agy PATH] [-snapshot FILE] [-gemini-dir DIR] [-live] [-model ID] [-json] [-write]
//
// By default it runs the fast zero-token check: spawns `agy acp` on a clean
// temporary --gemini_dir, calls initialize, session/new, session/set_config_option
// and session/close, and compares the advertised protocol, capabilities, modes,
// configOptions and Gemini models against internal/agy/contract/reference.json
// and uses.txt. No prompts are sent and no tokens are spent.
//
// With -live it also runs one low-cost turn on -model (default gemini-4-neon-low)
// to verify agent_message_chunk, usage_update, permission rejection and
// session/resume on a temporary home. -live spends tokens and runs only when
// explicitly requested.
//
// Exit code 0 when nothing the panel reads or sends is gone or changed, 1 when
// something is, 2 when agy or the snapshot could not be read.
//
// -write replaces reference.json with the pruned snapshot once the check is
// green. A failing check or a -snapshot file is never written.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"aacpanel/internal/agy/contract"
	"aacpanel/internal/webbuild"
)

const agyEnv = "AACP_AGY"

func main() {
	program := os.Getenv(agyEnv)
	if program == "" {
		program = "agy"
	}
	agyBin := flag.String("agy", program, "the agy program; "+agyEnv+" or agy from PATH")
	snapshotFile := flag.String("snapshot", "", "a saved contract snapshot JSON file to check instead of running agy")
	geminiDir := flag.String("gemini-dir", "", "temporary --gemini_dir directory; created and removed automatically when empty")
	live := flag.Bool("live", false, "also run a 1-turn live probe on -model (spends tokens)")
	model := flag.String("model", contract.DefaultLiveModel, "Gemini model id for -live")
	asJSON := flag.Bool("json", false, "the report as JSON")
	write := flag.Bool("write", false, "write the pruned snapshot as reference.json")
	flag.Parse()
	os.Exit(run(*agyBin, *snapshotFile, *geminiDir, *model, *live, *asJSON, *write))
}

func run(agyBin, snapshotFile, geminiDir, model string, live, asJSON, write bool) int {
	panel, err := contract.Panel()
	if err != nil {
		return say(2, "the contract of the panel does not read: %v", err)
	}
	if write && snapshotFile != "" {
		return say(2, "-write takes a live agy release as the reference, not a saved -snapshot file")
	}
	ref, err := contract.Reference()
	if err != nil {
		return say(2, "the reference does not read: %v", err)
	}

	var (
		cur     *contract.Snapshot
		workDir string
		tmpRoot string
	)
	if snapshotFile != "" {
		raw, err := os.ReadFile(snapshotFile)
		if err != nil {
			return say(2, "snapshot %s: %v", snapshotFile, err)
		}
		cur, err = contract.Load(raw)
		if err != nil {
			return say(2, "%v", err)
		}
	} else {
		var err error
		tmpRoot, err = os.MkdirTemp("", "agy-contract-")
		if err != nil {
			return say(2, "no temporary directory: %v", err)
		}
		defer os.RemoveAll(tmpRoot)
		workDir = filepath.Join(tmpRoot, "work")
		if geminiDir == "" {
			geminiDir = filepath.Join(tmpRoot, "gemini")
		}
		cur, err = contract.ProbeFast(context.Background(), agyBin, geminiDir, workDir)
		if err != nil {
			return say(2, "%v", err)
		}
	}

	report := contract.Check(cur, ref, panel)
	switch {
	case live && snapshotFile != "":
		report.Live = []contract.Finding{{Place: "live", Detail: "not run: -snapshot checks only the saved protocol"}}
	case live:
		liveGemini := filepath.Join(tmpRoot, "gemini-live")
		findings, err := contract.ProbeLive(context.Background(), agyBin, liveGemini, workDir, model)
		if err != nil {
			report.Live = []contract.Finding{{Place: "live", Detail: err.Error(), Red: true}}
		} else {
			report.Live = findings
		}
	default:
		report.Live = []contract.Finding{{Place: "live", Detail: "not run: pass -live to spend one turn on " + model}}
	}

	if asJSON {
		out, _ := json.MarshalIndent(report, "", "  ")
		fmt.Println(string(out))
	} else {
		fmt.Print(report.Text())
	}
	if !write {
		if report.Red() {
			return 1
		}
		return 0
	}
	if report.Red() {
		return say(1, "the reference is left as it is: the protocol check failed")
	}
	return writeReference(cur, panel, cur.Release())
}

func writeReference(cur *contract.Snapshot, panel *contract.Contract, version string) int {
	cwd, err := os.Getwd()
	if err != nil {
		return say(2, "%v", err)
	}
	root, err := webbuild.FindRoot(cwd)
	if err != nil {
		return say(2, "%v", err)
	}
	body, err := contract.Prune(cur, panel, version)
	if err != nil {
		return say(2, "the reference was not made: %v", err)
	}
	path := filepath.Join(root, contract.ReferencePath)
	if err := os.WriteFile(path, body, 0o644); err != nil {
		return say(2, "%v", err)
	}
	fmt.Fprintf(os.Stderr, "the reference is now %s: %s\n", version, path)
	return 0
}

func say(code int, format string, args ...any) int {
	fmt.Fprintf(os.Stderr, "agy-contract: "+format+"\n", args...)
	return code
}
