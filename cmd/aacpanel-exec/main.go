// Command aacpanel-exec runs panel actions on the host.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/agy"
	"aacpanel/internal/checklist"
	"aacpanel/internal/executor"
	"aacpanel/internal/heavy"
	"aacpanel/internal/hook"
	"aacpanel/internal/hostcfg"
	"aacpanel/internal/launcher"
	"aacpanel/internal/mcp"
	"aacpanel/internal/observer"
	"aacpanel/internal/question"
	"aacpanel/internal/request"
	"aacpanel/internal/rundir"
	"aacpanel/internal/sessionintent"
	"aacpanel/internal/statusline"
	"aacpanel/internal/stream"
	"aacpanel/internal/termlink"
	"aacpanel/internal/toolset"
)

const defaultDocker = "unix:///var/run/docker.sock"

const defaultSelf = "aacpanel"

const actionTimeout = 90 * time.Second

func main() {
	if filepath.Base(os.Args[0]) == "cctm" {
		os.Exit(runCCTM(os.Args[1:], os.Stderr))
	}
	if len(os.Args) > 1 && os.Args[1] == "task" {
		os.Exit(runTaskInput(os.Args[2:], os.Stdin, os.Stdout, os.Stderr))
	}
	if len(os.Args) > 1 && os.Args[1] == "handoff" {
		os.Exit(runHandoff(os.Args[2:], os.Stdin, os.Stdout, os.Stderr))
	}
	if len(os.Args) > 1 && os.Args[1] == "alert" {
		os.Exit(runAlert(os.Args[2:], os.Stdin, os.Stdout, os.Stderr))
	}
	if len(os.Args) > 1 && os.Args[1] == "plugin" {
		os.Exit(runPlugin(os.Args[2:], os.Stdout, os.Stderr))
	}
	if len(os.Args) > 1 && os.Args[1] == statusline.Command {
		os.Exit(statusline.Run(os.Stdin, os.Stdout, os.Stderr))
	}
	// A hook of claude is a word and not a flag, aacpanel-exec hook <name>,
	// and it comes before the flags: its exit is the hook's, never the 2 of a
	// flag that does not parse, which would hold the session it serves.
	if len(os.Args) > 1 && os.Args[1] == hook.Command {
		os.Exit(hook.RunWithGuide(os.Args[2:], os.Stdin, os.Stdout, os.Stderr, toolset.GuideFor))
	}
	// A heavy run takes the rest of the line as its own, its flags and the
	// command after them: the executor's flags would read the command's.
	if len(os.Args) > 1 && os.Args[1] == heavy.Flag {
		os.Exit(heavy.Run(os.Args[2:], defaultSocket(), os.Stderr))
	}

	updateCodex := flag.Bool("update-codex", false, "ask the running executor to update Codex and check its protocol")
	updateClaude := flag.Bool("update-claude", false, "ask the running executor to run the scheduled Claude update and feed check")
	checkClaude := flag.Bool(strings.TrimPrefix(executor.ClaudeContractFlag, "-"), false, "check the native Claude feed in a temporary project and print its JSON report; spends tokens on Haiku")
	list := flag.Bool("list", false, "print the list of allowed actions and exit")
	socket := flag.String("socket", defaultSocket(), "path to the unix socket")
	dockerHost := flag.String("docker", defaultDocker, "docker address: unix:///... or http://host:port")
	self := flag.String("self", defaultSelf, "name of the panel container that must not be shut down from here")
	sessions := flag.Bool("sessions", false,
		"print the open claude sessions and exit")
	launch := flag.Bool("launch", false,
		"start a claude session from the task on stdin and print a JSON report. "+
			"Not a panel action: the executor calls itself here through systemd-run, "+
			"because from its own namespace a session writes no transcript")
	summary := flag.Bool("summary", false, "write a task summary from the task on stdin without keeping a conversation")
	moveHistory := flag.Bool(strings.TrimPrefix(executor.MoveFlag, "-"), false,
		"move the Claude history of a project between contours by the task on stdin. Not a panel action: the executor "+
			"calls itself here through systemd-run, because its own namespace is closed to transcripts")
	agyUsage := flag.Bool(strings.TrimPrefix(executor.AgyUsageFlag, "-"), false,
		"print agy's quota as JSON, for the data directory named on stdin. Not a panel action: the executor "+
			"calls itself here through systemd-run, because agy's sign-in is on the desktop's bus, which its namespace does not reach")
	agyModels := flag.Bool(strings.TrimPrefix(agy.ModelsFlag, "-"), false,
		"print available Gemini models as JSON, for the data directory named on stdin. Not a panel action: "+
			"runs on the desktop's bus like "+executor.AgyUsageFlag)
	window := flag.Bool("window", false,
		"open a terminal window to a live tmux session from the task on stdin. "+
			"Like -launch, it is called by the executor through systemd-run: otherwise the window "+
			"would die with its restart, and the graphical session environment would not be read")
	term := flag.Bool("term", false,
		"start a terminal of the panel from the task on stdin: a shell in tmux on the panel's own socket. "+
			"Like -launch, it is called by the executor through systemd-run: a tmux server started inside the "+
			"executor would give every shell its sandbox and die with its restart")
	hold := flag.Bool("hold", false,
		"hold a claude session on the stream protocol from the task on stdin, until it ends. "+
			"Not a panel action: the launcher starts it in place of a tmux server")
	holdAgy := flag.Bool(strings.TrimPrefix(agy.HoldFlag, "-"), false,
		"hold an agy session on the ACP protocol from the task on stdin, until it ends. "+
			"Not a panel action: the launcher starts it in its own unit under the agents slice")
	console := flag.String("console", "",
		"move a live session on the stream to tmux, without the panel: the running executor "+
			"starts it in tmux with what it was started with, and tmux attach reaches it")
	observe := flag.String(strings.TrimPrefix(observer.Flag, "-"), "",
		"run the command of the observer kept in this directory, writing its log and how it ended there. "+
			"Not a panel action: the executor starts it through systemd-run, in a unit of its own")
	serveMCP := mcpFlags(flag.CommandLine)
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "usage: aacpanel-exec [flags] | task | handoff | plugin | alert | hook | statusline | -heavy")
		flag.PrintDefaults()
	}
	flag.Parse()
	if *checkClaude {
		if err := executor.CheckClaude(os.Stdout); err != nil {
			log.Print(err)
			os.Exit(1)
		}
		return
	}

	if *updateCodex {
		runScheduledUpdate(*socket, action.CodexUpdate, "codex-update", false)
		return
	}
	if *updateClaude {
		runScheduledUpdate(*socket, action.ClaudeUpdate, "claude-update", true)
		return
	}

	if *serveMCP {
		os.Exit(runMCP(os.Stdin, os.Stdout, os.Getppid()))
	}

	if *observe != "" {
		os.Exit(runObserver(*observe))
	}

	if *hold {
		os.Exit(runHold())
	}
	if *holdAgy {
		os.Exit(runHoldAgy())
	}

	if *list {
		kinds := executor.New(executor.NewDocker(*dockerHost), *self).Kinds()
		for _, k := range kinds {
			fmt.Println(k)
		}
		if reason := shortListReason(kinds); reason != "" {
			fmt.Fprintln(os.Stderr, reason)
		}
		return
	}

	if *sessions {
		for _, c := range launcher.Open() {
			fmt.Printf("%s\t%s\tagent %d\tkonsole %d\t%s\t%s\n",
				c.Session, c.Transport, c.Agent, c.Konsole, c.Dir, c.Conversation)
		}
		return
	}

	if *console != "" {
		os.Exit(runConsole(*socket, *console, os.Stdout, os.Stderr))
	}

	if *launch {
		os.Exit(runLaunch())
	}
	if *summary {
		os.Exit(runSummary(os.Stdin, os.Stdout, os.Stderr))
	}
	if *moveHistory {
		os.Exit(runMoveHistory(os.Stdin, os.Stdout, os.Stderr))
	}
	if *agyUsage {
		os.Exit(runAgyUsage(os.Stdin, os.Stdout, os.Stderr))
	}
	if *agyModels {
		os.Exit(runAgyModels(os.Stdin, os.Stdout, os.Stderr))
	}

	if *window {
		os.Exit(runWindow())
	}

	if *term {
		os.Exit(runTerm())
	}

	if err := run(*socket, *dockerHost, *self, hostcfg.Cores); err != nil {
		log.Fatalf("aacpanel-exec: %v", err)
	}
}

