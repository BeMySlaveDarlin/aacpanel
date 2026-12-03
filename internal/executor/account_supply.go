package executor

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"aacpanel/internal/action"
	"aacpanel/internal/contourhome"
	registry "aacpanel/internal/contours"
	"aacpanel/internal/hostpaths"
	"aacpanel/internal/install"
)

// panelWiring is the wiring of the panel as the install put it into the
// homes the host lists: the kit their claude settings carry, read as an
// update of the install reads it — and where they carry none, as on a host
// that does not serve claude, the kit the hooks of its codex homes carry —
// the executor of this host and its state directory. A host whose homes
// carry no question relay has nothing wired.
func panelWiring() install.Wiring {
	kit := install.WiredKit(readEach(registry.ContourDirs(), "settings.json"))
	if kit == nil {
		var listed []string
		for _, h := range registry.CodexHomes() {
			if h.Account == "" {
				listed = append(listed, h.Dir)
			}
		}
		kit = install.WiredKit(readEach(listed, "hooks.json"))
	}
	paths := hostpaths.New(os.Getenv)
	return install.Wiring{Exec: paths.Executor(), Kit: kit, State: paths.HostState()}
}

// readEach reads the file of the name in every directory that holds it.
func readEach(dirs []string, name string) [][]byte {
	var out [][]byte
	for _, dir := range dirs {
		if raw, err := os.ReadFile(filepath.Join(dir, name)); err == nil {
			out = append(out, raw)
		}
	}
	return out
}

// supplyShared wires the panel into what the accounts of the agent share
// before the home of account is made or guarded, so the home links what
// shared/ gained, as the installer wires shared/ again on an update
// (install.WireShared); agy's accounts share nothing, and the panel goes
// into the home itself. A host with nothing wired gets nothing.
func supplyShared(agent contourhome.Agent, account string, w install.Wiring) error {
	if w.Kit == nil {
		return nil
	}
	homes, err := install.AccountHomes(agent, account)
	if err != nil {
		return err
	}
	_, err = install.WireShared(agent, homes, w)
	return err
}

func readIfThere(path string) ([]byte, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return raw, err
}

// mcpTimeout bounds a claude mcp of the executor, as the installer's.
const mcpTimeout = time.Minute

// supplyServer gives the home of a claude account the panel's server in its
// .claude.json, which every account keeps of its own, by claude's own
// command as the installer gives it to the accounts it wires: the real claude
// with the home as its configuration directory, so no wrapper picks another
// account. A home that holds the server of the wiring is left alone, and one
// of another path is taken out first: claude refuses a second of a name.
func supplyServer(ctx context.Context, home string, w install.Wiring) error {
	if w.Kit == nil {
		return nil
	}
	raw, err := readIfThere(filepath.Join(home, ".claude.json"))
	if err != nil {
		return err
	}
	there, same := install.HasServer(raw, w)
	if same {
		return nil
	}
	bin, err := backgroundClaude()
	if err != nil {
		return fmt.Errorf("the panel's server was not given to %s: %w", home, err)
	}
	ctx, cancel := context.WithTimeout(ctx, mcpTimeout)
	defer cancel()
	if there {
		if out, err := claudeMCP(ctx, home, install.MCPRemove(bin)); err != nil &&
			!strings.Contains(strings.ToLower(out), install.MCPGone) {
			return fmt.Errorf("claude mcp remove failed in %s: %w: %s", home, err, shortenLines(out))
		}
	}
	if out, err := claudeMCP(ctx, home, install.MCPAdd(bin, w)); err != nil {
		return fmt.Errorf("claude mcp add failed in %s: %w: %s", home, err, shortenLines(out))
	}
	return nil
}

func claudeMCP(ctx context.Context, home string, argv []string) (string, error) {
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Env = append(cleanEnv(os.Environ()), "CLAUDE_CONFIG_DIR="+home)
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

// accountLogin opens a terminal of the panel in the home of an account where
// its agent signs it in, and answers its id: the real program of the agent,
// with the home as its configuration directory, so no wrapper of a contour
// picks another account — claude's sign-in, codex's by a code from another
// device, the page of either opened on the phone. The terminal reads the
// person's keys: claude waits for the code its page gives. A home that is
// not there is not made here: the map makes it with the account.
func (e *Executor) accountLogin(ctx context.Context, req action.Request) (string, error) {
	agent, err := agentOf(req.Account.Contour, req.Account.Agent)
	if err != nil {
		return "", err
	}
	home := agent.Account(req.Target)
	if st, err := os.Lstat(home); err != nil || !st.IsDir() {
		return "", fmt.Errorf("the home of account %q of contour %s is not found: create the account again",
			req.Target, req.Account.Contour)
	}
	command, err := loginCommand(agent.Name, home)
	if err != nil {
		return "", err
	}
	detail, err := e.startTerm(ctx, req.Terminal, home, command, true)
	if err != nil {
		return "", err
	}
	return detail + "; " + agent.Name + " signs account " + req.Target + " in there", nil
}

// loginCommand is the command that signs the account of the home in.
func loginCommand(agent, home string) (string, error) {
	quote := func(text string) string { return "'" + strings.ReplaceAll(text, "'", `'\''`) + "'" }
	switch agent {
	case "claude":
		bin, err := backgroundClaude()
		if err != nil {
			return "", err
		}
		return "exec env CLAUDE_CONFIG_DIR=" + quote(home) + " " + quote(bin) + " auth login", nil
	case "codex":
		bin, err := codexBin()
		if err != nil {
			return "", err
		}
		return "exec env CODEX_HOME=" + quote(home) + " " + quote(bin) + " login --device-auth", nil
	case "agy":
		return "", errors.New("agy runs every home on the host's sign-in, which it keeps in the Secret Service of the desktop, " +
			"not in a home: start agy on the desktop to sign it in")
	}
	return "", fmt.Errorf("no sign-in of the agent %q", agent)
}