func shortListReason(kinds []action.Kind) string {
	have := make(map[action.Kind]bool, len(kinds))
	for _, k := range kinds {
		have[k] = true
	}
	var sessions, windows int
	for _, k := range action.Kinds {
		switch {
		case have[k]:
		case strings.HasPrefix(string(k), "session."):
			sessions++
		case strings.HasPrefix(string(k), "window."):
			windows++
		}
	}

	switch {
	case sessions > 0:
		return fmt.Sprintf(
			"no tmux — there will be no actions over sessions and windows (%d of %d): "+
				"install tmux, restarting the executor is not needed",
			sessions+windows, len(action.Kinds))
	case windows > 0:
		return fmt.Sprintf(
			"%s is empty — there is nothing to open a window with (%s). Closing a window opened by hand "+
				"still works; the terminal command template lives in the machine description",
			terminalEnv, action.WindowOpen)
	default:
		return ""
	}
}

const terminalEnv = "AACP_TERMINAL"

func defaultSocket() string {
	return rundir.Path("aacpanel-exec", "sock")
}

// runConsole moves a session on the stream to tmux where the panel is not
// there to do it. The running executor does the move, as it does for the
// panel: it has the environment a session is started with, which a terminal
// the person typed this in does not.
func runConsole(socket, name string, out, errs io.Writer) int {
	req := action.Request{
		ID: fmt.Sprintf("console-%d", time.Now().UnixNano()), Kind: action.SessionSwitch, Target: name,
		Device: "terminal", Switch: &action.Switch{To: action.SwitchConsole},
	}
	resp, err := action.NewClient(socket, actionTimeout).Do(context.Background(), req)
	if err != nil {
		fmt.Fprintf(errs, "aacpanel-exec: %v\n"+
			"If the executor is down, start it again — sessions on the stream outlive it: "+
			"systemctl --user restart aacpanel-exec\n", err)
		return 1
	}
	if !resp.OK {
		fmt.Fprintf(errs, "aacpanel-exec: %s\n", resp.Error)
		return 1
	}
	fmt.Fprintln(out, resp.Detail)
	fmt.Fprintf(out, "tmux attach -t %s\n", name)
	return 0
}

// runHold keeps one session on the stream protocol. A signal ends it the
// gentle way: claude's input is closed, it finishes the turn and writes its
// transcript, and only a claude that does not end is stopped harder.
func runHold() int {
	if os.Geteuid() == 0 {
		fmt.Fprintln(os.Stderr, "aacpanel-exec: holding a session as root is not allowed")
		return 2
	}
	var spec stream.Spec
	if err := json.NewDecoder(os.Stdin).Decode(&spec); err != nil {
		fmt.Fprintf(os.Stderr, "aacpanel-exec: the task for the holder was not parsed: %v\n", err)
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
	defer stop()
	if err := stream.Run(ctx, spec); err != nil {
		fmt.Fprintf(os.Stderr, "aacpanel-exec: %v\n", err)
		return 1
	}
	return 0
}

// runHoldAgy keeps one agy ACP session until it ends. Signals trigger
// session/cancel and session/close before closing agy's stdin.
func runHoldAgy() int {
	if os.Geteuid() == 0 {
		fmt.Fprintln(os.Stderr, "aacpanel-exec: holding an agy session as root is not allowed")
		return 2
	}
	var spec agy.Spec
	if err := json.NewDecoder(os.Stdin).Decode(&spec); err != nil {
		fmt.Fprintf(os.Stderr, "aacpanel-exec: the task for the agy holder was not parsed: %v\n", err)
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
	defer stop()
	if err := agy.Run(ctx, spec); err != nil {
		fmt.Fprintf(os.Stderr, "aacpanel-exec: %v\n", err)
		return 1
	}
	return 0
}

// planFlag starts the same server as mcp.Flag. A session's MCP configuration
// keeps the flag it was started with, and a reconnect of the server starts the
// binary on disk with that flag: a session whose configuration names this one
// keeps the panel's tools until it ends.
const planFlag = "-plan"

// mcpFlags defines the flags that start the executor as the panel's MCP
// server; both set the one switch returned.
func mcpFlags(set *flag.FlagSet) *bool {
	on := set.Bool(strings.TrimPrefix(mcp.Flag, "-"), false,
		"serve the panel's tools over MCP on stdin and stdout to the claude that started this. "+
			"Not a panel action: the launcher names it in the MCP configuration of every session it starts")
	set.BoolVar(on, strings.TrimPrefix(planFlag, "-"), false,
		"the same as "+mcp.Flag+", for a session whose MCP configuration names this flag")
	return on
}

// runMCP serves the panel's tools to one claude, codex or agy process: its
// parent, which started it as an MCP server. When AACP_MCP_OFF=1 is set on a
// session's environment (panelTools: false), the server still speaks the
// handshake but exposes zero tools.
func runMCP(in io.Reader, out io.Writer, parent int) int {
	if os.Getenv(agy.MCPOffEnv) == "1" {
		srv := &mcp.Server{
			Bind: func() (mcp.Binding, error) {
				return mcp.Binding{}, errors.New("panel tools are disabled for this session")
			},
		}
		if err := srv.Serve(context.Background(), in, out); err != nil {
			fmt.Fprintf(os.Stderr, "aacpanel-exec: the MCP server: %v\n", err)
			return 1
		}
		return 0
	}
	checklist.Sweep(checklist.Dir(), time.Now())
	srv := toolset.Server(func() (mcp.Binding, error) { return launcher.Where(parent) })
	if launcher.IsCodex(parent) {
		dir := mcpDirectory()
		codexHome := launcher.CodexHomeOfPID(parent)
		srv = toolset.CodexServerFor(func(meta json.RawMessage) (mcp.Binding, error) {
			return launcher.CodexCaller(parent, meta)
		}, codexHome, dir)
		srv.ExtraInstructions = toolset.CodexContourRules(hostcfg.PanelURL(), codexHome, dir)
	} else if launcher.IsAgy(parent) {
		agyHome := launcher.AgyHomeOfPID(parent)
		srv = toolset.AgyServerFor(func(meta json.RawMessage) (mcp.Binding, error) {
			return launcher.AgyCaller(parent, meta)
		}, agyHome, mcpDirectory())
	}
	if err := srv.Serve(context.Background(), in, out); err != nil {
		fmt.Fprintf(os.Stderr, "aacpanel-exec: the MCP server: %v\n", err)
		return 1
	}
	return 0
}

const launchCeiling = 60 * time.Second

func runLaunch() int {
	if os.Geteuid() == 0 {
		fmt.Fprintln(os.Stderr, "aacpanel-exec: starting a session as root is not allowed")
		return 2
	}

	var spec launcher.Spec
	if err := json.NewDecoder(os.Stdin).Decode(&spec); err != nil {
		fmt.Fprintf(os.Stderr, "aacpanel-exec: the task for the launcher was not parsed: %v\n", err)
		return 2
	}

	ctx, cancel := context.WithTimeout(context.Background(), launchCeiling)
	defer cancel()

	report, err := launcher.Run(ctx, spec)
	if err != nil {
		fmt.Fprintf(os.Stderr, "aacpanel-exec: %v\n", err)
		return 1
	}
	if err := json.NewEncoder(os.Stdout).Encode(report); err != nil {
		fmt.Fprintf(os.Stderr, "aacpanel-exec: the launch report was not sent: %v\n", err)
		return 1
	}
	return 0
}

func runWindow() int {
	if os.Geteuid() == 0 {
		fmt.Fprintln(os.Stderr, "aacpanel-exec: opening a window as root is not allowed")
		return 2
	}

	var spec launcher.WindowSpec
	if err := json.NewDecoder(os.Stdin).Decode(&spec); err != nil {
		fmt.Fprintf(os.Stderr, "aacpanel-exec: the window task was not parsed: %v\n", err)
		return 2
	}

	report, err := launcher.Window(spec)
	if err != nil {
		fmt.Fprintf(os.Stderr, "aacpanel-exec: %v\n", err)
		return 1
	}
	if err := json.NewEncoder(os.Stdout).Encode(report); err != nil {
		fmt.Fprintf(os.Stderr, "aacpanel-exec: the window report was not sent: %v\n", err)
		return 1
	}
	return 0
}

func runTerm() int {
	if os.Geteuid() == 0 {
		fmt.Fprintln(os.Stderr, "aacpanel-exec: starting a terminal as root is not allowed")
		return 2
	}

	var spec launcher.TermSpec
	if err := json.NewDecoder(os.Stdin).Decode(&spec); err != nil {
		fmt.Fprintf(os.Stderr, "aacpanel-exec: the terminal task was not parsed: %v\n", err)
		return 2
	}

	report, err := launcher.Term(spec)
	if err != nil {
		fmt.Fprintf(os.Stderr, "aacpanel-exec: %v\n", err)
		return 1
	}
	if err := json.NewEncoder(os.Stdout).Encode(report); err != nil {
		fmt.Fprintf(os.Stderr, "aacpanel-exec: the terminal report was not sent: %v\n", err)
		return 1
	}
	return 0
}

func run(socket, dockerHost, self string, readCores func() (string, error)) error {
	if os.Geteuid() == 0 {
		return errors.New("running as root is not allowed: the executor gets by with the rights of the session owner")
	}
	cores := executionCores(readCores())
	memory := executionMemory(hostcfg.ReadMemory())
	tasks, err := hostcfg.ReadTasks()
	if err != nil {
		log.Print(err)
	}

	exec := executor.New(executor.NewDocker(dockerHost), self).HoldTo(cores).HoldMemory(memory).HoldTasks(tasks.Session)
	defer exec.ClosePlugins()
	srv := action.NewServer(socket, audited{next: exec}, actionTimeout)
	ln, err := srv.Listen()
	if err != nil {
		return err
	}
	defer os.Remove(socket)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	termSocket := executor.TermSocket(socket)
	if termLn, err := startTerminals(ctx, termSocket); err != nil {
		log.Printf("the session terminal is unavailable (%s): %v", termSocket, err)
	} else {
		defer os.Remove(termSocket)
		defer termLn.Close()
		log.Printf("session terminal: %s", termSocket)
	}

	heavySocket := heavy.Socket(socket)
	if heavyLn, err := startHeavy(ctx, heavySocket, memory, exec); err != nil {
		log.Printf("the queue of heavy runs is unavailable (%s): %v; such runs go at once, without it", heavySocket, err)
	} else {
		defer os.Remove(heavySocket)
		defer heavyLn.Close()
	}

	if err := executor.SetUpAgentsSlice(ctx, memory.Agents, tasks.Agents); err != nil {
		log.Printf("%v; sessions start all the same, and the slice keeps whatever ceilings it had", err)
	}
	executor.SetUpAgentTasks(ctx, tasks.Session)
	go executor.WatchStalls(ctx, memory.Agents.High)
	go keepLimits(ctx, exec.AgyPoll())
	exec.StartCodex(ctx)
	exec.StartAgyReports(ctx)
	go exec.KeepPrograms(ctx)
	startObservers(ctx, exec)

	kinds := exec.Kinds()
	log.Printf("listening on %s, actions allowed: %d of %d", socket, len(kinds), len(action.Kinds))
	if len(kinds) < len(action.Kinds) {
		log.Printf("no tmux — actions over panel sessions are not announced: "+
			"install tmux, the list is recounted on every question, restarting is not needed (%d actions hidden)",
			len(action.Kinds)-len(kinds))
	}
	log.Printf("docker %s, the panel container %q is not shut down from here", dockerHost, self)
	if cores != "" {
		log.Printf("sessions, terminals and observers run on cores %s (%s)", cores, hostcfg.CoresEnv)
	} else {
		log.Print("sessions, terminals and observers run where the system puts them")
	}
	log.Printf("sessions, terminals and observers live in %s under %s; a session on the stream under %s",
		executor.AgentsSlice, ceilings(memory.Agents), ceilings(memory.Session))
	log.Print("sessions are started by the launcher in tmux; the main host session and one-off runs are not closed")

	if err := srv.Run(ctx, ln); err != nil {
		return err
	}
	log.Print("stopped")
	return nil
}

// A ceiling systemd would refuse would fail every unit it is passed to. The
// description's error names it once, at startup, and the machine's share
// already stands in its place.
func executionMemory(m hostcfg.Memory, err error) hostcfg.Memory {
	if err != nil {
		log.Print(err)
	}
	return m
}

func ceilings(c hostcfg.Ceilings) string {
	none := func(v string) string {
		if v == "" {
			return "none"
		}
		return v
	}
	return "MemoryHigh=" + none(c.High) + " MemoryMax=" + none(c.Max) + " MemorySwapMax=" + none(c.Swap)
}

// A description carried from another machine must not take the panel down.
// Refuse the affinity once, at startup, while leaving every unit to the system.
func executionCores(cores string, err error) string {
	if err != nil {
		log.Printf("%v; running without CPU affinity", err)
		return ""
	}
	return cores
}

// keepLimits looks once a minute for a contour whose snapshot of the
// subscription limits ages past its interval, and renews it with a probe:
// claude -p runs no status line to write it. agy's quota is read at the same
// interval. A failure is logged when it changes, not every minute it lasts.
func keepLimits(ctx context.Context, agy *executor.AgyPoll) {
	tick := time.NewTicker(executor.LimitsLook)
	defer tick.Stop()
	said := ""
	renew := func() {
		c, cancel := context.WithTimeout(ctx, 3*time.Minute)
		defer cancel()
		failed := strings.Join(executor.RenewLimits(c, time.Now(), executor.LimitsInterval()), "; ")
		if failed != said && failed != "" {
			log.Printf("the subscription limits were not renewed: %s", failed)
		}
		said = failed
		agy.Renew(ctx, time.Now(), executor.LimitsInterval())
	}
	renew()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			renew()
		}
	}
}

type audited struct{ next action.Executor }

// Kinds reports which action kinds the wrapped executor can run.
func (a audited) Kinds() []action.Kind {
	able, ok := a.next.(action.Capable)
	if !ok {
		return action.Kinds
	}
	return able.Kinds()
}

// KeepGuards hands the wrapped executor the context guards of the map. It
// changes one file of the host's and nothing a person did, so the audit says
// only how many places it holds.
func (a audited) KeepGuards(ctx context.Context, guards []action.Guard) error {
	keeper, ok := a.next.(action.GuardKeeper)
	if !ok {
		return fmt.Errorf("this executor does not keep the context guards")
	}
	err := keeper.KeepGuards(ctx, guards)
	if err != nil {
		log.Printf("audit phase=done action=ask.guards places=%d result=failed error=%q", len(guards), err.Error())
	}
	return err
}

// Permission asks the wrapped executor about a session dialog and audits the call.
func (a audited) Headroom(ctx context.Context) (*action.Headroom, error) {
	asker, ok := a.next.(action.HeadroomAsker)
	if !ok {
		return nil, fmt.Errorf("this executor cannot measure the host's headroom")
	}
	return asker.Headroom(ctx)
}

func (a audited) Permission(ctx context.Context, target string) (*action.Permission, error) {
	asker, ok := a.next.(action.Asker)
	if !ok {
		return nil, fmt.Errorf("this executor cannot read session dialogs")
	}
	perm, err := asker.Permission(ctx, target)
	switch {
	case err != nil:
		log.Printf("audit phase=done action=ask.permission target=%s result=failed error=%q", target, err.Error())
	case perm == nil:
		log.Printf("audit phase=done action=ask.permission target=%s result=none", target)
	default:
		log.Printf("audit phase=done action=ask.permission target=%s result=ok options=%d partial=%v",
			target, len(perm.Options), perm.Partial)
	}
	return perm, err
}

// Window asks the wrapped executor about the session window.
func (a audited) Window(ctx context.Context, target string) (*action.Window, error) {
	asker, ok := a.next.(action.WindowAsker)
	if !ok {
		return nil, fmt.Errorf("this executor does not know about session windows")
	}
	return asker.Window(ctx, target)
}

// StartHome asks the wrapped executor for the home of the account a session of
// the map starts on: without it no session of a contour bound to an account
// starts at all.
func (a audited) StartHome(p *action.Project) (*action.AccountHome, error) {
	homes, ok := a.next.(action.Homes)
	if !ok {
		return nil, fmt.Errorf("this executor starts no session on an account")
	}
	return homes.StartHome(p)
}

// Terms asks the wrapped executor for the terminals of the panel.
func (a audited) Terms(ctx context.Context) ([]action.Term, error) {
	asker, ok := a.next.(action.TermsAsker)
	if !ok {
		return nil, fmt.Errorf("this executor keeps no terminals of the panel")
	}
	return asker.Terms(ctx)
}

// Heavy passes a read of the queue through without journalling an action.
func (a audited) Heavy(ctx context.Context) (*heavy.View, error) {
	asker, ok := a.next.(action.HeavyAsker)
	if !ok {
		return nil, fmt.Errorf("this executor keeps no queue of heavy runs")
	}
	return asker.Heavy(ctx)
}

// Secrets asks the wrapped executor for the secrets of the host: names, sizes
// and times, nothing a file holds.
func (a audited) Secrets(ctx context.Context) (*action.Secrets, error) {
	asker, ok := a.next.(action.SecretsAsker)
	if !ok {
		return nil, fmt.Errorf("this executor keeps no secrets")
	}
	return asker.Secrets(ctx)
}

// PluginOp forwards plugin operations and logs mutating host changes without
// ever logging secret values.
func (a audited) PluginOp(ctx context.Context, req action.PluginOpRequest) (*action.PluginOpResponse, error) {
	asker, ok := a.next.(action.PluginAsker)
	if !ok {
		return nil, fmt.Errorf("this executor does not host plugins")
	}
	res, err := asker.PluginOp(ctx, req)
	switch req.Op {
	case action.PluginOpApprove, action.PluginOpUninstall, action.PluginOpSecretPut, action.PluginOpSecretDrop, action.PluginOpInstanceRemove:
		target := req.PluginID
		if req.InstanceID != "" {
			target = req.InstanceID
		}
		if req.SecretID != "" {
			target += ":" + req.SecretID
		}
		if err != nil {
			log.Printf("audit phase=done action=plugin.%s target=%s result=failed error=%q", req.Op, target, err.Error())
		} else {
			log.Printf("audit phase=done action=plugin.%s target=%s result=ok", req.Op, target)
		}
	}
	return res, err
}

// RunPluginAction runs a declared plugin action through the audit wrapper.
func (a audited) RunPluginAction(ctx context.Context, req action.Request) (string, *action.PluginActionResult, error) {
	runner, ok := a.next.(action.PluginRunner)
	if !ok {
		return "", nil, fmt.Errorf("this executor does not host plugins")
	}
	var out *action.PluginActionResult
	detail, _, err := a.audit(req, func() (string, string, error) {
		d, r, e := runner.RunPluginAction(ctx, req)
		out = r
		return d, "", e
	})
	return detail, out, err
}

// Models asks the wrapped executor what a session can be switched to.
func (a audited) Models(ctx context.Context, target string) (*action.Models, error) {
	asker, ok := a.next.(action.ModelsAsker)
	if !ok {
		return nil, fmt.Errorf("this executor does not know the models of a session")
	}
	return asker.Models(ctx, target)
}

// Mcp asks the wrapped executor about the MCP servers of a session.
func (a audited) Mcp(ctx context.Context, target string, discover bool) (*action.Mcp, error) {
	asker, ok := a.next.(action.McpAsker)
	if !ok {
		return nil, fmt.Errorf("this executor does not know the MCP servers of a session")
	}
	return asker.Mcp(ctx, target, discover)
}

// Intents asks the wrapped executor for the messages kept for a session.
func (a audited) Intents(ctx context.Context, target string) (sessionintent.Values, error) {
	asker, ok := a.next.(action.IntentAsker)
	if !ok {
		return nil, fmt.Errorf("this executor does not know the messages of a session")
	}
	return asker.Intents(ctx, target)
}

// Status asks the wrapped executor what a session says about itself.
func (a audited) Status(ctx context.Context, target string) (*action.Status, error) {
	asker, ok := a.next.(action.StatusAsker)
	if !ok {
		return nil, fmt.Errorf("this executor does not know what a session says about itself")
	}
	return asker.Status(ctx, target)
}

// Commands asks the wrapped executor which commands a session knows.
func (a audited) Commands(ctx context.Context, target string) (*action.SessionCommands, error) {
	asker, ok := a.next.(action.CommandsAsker)
	if !ok {
		return nil, fmt.Errorf("this executor does not know the commands of a session")
	}
	return asker.Commands(ctx, target)
}

// Side asks a session a question aside through the wrapped executor.
func (a audited) Side(ctx context.Context, target, question string, history []action.SideTurn) (*action.Side, error) {
	asker, ok := a.next.(action.SideAsker)
	if !ok {
		return nil, fmt.Errorf("this executor does not ask a session questions aside")
	}
	return asker.Side(ctx, target, question, history)
}

// Setup asks the wrapped executor about a part of the setup of a session.
func (a audited) Setup(ctx context.Context, target, part string) (*action.Setup, error) {
	asker, ok := a.next.(action.SetupAsker)
	if !ok {
		return nil, fmt.Errorf("this executor does not know the setup of a session")
	}
	return asker.Setup(ctx, target, part)
}

func (a audited) Execute(ctx context.Context, req action.Request) (string, error) {
	detail, _, err := a.audit(req, func() (string, string, error) {
		detail, err := a.next.Execute(ctx, req)
		return detail, "", err
	})
	return detail, err
}

// Open starts a session through the wrapped executor, audited as the action
// it is, and passes on the name of the session it brought up.
func (a audited) Open(ctx context.Context, req action.Request) (string, string, error) {
	opener, ok := a.next.(action.Opener)
	if !ok {
		detail, err := a.Execute(ctx, req)
		return detail, "", err
	}
	return a.audit(req, func() (string, string, error) { return opener.Open(ctx, req) })
}

func (a audited) Restart(ctx context.Context, req action.Request) (string, *action.OwnerTransfer, error) {
	restarter, ok := a.next.(action.Restarter)
	if !ok {
		detail, err := a.Execute(ctx, req)
		return detail, nil, err
	}
	var ownership *action.OwnerTransfer
	detail, _, err := a.audit(req, func() (string, string, error) {
		detail, passed, err := restarter.Restart(ctx, req)
		ownership = passed
		return detail, "", err
	})
	return detail, ownership, err
}

func (a audited) Convert(ctx context.Context, req action.Request) (string, string, *action.OwnerTransfer, error) {
	converter, ok := a.next.(action.Converter)
	if !ok {
		detail, err := a.Execute(ctx, req)
		return detail, "", nil, err
	}
	var ownership *action.OwnerTransfer
	detail, session, err := a.audit(req, func() (string, string, error) {
		detail, session, passed, err := converter.Convert(ctx, req)
		ownership = passed
		return detail, session, err
	})
	return detail, session, ownership, err
}

func (a audited) Move(ctx context.Context, req action.Request) (string, string, *action.OwnerTransfer, error) {
	mover, ok := a.next.(action.Mover)
	if !ok {
		detail, err := a.Execute(ctx, req)
		return detail, "", nil, err
	}
	var ownership *action.OwnerTransfer
	detail, session, err := a.audit(req, func() (string, string, error) {
		detail, session, passed, err := mover.Move(ctx, req)
		ownership = passed
		return detail, session, err
	})
	return detail, session, ownership, err
}

func (a audited) RecoverOpen(ctx context.Context, req action.Request) (string, string, *action.OwnerTransfer, error) {
	opener, ok := a.next.(action.RecoveryOpener)
	if !ok {
		detail, session, err := a.Open(ctx, req)
		return detail, session, nil, err
	}
	var ownership *action.OwnerTransfer
	detail, session, err := a.audit(req, func() (string, string, error) {
		detail, session, passed, err := opener.RecoverOpen(ctx, req)
		ownership = passed
		return detail, session, err
	})
	return detail, session, ownership, err
}

// CodexModels asks the wrapped executor for the models codex offers.
func (a audited) CodexModels(ctx context.Context, contour, account string) ([]action.CodexModel, error) {
	asker, ok := a.next.(action.CodexModelsAsker)
	if !ok {
		return nil, fmt.Errorf("this executor does not know the models of codex")
	}
	return asker.CodexModels(ctx, contour, account)
}

// AgyModels asks the wrapped executor for the Gemini models agy offers.
func (a audited) AgyModels(ctx context.Context) ([]action.CodexModel, error) {
	asker, ok := a.next.(action.AgyModelsAsker)
	if !ok {
		return nil, fmt.Errorf("this executor does not know the models of agy")
	}
	return asker.AgyModels(ctx)
}

// Processes asks the wrapped executor for the background terminals of a codex
// session.
func (a audited) Processes(ctx context.Context, target string) ([]action.Process, error) {
	asker, ok := a.next.(action.ProcessesAsker)
	if !ok {
		return nil, fmt.Errorf("this executor does not know the background terminals of codex")
	}
	return asker.Processes(ctx, target)
}

func (a audited) audit(req action.Request, run func() (string, string, error)) (string, string, error) {
	log.Printf("audit phase=start action=%s target=%s device=%q request=%s",
		req.Kind, req.Target, req.Device, req.ID)

	started := time.Now()
	detail, session, err := run()
	took := time.Since(started).Milliseconds()

	if err != nil {
		log.Printf("audit phase=done action=%s target=%s device=%q request=%s result=failed duration_ms=%d error=%q",
			req.Kind, req.Target, req.Device, req.ID, took, err.Error())
		return detail, session, err
	}
	loggedDetail := detail
	// A terminal capture is conversation data, not an action description.
	if req.Kind == action.TermPeek {
		loggedDetail = "terminal captured"
	}
	log.Printf("audit phase=done action=%s target=%s device=%q request=%s result=ok duration_ms=%d detail=%q",
		req.Kind, req.Target, req.Device, req.ID, took, loggedDetail)
	executor.WakeSessions(req.Kind)
	return detail, session, nil
}

// runScheduledUpdate has the running executor update an agent for a timer. A
// schedule that is turned off answers with no words, and none are printed.
func runScheduledUpdate(socket string, kind action.Kind, prefix string, scheduled bool) {
	req := action.Request{
		ID:        fmt.Sprintf("%s-%d", prefix, time.Now().UnixNano()),
		Kind:      kind,
		Target:    "host",
		Device:    "delivery timer",
		Scheduled: scheduled,
	}
	resp, err := action.NewClient(socket, actionTimeout).Do(context.Background(), req)
	if err != nil {
		log.Print(err)
		os.Exit(1)
	}
	if !resp.OK {
		log.Print(resp.Error)
		os.Exit(1)
	}
	if resp.Detail != "" {
		fmt.Println(resp.Detail)
	}
}

// runObserver is the observer inside its unit. A stop of the unit ends the
// command with it.
func runObserver(dir string) int {
	if os.Geteuid() == 0 {
		fmt.Fprintln(os.Stderr, "aacpanel-exec: running an observer as root is not allowed")
		return 2
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
	defer stop()
	if err := observer.Run(ctx, dir); err != nil {
		fmt.Fprintf(os.Stderr, "aacpanel-exec: the observer of %s: %v\n", dir, err)
		return 1
	}
	return 0
}

// startObservers keeps the observers and the alarms of the sessions: the ones
// an executor before this one left are taken back, and the panel's server
// under a session reaches the keeper on a socket of its own, outside the
// directory mounted into the service. An executor without it runs on: the
// sessions are told the tools cannot reach it.
func startObservers(ctx context.Context, e *executor.Executor) {
	keeper := e.Observers()
	keeper.Load(ctx)
	go keeper.Run(ctx)
	path := observer.SocketPath()
	ln, err := observer.Listen(path)
	if err != nil {
		log.Printf("observers and alarms are unavailable: %v", err)
		return
	}
	go keeper.Serve(ctx, ln)
	log.Printf("observers and alarms: %s", path)
}

// startHeavy keeps the queue of heavy runs on its socket. A size of the
// description the queue cannot use is named once, and its default stands in.
func startHeavy(ctx context.Context, socket string, memory hostcfg.Memory, exec *executor.Executor) (net.Listener, error) {
	h, err := hostcfg.ReadHeavy()
	if err != nil {
		log.Print(err)
	}
	limits, err := heavy.LimitsOf(h, memory)
	if err != nil {
		log.Print(err)
	}
	ln, err := heavy.Listen(socket)
	if err != nil {
		return nil, err
	}
	queue := heavy.NewQueue(executor.NewHeavyHost(), limits)
	exec.WithHeavy(queue)
	go queue.Serve(ctx, ln)
	log.Printf("heavy runs: %s, %d at once, %s kept free, %s asked by a run that names none, %d cores a run",
		socket, limits.Slots, heavy.Size(limits.Reserve), heavy.Size(limits.Ask), limits.CPUs)
	return ln, nil
}

func startTerminals(ctx context.Context, socket string) (net.Listener, error) {
	srv := termlink.NewServer(socket, executor.NewTermOpener())
	ln, err := srv.Listen()
	if err != nil {
		return nil, err
	}
	go func() {
		if err := srv.Serve(ctx, ln); err != nil {
			log.Printf("session terminal: %v", err)
		}
	}()
	return ln, nil
}

func (a audited) Question(ctx context.Context, target, conversation, text, human string, alreadyAsked []string) (question.Verdict, error) {
	asker, ok := a.next.(action.QuestionAsker)
	if !ok {
		return question.Verdict{}, fmt.Errorf("this executor does not classify questions")
	}
	return asker.Question(ctx, target, conversation, text, human, alreadyAsked)
}

func (a audited) DraftCard(ctx context.Context, target, conversation, text, human string, in request.DraftInput) (request.Draft, error) {
	drafter, ok := a.next.(action.CardDrafter)
	if !ok {
		return request.Draft{}, fmt.Errorf("this executor does not draft cards")
	}
	return drafter.DraftCard(ctx, target, conversation, text, human, in)
}

func (a audited) ChecklistCurrent(ctx context.Context, target, conversation string, input action.ChecklistInput) (action.ChecklistVerdict, error) {
	asker, ok := a.next.(action.ChecklistAsker)
	if !ok {
		return action.ChecklistVerdict{}, fmt.Errorf("this executor does not review checklists")
	}
	return asker.ChecklistCurrent(ctx, target, conversation, input)
}

func (a audited) Children(ctx context.Context, target, conversation string) ([]action.ChildSession, error) {
	asker, ok := a.next.(action.ChildrenAsker)
	if !ok {
		return nil, fmt.Errorf("this executor does not read child sessions")
	}
	return asker.Children(ctx, target, conversation)
}

func (a audited) Opening(ctx context.Context, target, conversation string) (*action.Opening, error) {
	asker, ok := a.next.(action.OpeningAsker)
	if !ok {
		return nil, fmt.Errorf("this executor does not read session openings")
	}
	return asker.Opening(ctx, target, conversation)
}

func (a audited) CheckChild(ctx context.Context, target, caller string) (string, error) {
	asker, ok := a.next.(action.ChildAsker)
	if !ok {
		return "", fmt.Errorf("this executor does not check child ownership")
	}
	return asker.CheckChild(ctx, target, caller)
}

func (a audited) SleepingAlarms(ctx context.Context) (*action.SleepingAlarms, error) {
	asker, ok := a.next.(action.SleepingAlarmsAsker)
	if !ok {
		return nil, fmt.Errorf("this executor does not read sleeping alarms")
	}
	return asker.SleepingAlarms(ctx)
}

func mcpDirectory() string { dir, _ := os.Getwd(); return dir }
