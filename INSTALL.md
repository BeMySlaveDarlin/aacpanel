# Install

One command puts the panel on a machine:

```bash
git clone https://github.com/BeMySlaveDarlin/aacpanel ~/aacpanel && ~/aacpanel/install.sh
```

It looks the machine over, asks its questions, shows a plan and changes nothing
before the plan is approved. Then it goes step by step, each step checked on the
machine before the next one begins, and writes down every change it makes, so
that `./install.sh uninstall` can take back exactly that.

Part 1 is that command: what to know before running it, what it asks, how it
looks and what to do after it. Part 2 is what each of its steps does, written to
be carried out by hand — by a person or by an agent such as Claude Code — on a
machine where the installer stopped or does not run at all.

The notation below: `<clone>` is where the repository is cloned, `<user>` is
your unix user (`id -un`), `<home>` is the home directory, `<uid>`/`<gid>` are
`id -u` and `id -g`, `<state>` is the state directory, `/var/lib/aacpanel` by
default, `<hostenv>` is the machine description,
`<home>/.aacpanel/config/host/host.env` on a fresh install and
`<state>/host.env` on one without the panel's configuration directory, and
`<install>` is the installer's own directory,
`${XDG_STATE_HOME:-~/.local/state}/aacpanel-install`.

---

# Part 1. The installer

## What appears on the machine

| What | Where | Without it |
|---|---|---|
| `aacpanel` | container | there is no panel |
| `aacpanel-db` | container, Postgres | the service will not come up |
| `aacpanel-socket-proxy` | container | the container tree is empty |
| `aacpanel-agent` | systemd system unit, python from the working tree | every screen is empty |
| `aacpanel-exec` | systemd user unit, the Go binary `<home>/bin/aacpanel-exec` | the panel only shows, not a single button |

Smaller traces: the machine description `<hostenv>`, the secrets in the
clone's `.env`, linger for your user, the executor's state in
`<home>/.local/state/aacpanel` and `<home>/.local/state/aacpanel-stream`. Then
what each agent you choose gets — claude, codex, agy, or several; at least one.
With claude: the question hook, the status line, the parts of the kit you choose
and `CLAUDE_CODE_MAX_MCP_DESCRIPTION_LENGTH` in the `settings.json` of every
claude account, and the panel's MCP server in every account. With codex: the
hooks codex runs as well in the `hooks.json` of every codex home, their trust
and the panel's MCP server with the approvals of its tools in its
`config.toml`, and the user units `aacpanel-codex-update.timer` and
`aacpanel-codex-update.service`, which update the standalone codex every six
hours. With agy: the panel's MCP server in `~/.gemini/config/mcp_config.json`,
the allow rules of its tools in `~/.gemini/antigravity-cli/settings.json`, and
the hooks agy runs as well in a group of the panel's in
`~/.gemini/config/hooks.json`.
An agent no longer chosen on a later run is taken off the same way uninstall
takes it.

On request, with the kit: the weekly cleanup of docker, the user units
`aacpanel-docker-gc.timer` and `aacpanel-docker-gc.service`. Where an agent you
choose is not on the machine and you agree: the agent itself, by its vendor's
installer, as you — claude by Anthropic's native installer, in
`<home>/.local/bin/claude` and `<home>/.local/share/claude`; codex by OpenAI's
install script, in `<home>/.codex/packages/standalone` with its link in
`<home>/.local/bin/codex`; agy by Google's install script, in
`<home>/.local/bin/agy`.

The installer's own: the manifest, the journals and the copies of the files it
changed in `<install>`, and the Go it builds itself and the executor with in
`${XDG_CACHE_HOME:-~/.cache}/aacpanel-install`.

The panel's configuration lives in `<home>/.aacpanel` (`AACP_ROOT` names
another place), private to you, a directory to each consumer:

| Directory | Holds | In the container |
|---|---|---|
| `config/host/` | `host.env`, the machine description | alone, read-only |
| `config/tls/` | `lan-tls.json`, the answers about the home-network certificate | never |
| `config/lego/` | lego's ACME account and certificates | the certificates only, through `AACP_TLS_DIR` |

The installer makes these directories and then writes `layout` with `1` beside
them, before the collector or the executor starts: a process finds the
configuration by that marker. Nothing else goes there — the state directory,
the executor's state, the files from the phone, the caches, `<install>` and
the binary stay where they are above. An install made before the panel's
configuration directory has no marker and keeps the machine description in
`<state>` and its TLS files in `~/.config/aacpanel` until its configuration
moves.

## Before you run it

**The clone stays where it is, for good.** The collector runs straight from the
tree, and its path is written into the machine description: moving the
directory is a reinstall. The hooks of claude and codex do not run from it:
each runs `<home>/bin/aacpanel-exec hook <name>`, the executor the install
builds from the tree. The clone has to belong to you, lie on a disk and not on
tmpfs, and its path takes no spaces or quotes — unit files cannot carry them.

**Run it as the user whose agent sessions the panel manages**, not as root: the
executor refuses to run as root, and the panel's container runs under your uid.

**One step runs as root**, in one sudo: the apt packages the machine lacks, the
state directory, the collector's units and linger. The installer shows the
command and what it does before asking, and the whole of it is one file to read,
`deploy/install/root.sh`. sudo asks for its password at the terminal. Without
sudo rights of your own, answer No at the root command: the run stops with the
command for an administrator, and `./install.sh` goes on from there once it
has run.

**The agents.** The panel runs claude, codex, agy, or several, and needs at
least one. The first question is which: the ones found on the machine are
checked, and over an earlier install the ones it wired; `--agents claude,codex`
answers it.
With nothing found and no terminal to ask, the run stops before it changes
anything and names the flag. An agent left out has no questions, steps or
checks of its own.

**claude** is found with `command -v claude`, or where Anthropic's native
installer puts it, `~/.local/bin/claude`, when that is not on `PATH` yet. On a
machine without it, once claude is chosen, the installer offers to install it
with the native installer, as you and without root: it downloads the script
`https://claude.ai/install.sh` itself and runs it with bash, before the
settings of claude are wired. The script puts the launcher into
`~/.local/bin/claude` and the versions into `~/.local/share/claude`, and
downloads claude with curl or wget: on a machine with neither, the root step
installs curl with apt, with the other packages. A claude that runs on a node
of your shell's `PATH` is refused: the executor's unit does not see that node,
and no panel session would start — when claude is chosen. Signing in can wait
— the installer offers to hand you the terminal for it.

**codex** is found where `AACP_CODEX` of an earlier install names it, on
`PATH`, or where OpenAI's install script puts it. On a machine without it, once
codex is chosen, the installer offers to install it with that script, as the
README of `openai/codex` gives it, as you and without root and without npm: it
downloads `https://chatgpt.com/codex/install.sh` itself and runs it with sh,
before the homes of codex are wired. The script downloads the release of the
machine's platform, checks it against the sums the release publishes, puts it
under `~/.codex/packages/standalone` and links `~/.local/bin/codex`; where
`~/.local/bin` is not on `PATH`, it adds it in the profile of your shell, in a
block it marks. It downloads with curl or wget: on a machine with neither, the
root step installs curl with apt. `~/.codex`, which it makes, is wired in the
same run.

**agy**, Google's Antigravity CLI, is found where `AACP_AGY` of an earlier
install names it, on `PATH`, or where Google's install script puts it,
`~/.local/bin/agy`. On a machine without it, once agy is chosen, the installer
offers to install it with that script, as the documentation of Antigravity
gives it, as you and without root: it downloads
`https://antigravity.google/cli/install.sh` itself and runs it with bash. The
script downloads the build of the machine's platform, checks it against the
SHA-512 sum the release names and puts it into `~/.local/bin/agy`; then it
runs `agy install`, which puts `~/.local/bin` on `PATH` in `~/.bashrc` and
`~/.profile` and takes an alias named `agy` out of them. The script takes no
flag that turns that off. It downloads with curl or
wget: on a machine with neither, the root step installs curl with apt. agy
updates itself after. agy reads its data directory from `~/.gemini`, the
personal contour's, unless `--gemini_dir` names another: the home of an agy
account of a working contour is one (S12c). Its sign-in lives in the Secret
Service of the desktop, one for every data directory, and nothing tells the
installer whether agy has signed in short of a request to its model: the plan
says that agy signs in on its first start.

**The network.** The installer downloads the Go that `go.mod` names from
`go.dev` (checked against the checksum `go.dev` publishes), the modules of the
executor from `proxy.golang.org`, the images from Docker Hub, the packages
with apt, and — where it installs claude — the native installer from
`claude.ai`, which downloads claude from `downloads.claude.ai`; where it
installs codex, the install script from `chatgpt.com`, which downloads codex
from `releases.openai.com` or GitHub; where it installs agy, the install script
from `antigravity.google`, which downloads agy from Google's release server and
`storage.googleapis.com`. Behind a proxy, the downloads of Go, of
its modules and of the agents go through `HTTPS_PROXY`.

**Decide where the panel is opened from.** This machine is always a way in.
The others are parts of the kit, and each asks its own questions:

| Way in | What it needs from you | Sign-in | Address |
|---|---|---|---|
| **this machine** | nothing | passkey (localhost is a trusted context) or token | `http://localhost:8776` |
| **Tailscale** | a tailnet with MagicDNS and HTTPS Certificates on, a one-time auth key, the Tailscale app on the phone | passkey and token | `https://<node>.<tailnet>.ts.net` |
| **home network, TLS** | a certificate for a name that points at the machine's home address, issued and renewed by you | handed over to the home of the passkeys; as the only way in besides this machine, a token | `https://<name>:8443` |
| **own domain** | DNS, a reverse proxy and its certificate, all yours | passkey and token | `https://<domain>` |

A passkey lives only on https and on localhost — a browser's condition. The
passkeys have one home, and the kit decides it: the domain when there is one,
else the tailnet node, else this machine; the other ways in hand the sign-in
over to it. The home is baked into every key enrolled: moving it later voids
every key at once, and the installer asks you to type the new address before
it does that.

If in doubt — **Tailscale**: the one way to real https without a domain and a
public address. Never turn on `tailscale funnel` with it: it puts on the open
internet something that can type into the terminal of a live session.

## The supported machine

The check reads the machine and changes nothing. A line marked `stop` ends the
run before the first change, with the command that fixes it.

| What | How it is checked | Outside it |
|---|---|---|
| not root | the effective uid | stop: run it as the user of the sessions |
| the Debian and Ubuntu family | `ID` or `ID_LIKE` in `/etc/os-release`, and `apt-get` and `dpkg` on `PATH`; the version is not checked, what the machine can do is | stop: part 2 is the way by hand |
| not WSL | `microsoft` in `/proc/sys/kernel/osrelease` | stop |
| systemd as PID 1, 249 or newer | `/proc/1/comm`, `systemctl --version` | stop |
| `x86_64` | `uname -m` | `aarch64` goes with a warning, anything else stops |
| docker, the system daemon, answering you | `docker version`, `docker info`, `/var/run/docker.sock` | missing: offered with apt; `permission denied`: `sudo usermod -aG docker <user>` and a new login; rootless docker, Docker Desktop, docker from snap: stop |
| docker compose v2, 2.18.0 or newer | `docker compose version --short` | missing: offered with apt, when apt has one that new; otherwise stop. The `docker-compose` package of Debian 12 is compose v1: there docker comes from `download.docker.com` |
| claude | `command -v claude`, else `~/.local/bin/claude`; and what its first line runs | missing: offered with Anthropic's native installer, as you, once claude is chosen, and curl with apt where the machine has neither curl nor wget for it. One that runs on a node the executor's unit does not see: stop, once claude is chosen |
| tmux | `PATH` | offered with apt |
| python3 3.9 or newer | `python3 -c …` | stop |
| sudo | `sudo -n true`, `sudo -n -l` | a password is asked at the terminal; without a terminal the run stops, unless the root part of an earlier install is in place |
| ports 8776 and 8777 | `/proc/net/tcp`, `ss`, `docker ps` | taken by something else: stop, the ports are fixed. 8443 taken: the home-network listener takes a free port of 18443–18499 |
| the clone | owner, file system, path | not yours, on tmpfs, or a path with spaces: stop |
| container names `aacpanel`, `aacpanel-db`, `aacpanel-socket-proxy`, `aacpanel-tailscale` | `docker ps -a` and their compose project | taken by another project: stop |
| room | free space under docker's root and the state directory, `MemTotal` | under 3 GB for docker, under 1 GB for the state, under 2 GB of memory: stop; under 5 GB and 4 GB: a warning |
| the network | `registry-1.docker.io`, `proxy.golang.org` | a warning only |
| an earlier install | the manifest, the machine description, the `.env`, the units, the containers, the database volume | a manifest makes the run an update, traces without one an install by hand to take over. A `host.env` that names another clone: stop. The database volume without the `.env` that holds its password: stop — said of an install of this clone only, since another clone's `.env` is in that clone |

## How it looks

The screen is drawn the way Claude Code draws a session: what is done goes into
the terminal's scrollback and stays there, and only the bottom part lives — a
spinner, a question or a frame to confirm.

The run opens with where and as whom it installs, and the check of the machine:

```
╭──────────────────────────────────────────────────────────────────────────────╮
│ ✻ aacpanel installer                                                         │
│                                                                              │
│   clone    ~/aacpanel  (3f1c2ab)                                             │
│   user     dev (uid 1000)                                                    │
│   mode     fresh install — no trace of the panel here                        │
╰──────────────────────────────────────────────────────────────────────────────╯

⏺ Check the machine
  ⎿  ✓ Ubuntu 24.04.3 LTS · x86_64 · systemd 255
     ✓ docker 27.5.1 · compose 2.33.1 · system daemon
     ✓ claude 2.1.283 · ~/.local/bin/claude
     ⚠ tmux is missing: sessions live in it, and without it the executor turns
       off every action on sessions. The installer offers to install it.
     ✓ ports 8776, 8777, 8443 are free
     … +7 checks (ctrl+o to expand)
```

The questions come in blocks, a tab a question. The first option is what the
machine gives, with where it came from; the last is an answer of your own:

```
────────────────────────────────────────────────────────────────────────────────
 ←  ■ Host  ☐ Session  ☐ Projects  ☐ State  ✔ Submit  →

 What does the panel call this machine?

 ❯ 1. lab
      From hostname. Metrics history is keyed by this name: changing it later
      starts a new history.
   2. Type something.

 Enter to select · Tab/Arrow keys to navigate · Esc to go back
```

The kit is one list. The first group is the panel itself and does not come off,
the quiet group is checked for you, the rest waits to be asked for:

```
 What goes into this install?
 Space checks a part, Enter takes the list as it stands.

   Always
   [✔] Question relay     a session's questions reach your phone
   [✔] Limits snapshot    5-hour and weekly limits, before your status line
   [✔] Panel tools        checklist, role, briefs, secrets, a phone call, its
                          own close, its observers, alarms
   Quiet — checked for you
 ❯ [✔] Page copies        a published page opens on the phone under any account
   [✔] Checklist nudge    reminds a session that forgot its checklist
   [✔] Self-restart       a session may restart itself without asking you
   [✔] Prompt stamp       time, context, limits, load; the role after a restart
   On request
   [ ] Background work    reminds a session of work left running over an hour
   [ ] Heavy-run queue    tests and builds of sessions wait their turn
   [ ] Docker cleanup     weekly prune of unused images — of the whole machine
   Ways in besides this machine
   [ ] Tailscale          your phone from anywhere, through your tailnet
   [ ] Home network, TLS  straight at home, with a TLS certificate
   [ ] Own domain         behind your reverse proxy
   For development
   [ ] Test database      for make check: forty tests skip without it
```

The plan says what will be done, by whose hands, and where every value came
from. Nothing is changed before you answer Yes; the third option writes the
plan into `<install>/plan.txt` and quits:

```
╭─ Install plan ───────────────────────────────────────────────────────────────╮
│ As root — one sudo                                                           │
│   · apt install tmux                                                     new │
│   · /var/lib/aacpanel, owner dev                                         new │
│   · aacpanel-agent@.service, enabled for dev                             new │
│   · aacpanel-agent@.socket, enabled for dev                              new │
│   · linger for dev                                                       new │
│ As you                                                                       │
│   · ~/.aacpanel: the panel's configuration and the layout marker         new │
│   · ~/.aacpanel/config/host/host.env                                     new │
│   · ~/bin/aacpanel-exec, built with the installer's Go                   new │
│   · aacpanel-codex-update.timer, every six hours                         new │
│   · aacpanel-exec.service, user unit                                     new │
│   · ~/aacpanel/.env                                                      new │
│   · compose: aacpanel, aacpanel-db, socket-proxy                         new │
│   · map: contour personal (~/.claude)                                    new │
│   · map: group Projects, 1 project                                       new │
│ In claude settings — ~/.claude/settings.json                                 │
│   · question hook · status line before yours · MCP server                    │
│   · 19 allow rules · 6 hooks                                                 │
│   · env CLAUDE_CODE_MAX_MCP_DESCRIPTION_LENGTH raised to 7168                │
│ In codex settings — ~/.codex/hooks.json, ~/.codex/config.toml                │
│   · question hook · MCP server                                               │
│   · 4 hooks, trusted · 19 tools approved                                     │
│ Values                                                                       │
│   host lab (hostname) · home session lab (host name)                         │
│   state /var/lib/aacpanel (recommended) · projects under ~/code (found)      │
│   …                                                                          │
╰──────────────────────────────────────────────────────────────────────────────╯

 Would you like to proceed?
 ❯ 1. Yes
   2. No, back to the answers
   3. Save the plan to a file and quit
```

The part as root is framed on its own. After Yes the terminal is sudo's until
it is done — it asks for the password in its own line — and the installer comes
back:

```
╭─ Root command ───────────────────────────────────────────────────────────────╮
│ sudo bash /home/dev/aacpanel/deploy/install/root.sh apply --user dev --state │
│ /var/lib/aacpanel --host-env /home/dev/.aacpanel/config/host/host.env        │
│ --package tmux                                                               │
│                                                                              │
│ Installs tmux with apt, creates /var/lib/aacpanel for dev, installs the      │
│ collector's units and enables linger. Nothing else runs as root.             │
╰──────────────────────────────────────────────────────────────────────────────╯

 Do you want to run it?

 ❯ 1. Yes
   2. Show the script first
   3. No — print the command for an administrator and stop
```

A long step shows its last lines, its time and the list of steps; Ctrl+O opens
everything it printed:

```
⏺ Build the executor
  ⎿  go: downloading charm.land/bubbletea/v2 v2.0.10
     … +2 lines (ctrl+o to expand)

✻ Build the executor… (41s · ctrl+c stops after a safe point)
  ⎿  ☒ Host description
     ☒ Root part
     ☒ User manager
     ☒ Panel settings
     ■ Build the executor
     ☐ Executor unit
     ☐ Codex update timer
     ☐ Panel stack
```

A step that fails stops the run with a diagnosis in a line, what to do about
it, the last lines of the command and the journal of the run:

```
⏺ Panel stack
  ⎿  ✗ http://127.0.0.1:8776/healthz did not answer with the store connected in
       120 s: docker compose logs aacpanel
     A wrong AACP_BIND in .env keeps the address from answering.
     …
     the full output is in ~/.local/state/aacpanel-install/log/20260102-140211-install.log

⏺ Stopped
  ⎿  Fix it and run ./install.sh again — finished steps are skipped.
     Changed in this run: …
```

The first device gets its code in a frame with a countdown; `r` gives a new
code, `q` goes on:

```
╭─ First device ───────────────────────────────────────────────────────────────╮
│ Open  http://localhost:8776  and enter the code                              │
│                                                                              │
│                                 7KQ2M-X9D4P                                  │
│                                                                              │
│ valid 4:37 · once · r — a new code · q — finish                              │
╰──────────────────────────────────────────────────────────────────────────────╯
```

The run ends with a report: what changed, what was in place already and left
as it was, warnings, what is left to you, and what comes next.

| Key | What it does |
|---|---|
| ↑ ↓, a digit | an option; a digit picks it at once |
| Tab, ← → | the tabs of a block |
| Enter | pick, confirm |
| Space | check an option of a list |
| Esc | back to the tab before, from the first tab to the block before; in a frame, No |
| Ctrl+O | everything the step printed, Esc back |
| Ctrl+C | while it asks: out, nothing changed; while a step works: stop after that step; a second Ctrl+C ends the command at work |

A run that stopped — by a failure or by Ctrl+C — goes on from the step it
stopped at: every step looks at the machine first and passes by what is in
place. There is no file of progress to lose.

`NO_COLOR` turns colour off. Under 60 columns the frames become plain lines.

## Without a terminal

Without a terminal, or with `--plain`, the same lines go out plain: no live part
and no colour. Every question has a flag, and `--yes` takes the suggested answer
of every question no flag answers. A question nothing answers stops the run
with the flag's name:

```
stop: no terminal to ask "Where does the panel keep its state?"; pass --state-dir <value> or --yes
```

A question with nothing to suggest — a domain, the Tailscale key, the agents
on a machine with none — takes its flag even with `--yes`:

```
stop: nothing on this machine answers "Which agents do you use?", and there is no terminal to ask; pass --agents claude, --agents codex, --agents agy or --agents claude,codex,agy
```
 The plain view asks nothing of its own, and with a
terminal at the input `--plain` still gives it to sudo, which asks for its
password there, and to claude for a sign-in the answers agreed to. Without a
terminal at the input sudo has to go through without asking (`sudo -n`), or
the run stops with the command for an administrator. An install by hand is
taken over only with `--adopt` next to `--yes`.

```bash
./install.sh --yes --plain                                     # the suggested answers, all of them
./install.sh --yes --plain --transport tmux --no-windows --kit +background,-nudge
./install.sh --yes --plain --kit +tailscale --ts-authkey-file ~/ts.key
```

| Flag | Answers |
|---|---|
| `--keep yes\|review\|access` | Keep the current settings? — over an earlier install |
| `--agents claude,codex` | Which agents do you use? At least one; again for more |
| `--install-docker`, `--install-compose`, `--install-tmux` `yes\|no` | whether the root step installs what is missing with apt |
| `--install-claude yes\|no` | claude is chosen and not installed: install it with Anthropic's native installer? |
| `--install-codex yes\|no` | codex is chosen and not installed: install it with OpenAI's install script? |
| `--install-agy yes\|no` | agy is chosen and not installed: install it with Google's install script? |
| `--host NAME` | What does the panel call this machine? |
| `--home-session NAME` | Name of the home session? |
| `--projects-root DIR` | Where do your projects live? Again for more |
| `--state-dir DIR` | Where does the panel keep its state? |
| `--move-config yes\|later` | Over an install made before `~/.aacpanel`: move its configuration there after the run, or not now |
| `--terminal TEMPLATE`, `--no-windows` | How should the panel open a window to a session? |
| `--window-on-start yes\|no` | Open a window when a session starts? |
| `--display DISPLAY` | Which display do the windows open on? |
| `--locale LOCALE` | Which locale do sessions run in? |
| `--claude PATH` | What starts claude? |
| `--codex PATH` | What starts codex, when its home or program is found? |
| `--codex-home DIR` | Which codex homes does the panel watch? Again for more |
| `--agy PATH` | What starts agy? |
| `--account DIR` | Which claude accounts does the panel serve? Again for more |
| `--transport stream\|tmux` | How are sessions kept? |
| `--claude-login [DIR=]now\|later` | Sign in to an account now? |
| `--kit PARTS`, `--kit +PART,-PART` | the kit: a list is the whole of it, `+`/`-` change the suggested one. The parts: `relay`, `limits`, `tools`, `copies`, `nudge`, `restart`, `stamp`, `background`, `heavy`, `gc`, `tailscale`, `lan`, `domain`, `testdb` |
| `--ts-authkey-file FILE` | the one-time Tailscale key, read from a file: a key never goes on a command line |
| `--ts-hostname NAME` | Node name in the tailnet? |
| `--lan-addr ADDRESS` | Which address should the panel listen on in the home network? |
| `--lan-cert FILE\|lego`, `--lan-plain` | lego issues and renews the certificate, or use a certificate file with its `.key` beside it; or plain http |
| `--tls-domain DOMAIN` | DNS name of the home-network certificate |
| `--tls-email EMAIL` | ACME account email, also used by renewal |
| `--tls-state DIR` | lego account and certificates directory |
| `--tls-provider exec\|hetzner` | DNS-01 provider hook |
| `--tls-hook FILE` | Executable hook for the lego exec provider |
| `--tls-zone DOMAIN` | Hetzner Cloud DNS zone name |
| `--tls-token-file FILE` | `0600` file holding the Hetzner API token |
| `--domain DOMAIN` | Domain of the panel? |
| `--bind ADDRESS` | Where does your reverse proxy reach the panel? |
| `--passkey-home DOMAIN` | agreement to move the passkeys there, which voids every enrolled one |
| `--lan-token yes\|no` | How does a phone sign in over the home network? |
| `--term-public yes\|no` | Terminal of live sessions from other devices? |
| `--more yes\|no` | Tune more settings? |
| `--cores CORES` | Cores for sessions and their windows; empty leaves placement to the system |
| `--probe NAME=HOST:PORT` | a local service the Machine screen probes. Again for more |
| `--push-contact CONTACT` | Contact for push services? |
| `--login-life IDLE/MAX` | How long does a sign-in last? Like `30m/12h` |
| `--contour DIR=NAME` | Name of the contour of an account |
| `--group NAME`, `--no-group` | Create a group for your projects? |
| `--project DIR` | a project in that group. Again for more |
| `--check-session yes\|no` | Open a test session to check the whole chain? |
| `--skip-vulncheck` | build the image without the check of its dependencies against published vulnerabilities — knowingly |

`./install.sh plan` asks the same questions, takes the same flags and shows the
plan with the source of every value, and changes nothing.
`./install.sh demo` shows the whole install on a made-up machine — the
installer's own check, questions, plan and steps — and touches nothing on this
one; `--fail STEP` stops it at a step, to show how a failure reads.
`./install.sh <command> -h` lists the flags of a command.

## After the install

**The first sign-in.** The code of the first device is shown by the install
itself; another comes from `./install.sh enroll`, or from the panel's binary in
its container:

```bash
docker compose exec aacpanel /aacpanel -enroll
```

A code lives five minutes and works once. Open the panel at the address the
frame names — `http://localhost:8776` on this machine; on a machine without a
browser, `ssh -L 8776:127.0.0.1:8776 <user>@<host>` from your computer and the
same address there — and enrol a passkey. The next devices are enrolled with a
code from the panel itself.

The installer puts the first contours on the map, a group and its projects, as
answered. More are added on the Profiles tab of the phone or from Projects in
the sessions section at a desk. A project's sessions live on the stream or in
tmux, as its launch parameters say.

What no command checks:

1. the containers screen: the row of figures and the list;
2. the sessions screen: the live sessions of this machine;
3. opening a session from the panel and seeing it in the list, and the window on
   the desktop;
4. sending a message and seeing it in the feed;
5. asking a session in tmux a question through `AskUserQuestion` and seeing the
   card on the phone — the only check of the question hook;
6. the 5-hour and weekly limits of the account on the sessions screen: the
   executor's probe writes them shortly after its start, and the status line
   keeps them fresh while a terminal of the account is open.

**Codex.** A codex thread the panel starts gets the panel's server on its own
command line. For the threads of codex in a terminal and the runs of
`codex exec`, the installer puts the server into the `config.toml` of every
codex home it wires (S12a): `[mcp_servers.aacpanel]` with the executor in its
MCP mode, and a table a tool with `approval_mode = "approve"` for the tools a
thread the panel starts calls without asking — the checklist, publishing and
deleting a brief, the call to the person, the notepad of secrets, the thread's
own close, the list, the stop and the log of its observers, and its alarms.
`CODEX_HOME=<codex home> <codex> mcp get aacpanel` shows what codex reads;
`<codex>` is the program `AACP_CODEX` names, since a wrapper that picks the
home by the directory reads another home.

The server under codex offers a thread the checklist, the briefs, the call to
the person, the notepad of secrets and its own close beside the letter, each for
the thread that makes the call: one codex serves many threads, and the server
takes the thread from the call itself. Codex asks the person before every call
of a tool of a server, and a run that may not ask (`approval_policy = "never"`)
has the call refused. The letter, opening a session and the start of an
observer are left to ask; a home whose runs may not ask and still write letters
or start observers lets them through the same way,
`[mcp_servers.aacpanel.tools.send_to_session]` and
`[mcp_servers.aacpanel.tools.observer_start]` — tables under the server, which
uninstall takes out with it.

A run started with `--ignore-user-config` reads no `config.toml` and gets the
server only from its own command line:
`-c 'mcp_servers.aacpanel.command="<home>/bin/aacpanel-exec"' -c 'mcp_servers.aacpanel.args=["-mcp"]'`.

**agy.** agy reads the panel's server from `config/mcp_config.json` of its
data directory and asks the person before every call of a tool of a server
unless an allow rule of `antigravity-cli/settings.json` there lets it run.
The installer puts the server there, in `~/.gemini` and in the home of every
agy account of a working contour, and the rules `mcp(aacpanel/<tool>)` of the
tools codex approves (S12b, S12c). `/mcp` in agy shows the server as agy reads
it, and `/permissions` the rules. The hooks of the kit agy runs as well — the
task context, the prompt stamp, the background reminder and the heavy gate —
go into the group `aacpanel` of `config/hooks.json`, and `/hooks` in agy lists
them. The panel starts and resumes `agy` sessions on ACP (`aacpanel-exec -hold-agy`)
or in tmux; to start one by hand on the home of an account, run
`agy --gemini_dir=~/.aacpanel/contours/<contour>/agy/accounts/<name>`.

**`./install.sh check [--session]`** walks the chain the panel works through, a
line a link: `/healthz` on the panel's address and on the local listener, the
age of the collector's snapshot, `aacpanel-exec -list`, the executor's socket and
whether the panel reaches it, the database under the application role, the
containers, both units and linger, the socket of the questions, the wiring of
every chosen agent — claude in every account, the hooks and the server of
every codex home, the server, the allow rules and the hooks in agy's home — the
contours on the map, the tailnet node when there
is one, and the timer of the docker cleanup when the kit holds it — a warning,
not a break, when it is off. `--session` opens the test session
`aacpanel-check` through the executor, waits for the collector to see it and
closes it — only it; it is a claude session, and without claude among the
agents the check says so and skips it. The check changes nothing else.

**`./install.sh enroll`** gives a code for another device, with its countdown.

**Optional Dolphin service menu (KDE).** To send local file paths straight into
a session without uploading bytes, install `deploy/share-to-aacpanel.desktop`
with the executable bit required by KDE:
`install -Dm755 deploy/share-to-aacpanel.desktop ~/.local/share/kio/servicemenus/share-to-aacpanel.desktop`.
Replace the default `http://127.0.0.1:8777` URL in `Exec=` (or export
`AACPANEL_URL`) with your panel's address. It opens `/share#path=…`, so paths
stay in the URL fragment and out of proxy logs. The panel works unchanged
without this file.

**`./install.sh update [--to P]`** moves the clone on and updates the whole
stack. A clone on a branch pulls it (`git pull --ff-only`); a clone on a release
goes to the newest release of its paradigm. Releases are tagged `vP.M.m`:
Paradigm, Major, Minor — a paradigm is a change of approach, and an update
crosses one only when `--to` names it. Changes of your own to the tracked files
of the clone stop the update before anything moves. The installer of the new
tree then pulls the images that are not built here, asks "Keep the current
settings?" and goes on as an install: the image is built and brought up, the
executor is rebuilt and restarted, a changed unit is put in place again, and the
collector is restarted on the new tree. The report names the keys
`.env.example` gained since the tree the clone was on.

**`./install.sh uninstall`** takes back what the manifest lists, and nothing
else, in the order that keeps the machine working to the end: the settings of
the agents first, claude's, codex's and agy's, while the executor their hooks run is
there; your
units; the executor;
the stack with its images; the part as root in one sudo, with linger last of
what goes through systemd — and only when the installer turned it on; the data
you chose, the caches; and last of all the panel's configuration
`<home>/.aacpanel`, whole but for its `contours/`, and the installer's own
directory. The configuration
goes with the machine description, the TLS answers and lego's account and
certificates in it, and only when it holds the `layout` marker and is neither
the home nor above it — an `AACP_ROOT` pointed at the home is left with a line
of the report, and walked back like any other place. The `contours/` of a
configuration that goes — the homes of the accounts of the working contours,
with their sign-ins, transcripts and memory — is a question of its own after
the data, "Delete the contours of accounts: sign-ins, transcripts, memory?",
and Enter keeps it: it stays in place, the only thing left in `<home>/.aacpanel`,
and the report names it. A root without `contours/`, or one that stays anyway,
asks nothing about it. A `contours/` that stays loses the panel with the
wiring of the agents: its hooks, status line and rules out of
`shared/settings.json`, its hooks, their trust and its server out of codex's
`shared/hooks.json` and `config.toml`, and `claude mcp remove aacpanel` of
claude's own program in every home of claude, the rest of each file as you left
it — a session of a contour left would otherwise run the hooks of an executor
that is gone. A home moved into a contour with `./install.sh contour` loses
the panel the same way, once, and its old place stays a link into the kept
contour; the contours deleted take those links with them. A
`settings.json` the installer wrote and
nobody touched since goes back byte for byte; one changed since loses the
panel's lines and keeps the rest. The data stays unless you choose it, and data
goes only after you type the host name:

| Flag | Data |
|---|---|
| `--purge-db` | the database volume: the map, the journal, the enrolled devices; the tailnet node's keys with it |
| `--purge-state` | the state directory: the collector's snapshot, the questions of sessions, the index of conversations |
| `--purge-env` | the clone's `.env`: the secrets — without it a volume kept does not open |
| `--purge-files` | the files a phone sent to sessions |
| `--purge-exec` | the executor's and the stream's state: the guards of the map, the checklists, the answers to permissions |
| `--purge-data` | all of the above |
| `--purge-contours` | `contours/` of the panel's configuration: the sign-ins, transcripts and memory of the accounts of the working contours, and the links at the old places of the homes moved there; the plan names a link of another home that leads into it, a shared sign-in left signed out; `--purge-data` leaves it |

`--yes` removes without the question, and with it the `--purge` flags need no
host name typed. A `--purge` flag on the command line answers the questions
about data: the ones it does not name stay. `--dry-run` shows the plan and what `root.sh` would run, and
changes nothing. The installer's cache and the executor's go every time. What
stays is named at the end with the command that removes it: the data you kept,
apt packages, claude, codex and agy from their vendors' installers, the agy
profiles the installer made, the docker group, linger that
was on before, the tailnet node in its admin console, docker's build cache; and
the clone itself is never touched. Without a manifest uninstall refuses and
lists what the machine holds of the panel: an install by hand goes away as
"Removing the panel" in part 2 says, or is taken over by the installer first.

## Moving the configuration into ~/.aacpanel

An install made before the panel's configuration directory keeps the machine
description in the state directory and its TLS files in `~/.config/aacpanel`.
It works that way for good; the move is yours to make, in this order:

1. `./install.sh migrate plan` — each piece and where it goes, what names it
   (the units of the collector and the executor, `AACP_HOSTCFG_DIR` and
   `AACP_TLS_DIR` in the `.env`, the lego unit, the `state` of
   `lan-tls.json`), what takes root, what restarts, and the files beside them
   that are not the panel's and stay. It changes nothing.
2. `./install.sh migrate apply` — makes `~/.aacpanel/config/{host,tls}`,
   moves each piece by rename (a copy with its modes across file systems,
   the source removed after the copy is whole), leaves a link at the old
   place, points everything that names it at the new one, and writes the
   layout marker last. The collector's unit is a system unit: one sudo, as at
   install. Then it restarts the executor, the container `aacpanel` — the
   `.env` mounts the new place — and the collector. Every change is in the
   manifest first.
3. `./install.sh migrate verify` — each piece at its new place, a link at the
   old one, the references, the marker, and what systemd and the container
   read.
4. Work with the panel for a while.
5. `./install.sh migrate finish` — takes the links away. There is no rollback
   after it.

`./install.sh migrate rollback`, until `finish`, refuses before changing
anything while `claude` or `codex` directories remain in
`~/.aacpanel/contours/` or `contour apply` moves are on record: roll back
moved contours with `./install.sh contour rollback <home>`, delete listed
accounts on the panel's Accounts screen, and move remaining directories out
with `mv` (`shared/` keeps transcripts intact while absolute links in
`accounts/<account>` dangle). Otherwise it takes agy accounts out first, each
off the map and its home to
`<install>/backups/contour-accounts/<contour>-agy/<time>/`.
An account the panel keeps — agy runs on its home, or the panel is down — stays
on the map with its home, named, and the rollback goes on. It then takes the
marker away, gives every rewritten file back byte for byte, the collector's unit with
one sudo, moves each piece back and restarts the same three: the install is
the one it was, and `apply` can run again. A file an update wrote again since
the move only has what the move pointed at the new places pointed back, and
keeps the rest. A move that stopped in the middle
— a sudo said no to, a full disk — has no marker yet: `apply` again finishes
it, or `rollback` undoes what it did. A lego directory of your own choosing,
outside `~/.config/aacpanel`, stays where it is, and nothing that names it
changes. Uninstall after `apply` takes `~/.aacpanel` and the links away with
the rest; after a rollback that left something in `~/.aacpanel` it names the
directory and leaves it; in a move that stopped before its marker it stops and names what
moved, until `apply` or `rollback` ends the move. An install that began in
`~/.aacpanel` has nothing to move.

## Moving a contour's home into ~/.aacpanel

A working contour keeps a home per account in `~/.aacpanel/contours/`. A
contour that runs from a directory of its own — a claude configuration
directory such as `~/.claude-work`, a codex home such as
`~/.codex-profiles/work`, listed in host.env or in the wrapper's registry —
moves there one home at a time, and its sign-in becomes the contour's first
account. The personal contour, `~/.claude`, `~/.codex` and `~/.gemini`, stays where it is,
and the panel's configuration has to be in `~/.aacpanel` first: `./install.sh
migrate`.

1. `./install.sh contour plan <home>` — the agent and the contour of the home,
   the map's contour of it when the panel answers; where it goes; what the
   first account keeps of its own — claude's sign-in, `.claude.json`, its
   policies and `backups/`, codex's `auth.json` and the daemon's socket; what
   host.env lists it under, whether the wrapper's registry names it, the
   codex home of the contour host.env still lists — the plan of a claude home
   names it as the home to move next, or the contour's codex sessions part
   between it and the accounts —, what restarts, whether a codex daemon runs
   on the home, and what stops the move now. It changes nothing.
2. Close the sessions on the home. The daemon the panel starts on a codex
   home runs in a unit of its own and outlives the executor: apply stops it
   itself, `CODEX_HOME=<home> codex app-server daemon stop` with the codex the
   install runs, and waits for it to go. A daemon that holds threads stops the
   move, the threads named.
3. `./install.sh contour apply <home>` — asks the name of the first account,
   the contour's name suggested; `--account <name>` answers without a
   terminal, and `--yes` takes the suggested name. It refuses, changing nothing, while a process names the home in
   `CLAUDE_CONFIG_DIR` or `CODEX_HOME` or holds a file of it open, when the
   home and `~/.aacpanel` are on different file systems — the home moves by
   rename, never by a copy —, when a relative link in it leads out of it, and
   when the contour has homes of that agent already. Then it renames the home
   to `contours/<contour>/<agent>/shared`, moves the account's own entries
   into `accounts/<account>/` and links every other one from there, and leaves
   a link to the account's home at the old place: a start by hand, a wrapper,
   and another codex home whose `auth.json` is a link into this one go on
   working. It takes the home out of `AACP_CLAUDE_HOME` or `AACP_CODEX_HOMES`
   of host.env, a copy kept first, wires the panel into `shared/`, restarts
   the executor and the collector — one sudo, as at install — and puts the
   account on the map, bound at the contour, through the local listener. The
   panel binds no account at a contour whose home the host still keeps as its
   own, and learns of the move from the collector's next snapshot: `apply`
   asks again for up to half a minute. A panel that does not answer leaves
   the map to `verify`. Every change is in the manifest first, and a run that
   stopped goes on from where it stopped.
   A claude home the wrapper's registry signs in with a token file becomes an
   account on a token, and apply carries the token onto it the way the
   Accounts screen puts one: the host keeps it in a file only you read, the
   map its print, which apply shows. A file encrypted with age is decrypted
   by `age -d -i <identity>`; `--token-key <path>` names the identity, else
   the first of `~/.ssh/id_ed25519`, `~/.ssh/id_rsa` that opens the file is
   suggested. An account that holds a token keeps it, a different print
   named. A token that cannot be read leaves the account without one, never
   on the sign-in of the home: its sessions start once `verify` carries the
   token or it is put on the Accounts screen.
4. If the plan named the wrapper's registry, its owner points the registry at
   the account's home: the installer does not touch it, and while it names the
   old place the panel finds the home twice.
5. `./install.sh contour verify <home>` — the account signed in, its home in
   line with `shared/`, the link at the old place, `projects/` and `sessions/`
   read through the account's home, the wiring, host.env, the account on
   the map and, on a token, its token; one missing from the map is put there
   first, and its token carried.

A conversation begun before the move resumes on the account: its transcript
is the same file at the same path under the account's home.

`./install.sh contour rollback <home>` moves the home back while the contour
has no other account of the agent, since its sign-in would go with its home.
It refuses and names an account the map holds, to delete on the panel's
Accounts screen. The deletion keeps the account's home, sign-in and all; the
rollback takes each home left so, the codex daemon on it stopped first, to
`<install>/backups/contour-accounts/<home>/<time>/`, a directory only you may
enter, and names where. It refuses while a process works on such a home. With
the panel down it cannot tell the two kinds of account apart and refuses until
the panel answers. It stops the codex daemon of the
account's home as apply does, takes the account off the map, gives
host.env and the files of `shared/` the wiring rewrote back from their copies
— byte for byte while they hold what the move wrote; a host.env changed since
gets the home back into its list and keeps the change, and codex's hooks
changed since keep the change and are wired and trusted for the old place —,
takes the account's own entries back into `shared/`, renames it to the old
place and restarts the same two. The copies the guard set aside in
`detached/` go to `<install>/backups/contour-detached/<home>/<time>/`, out of
`~/.aacpanel`: nothing reads them, and the root is left for `migrate
rollback` to remove. The accounts of agy of the contour stay where they are,
and the rollback says so. Both kinds of backup go with `<install>` when the panel
is removed; its plan names them before anything is chosen. Nothing is copied either way: the conversations, the
memory and the sign-in are the same files before, during and after the move.

## Access from outside

- **Own domain.** A reverse proxy: `https://<domain>` → the address the answer
  to "Where does your reverse proxy reach the panel?" gave (`AACP_BIND`), port
  8776, with the headers passed through. A sample configuration is
  `deploy/nginx-aacpanel.conf`. Mind the proxy's own `client_max_body_size`:
  nginx defaults to a megabyte, and a file from a phone is cut at the proxy
  before it ever reaches the panel.
- **Tailscale.** The node runs as the container `aacpanel-tailscale`, in
  userspace mode, visible only from inside the tailnet: check it from there, or
  with `docker exec aacpanel-tailscale tailscale status`. It signs in only with
  a one-time key — signing in by the link from its log does not get through,
  because the container waits a minute for the confirmation and starts again
  with a new node key. The installer wipes the key from `.env` once the node is
  in. Beside a domain the node is a further way in with a listener of its own
  (`AACP_TS_SERVE=./deploy/tailscale/serve-leg.json`, `AACP_TS_ADDR=:8778`), so
  the panel knows where a request came from and the address map offers it.
- **Home network over TLS.** The service holds TLS itself; nginx is not needed.
  The certificate is yours to issue and renew, and only DNS-01 gets one: a
  public CA does not issue for an address in a home network, and the name in DNS
  is there for exactly that. The installer looks for pairs `<name>.crt` and
  `<name>.key` in `/etc/ssl/aacpanel` and `~/certs`; the directory is mounted
  into the container as `/tls`, and the service rereads the files when they
  change. Plain http is an option too, without a domain: the session cookie
  then goes without `Secure` and a passkey does not work there. With the home
  network as the one way in besides this machine, the passkeys live at
  localhost, and a phone signs in with a token the installer offers to make.

## A server without a desktop

A rented server with nobody at its screen takes the panel as any other host:
`./install.sh --yes --plain --agents codex,agy` with the agents you have, and
nothing in the plan needs a display. Terminal windows are the one thing it goes
without. What differs is signing in, done once over ssh as the panel's user.

- **Codex.** `codex login --device-auth` prints an address and a code, entered
  in a browser anywhere. A ChatGPT account may have to allow codes first, in its
  security settings. A daemon of codex that already runs keeps the account it
  started with: sign in before the first session, or restart the machine after.
- **Gemini.** agy keeps its sign-in in the Secret Service of a desktop, and
  with none in a file of its data directory. Say so in `host.env`, which every
  session of agy and the poll of its quota inherit, and restart the executor:

  ```bash
  echo AGY_CLI_FORCE_FILE_TOKEN_STORAGE=1 >> ~/.aacpanel/config/host/host.env
  systemctl --user restart aacpanel-exec
  AGY_CLI_FORCE_FILE_TOKEN_STORAGE=1 agy login --no-browser
  ```

  It prints an address of Google and waits for the code the page gives. The
  file is `~/.gemini/antigravity-cli/antigravity-oauth-token-unified`, readable
  by you alone (`0600`): whoever reads it is signed in as you. It belongs to
  `~/.gemini`, so the home of an account of a working contour is not signed in
  by it: on such a host keep Gemini in the personal contour.

Both sign-ins outlive a restart of the machine: `codex login status` and `agy
login --status` tell.

**The sandbox of codex on Ubuntu.** Ubuntu 23.10 and later keeps programs from
making user namespaces, and codex's sandbox does not start: it asks you before
every command, a `cat` included, saying so. On Ubuntu 24.04 the package of
bubblewrap brings no profile that allows it, and codex's documentation has it
loaded from another one:

```bash
sudo apt install bubblewrap apparmor-profiles
sudo install -m 0644 /usr/share/apparmor/extra-profiles/bwrap-userns-restrict /etc/apparmor.d/
sudo apparmor_parser -r /etc/apparmor.d/bwrap-userns-restrict
bwrap --unshare-user --ro-bind / / true && echo ok
```

**Pictures.** Codex draws only on a paid plan of ChatGPT: on the free one it has
no tool for it and says so. The feed shows a picture an agent puts there with
the panel's `file_send`; the path in its words is only a link. A rule of the
contour has every new session do it — on the map, the contour's rules: "Show a
finished picture to the person with the `file_send` tool of the aacpanel server:
its path and a short caption."

## When the installer stops

| Where | What it says | What to do |
|---|---|---|
| `install.sh` | go.dev does not answer | the network, or `HTTPS_PROXY` |
| `install.sh` | go`<version>` does not match the checksum go.dev publishes | run again; a download that keeps not matching is a report worth sending |
| Check the machine | a line with `stop:` | the command in that line, then `./install.sh` again |
| Root part | sudo needs a password, and there is no terminal to type it at; or you said No | an administrator runs the `sudo bash <clone>/deploy/install/root.sh apply …` the stop prints, then `./install.sh` goes on |
| Root part | `<state>` exists and belongs to another user | `sudo chown -R <user>:<group> <state>`, or remove it |
| Root part | the collector does not write `<state>/state.json` | `journalctl -u aacpanel-agent@<user> -n 30`; most often the clone moved after the install and `AACP_REPO` in `host.env` names where it was |
| User manager | the user systemd manager did not come up after linger | `systemctl status user@<uid>` |
| Install claude | `https://claude.ai/install.sh` did not download, or gave no installer script | the network or `HTTPS_PROXY`; a page instead of the script is claude.ai not serving the region |
| Install claude | Anthropic's native installer did not install claude | the lines above are its own: `curl -fsSL https://claude.ai/install.sh \| bash` runs it by hand, then `./install.sh` goes on |
| Build the executor | no room left on the disk; modules did not download from `proxy.golang.org`; the Go is not of this machine's architecture | room; the network or `HTTPS_PROXY`; the architecture |
| Executor unit | the socket did not appear | `journalctl --user -u aacpanel-exec -n 30` |
| Executor unit | `226/NAMESPACE` | an older unit: `./install.sh` puts the unit of this tree in place |
| Executor unit | the socket directory belongs to root | docker made it before the executor ran: `sudo rmdir /run/user/<uid>/aacpanel-exec`, then `./install.sh` |
| Docker cleanup timer | the timer is not active and enabled after it was enabled | `systemctl --user status aacpanel-docker-gc.timer` |
| Panel stack | the image build stopped on a vulnerability published after this release | `./install.sh update`, or knowingly `./install.sh --skip-vulncheck` |
| Panel stack | a port the panel publishes is taken | `ss -ltnp` names who holds it |
| Panel stack | a container of a name the panel takes belongs to something else | `docker ps -a`; remove or rename it |
| Panel stack | `/healthz` did not answer with the store connected | `docker compose logs aacpanel`; a wrong `AACP_BIND` |
| App role | the panel's password was refused | `./install.sh` again: the step sets the password anew |
| Tailscale | the node did not sign in | the key expired or a one-time key was used already: a new key, then `./install.sh` |
| Tailscale | the tailnet gives the node no name with a certificate | MagicDNS and HTTPS Certificates in the tailnet admin console → DNS |
| Claude settings | a `settings.json` does not parse; nothing was written to it | `python3 -m json.tool <file>` shows where |
| Claude settings | `claude mcp add` failed | `claude --version`, and the lines above it |
| Codex hooks and tools | `config.toml` names the hooks' trust or the server `aacpanel` in a line the installer does not edit; nothing was written | write the server as the tables `[mcp_servers.aacpanel]` and `[mcp_servers.aacpanel.tools.<tool>]`, or take it out, then `./install.sh` |
| Install agy | `https://antigravity.google/cli/install.sh` did not download, or gave no installer script | the network or `HTTPS_PROXY` |
| Install agy | Google's install script did not install agy | the lines above are its own: `curl -fsSL https://antigravity.google/cli/install.sh \| bash` runs it by hand, then `./install.sh` goes on |
| Antigravity tools | `mcp_config.json` or `settings.json` of agy does not parse, or holds `mcpServers`, the server `aacpanel`, `permissions` or `permissions.allow` in another shape; neither file was written | `python3 -m json.tool <file>` shows where; fix it, then `./install.sh` |
| Map | a contour of that name stands for another account | `--contour <dir>=<name>`, or rename it on the Profiles screen |
| Check | a link of the chain is broken | the line under it says where to look |

Every command a run gives, with its whole output, is in its journal,
`<install>/log/<date>-<time>-<command>.log`. No secret is there: none goes on a
command line, the output of a command that prints secrets is not kept, and
whatever a command echoes back of one is cut out.

## When the panel misbehaves

| Symptom | Where to look |
|---|---|
| the panel does not open | `docker compose logs aacpanel`, `docker compose ps` |
| the screens are empty, "the collector is not writing" | `journalctl -u "aacpanel-agent@$USER" -f`; most often a wrong `AACP_REPO` |
| "the executor is unavailable" | `journalctl --user -u aacpanel-exec -f`; linger; the socket must belong to the uid from `AACP_UID` |
| the panel is down and a session on the stream is needed | `~/bin/aacpanel-exec -sessions` names the sessions on the stream, `~/bin/aacpanel-exec -console <name>` moves one into tmux under the same account, then `tmux attach -t <name>`; the holders outlive a restart of the executor |
| the token is accepted, but the sign-in screen comes back empty | a cookie with `Secure` was dropped over http: an address without a certificate needs `AACP_SECURE=0` |
| the "cookie without Secure" chip in the header | the panel is opened over https while `AACP_SECURE=0` stayed: remove the line and recreate the container |
| a session opens without a window | an empty `AACP_TERMINAL` or a machine without `DISPLAY`; the button in the conversation header opens a window where there are graphics |
| the window opened, but it is not on the screen | `DISPLAY` points at a service display; the right one is named by `systemctl --user show-environment` |
| the limits of an account are empty or old | `journalctl --user -u aacpanel-exec` names a probe that failed; without the status line they come from the probe alone |
| there is a button, and the journal says "unknown action" | the executor is of an older tree: `./install.sh update` |
| a session on the stream answers that it was started before the panel could do this | its holder runs the executor it was started with: restart the session, the conversation is kept |
| the feed of a session on the stream broke after claude updated itself | `make stream-contract` names the request that changed: every request the feed needs against the installed claude, a dozen short turns on haiku |
| `Failed to connect to bus` from `systemctl --user` | linger is off, or you signed in without a logind session |
| the feed is visible from the phone, but there is no switch to the terminal | that is by design: `AACP_TERM_PUBLIC=0` |
| the projects screen is empty although there are projects on disk | there is no contour on the map yet: the button is on that same screen |

Boundaries that do not get fixed: passkeys, PWA and pushes work only in a secure
context — https or localhost. That is a browser's condition, not the panel's.

---

# Part 2. By hand, or by an agent — what each installer step does

This is the installer written out: the same steps in the same order, named as
the installer names them. It is for a machine where the installer stopped and
the stop cannot be fixed, or where it does not run at all — another family of
Linux, say. Each step says how to tell it is done already, what to do, how to
check it, and what the installer would have written into its manifest.

**For an agent carrying this out:**

- One step at a time, in this order. A step whose check fails stops the work:
  report the check and what it printed, and go no further.
- **Ask the person first** before anything that cannot be taken back or that
  reaches past this machine: every command as root (show it whole), adding the
  user to the `docker` group, replacing or deleting a file you did not make,
  `docker volume rm`, changing `AACP_RP_ID` once a device is enrolled, turning
  the terminal on for other devices, the Tailscale key, and signing in to claude.
- Secrets are never printed: they are drawn straight into their file, or handed
  to a program through its environment, and no report, log or message of yours
  carries one. `docker compose config` without `-q` prints them all.
- A line of the manifest is written before the change it stands for, not after.

**The manifest** is `<install>/manifest.tsv`, a line a change, four fields
separated by a tab: the step, the kind, the target, and what uninstall needs to
know — `created`, `adopted`, `by-installer`, `data`, `sha=<sha256>`,
`orig=<copy>`. The first line is the directory itself:

```
manifest	dir	/home/dev/.local/state/aacpanel-install	created
```

A file that was there before is copied into `<install>/backups/` first, named
after its path without the leading slash and with every `/` turned into `_`:
`/home/dev/.claude/settings.json` goes to
`<install>/backups/home_dev_.claude_settings.json.orig`, and the line names it
as `orig=`. With a manifest, `./install.sh uninstall` takes the install back
and `./install.sh` treats it as its own. Without one, `./install.sh` finds the
install by hand and offers to take it over, marking each thing `adopted`, which
uninstall removes only where it knows it for the panel's beyond doubt; and
"Removing the panel" below takes it away by hand.

## What the machine needs

| What | Check | Without it |
|---|---|---|
| Linux with systemd 249 or newer as PID 1 | `systemctl --version` | there is nothing to install |
| docker, the system daemon, and compose v2 2.18.0 or newer | `docker compose version` | the service and the database will not come up |
| docker without sudo | `docker version` — the call itself, not `command -v` | half the steps will need rights |
| tmux | `tmux -V` | **no session will open**, in tmux or on the stream: a session in tmux lives there and the window is only attached to it, and a session on the stream goes into tmux when it is moved there |
| python3 3.9 or newer | `python3 -V` | the collector will not start, the panel is blind |
| Go of the version `go.mod` names | `go version` | the executor cannot be built |
| git, openssl | `git --version`, `openssl version` | the secrets below are drawn by `openssl` |
| an agent: claude, codex or agy, at least one | `claude --version`, `codex --version`, `agy --version` | there is nothing to show; S5a installs claude, S5b codex, S5c agy |
| a terminal | `command -v konsole` (or your own) | no windows onto sessions — the normal mode for a machine without graphics |

On Debian and Ubuntu:

```bash
sudo apt install docker.io tmux python3 git openssl
sudo apt install docker-compose-v2   # Ubuntu; on Debian 13 the package is docker-compose
sudo usermod -aG docker "$USER"      # then log in again
```

The `docker-compose` of Debian 12 is compose v1, which the panel does not come
up on: there docker and its compose plugin come from `download.docker.com`.

**About Go.** Distributions ship an older Go than `go.mod` names. With the
default `GOTOOLCHAIN=auto` the first build downloads the toolchain it needs;
with `GOTOOLCHAIN=local` it fails complaining about the version. `./install.sh
plan` downloads that very Go into
`${XDG_CACHE_HOME:-~/.cache}/aacpanel-install/go<version>/bin/go` and changes
nothing else, on any machine where it runs.

## S2. The answers

Every answer lands in one of three places: the machine description
`<hostenv>`, the clone's `.env`, or the settings of the agents. The installer
takes the first option of each question unless told otherwise; where that
option comes from is what to do by hand as well. A key that is there with an
empty value and a key that is not there are different answers: `AACP_TERMINAL=`
means "no windows", no `AACP_TERMINAL` means the built-in default.

Over an earlier install the first question is *Keep the current settings?* —
yes, every answer as it was written; or review them, the cursor on each current
answer; or change only how the panel is reached. Its answers come from the
`host.env`, the `.env` and the settings already there.

**Agents** — asked first.
- *Which agents do you use?* — claude, codex, agy, or several, and at least
  one: the ones found on the machine checked, over an earlier install the ones
  it chose, as `AACP_AGENTS` of `host.env` names them, whatever of them is
  wired now, and over one made before that choice the ones it wired, the
  settings of a claude account carrying the panel's hooks, a
  codex home of `host.env` carrying its hooks or its server, or `~/.gemini`
  carrying its server, its rules or its hooks. A flag of an agent's own questions —
  `--claude`, `--account`, `--codex`, `--codex-home`, `--agy` and the like —
  checks it too. `--agents claude,codex`. An agent left out has
  no questions, steps or checks; one an earlier install wired is taken off,
  its settings given back as uninstall gives them and the update timer of
  codex removed. The answer goes into `host.env` as `AACP_AGENTS` (S3), and
  the panel offers the agents it names alone.

**This machine**
- *What does the panel call this machine?* — the kernel's host name up to the
  first dot (`/proc/sys/kernel/hostname`). `AACP_HOST`. Metrics history is keyed
  by it: a new name starts a new history.
- *Name of the home session (the machine's own agent session)?* — the host name
  in lower case. `AACP_HOME_SESSION`.
- *Where do your projects live?* — the children of the home directory, `/srv`
  and `/opt` that hold a project three levels down or less — a directory with
  `.git`, a `.claude` directory or `CLAUDE.md`, or one claude has opened — the
  fullest checked; with none of them, the home directory itself.
  `AACP_PROJECT_ROOTS`, the roots joined by `:`, and `AACP_PROJECT_SCAN`, the
  same without the home directory, which is never walked whole.
- *Where does the panel keep its state?* — `/var/lib/aacpanel`.
  `AACP_STATE_DIR`, in `host.env` and in `.env`.
- *Move the panel's configuration into ~/.aacpanel?* — asked once, of an
  install made before the panel's configuration directory: Not now, kept in
  `host.env` as `AACP_CONFIG_MOVE=later`, after which each update's report
  names `./install.sh migrate plan`; Yes runs `migrate apply` after the steps
  of the run, and the plan lists the move last, in the lines of
  `migrate plan`. `--move-config yes|later`.

**Session windows** — the terminal, the start and the display only where there
is a display; the locale always.
- *How should the panel open a window to a session?* — the first of these on
  `PATH`: `konsole`, `gnome-terminal --`, `xfce4-terminal -e %s`,
  `alacritty -e`, `kitty`, `wezterm start --`, `xterm -e`; otherwise no windows.
  A template of your own takes `%s` where `tmux attach` goes. `AACP_TERMINAL`,
  written empty for no windows.
- *Open a window when a session starts?* — yes. `AACP_TERMINAL_AUTO`, `1` or `0`.
- *Which display do the windows open on?* — the `DISPLAY` of the user manager
  (`systemctl --user show-environment`), then the sockets in `/tmp/.X11-unix`.
  `DISPLAY`, empty without windows.
- *Which locale do sessions run in?* — `$LANG` when `locale -a` has it, else
  `C.UTF-8`; only UTF-8 locales, since without one non-ASCII text turns into
  question marks. `AACP_LANG`.

**Claude**
- `AACP_TASK_SUMMARY_MODEL` selects the model of task report summaries written by
  Claude; the executor defaults to `sonnet`. Codex and Gemini do not read it.
- *What starts claude?* — what `command -v claude` gives, the link kept as it
  is so that an update of claude reaches the panel; off `PATH`,
  `~/.local/bin/claude`, where the native installer puts it; a wrapper of your
  own instead, where the accounts need one. `AACP_CLAUDE`.
- *Which claude accounts does the panel serve?* — `~/.claude` and every
  `~/.claude-*` holding what claude puts there (`.credentials.json`,
  `settings.json`, `projects`, `sessions`, `statsig`), `~/.claude` checked.
  `AACP_CLAUDE_HOME`, joined by `:`; each account is wired in S12 and becomes a
  contour in S13.
- *How are sessions kept?* — on the stream: the panel speaks claude's own
  protocol, and tmux stays as the way back. In tmux, claude runs in a terminal
  and the panel types the keys. The launch parameter `transport` of the contours
  S13 makes.
- *Sign in to `<account>` now?* — for an account without a sign-in: now, at a
  terminal. `CLAUDE_CONFIG_DIR=<account> claude`, `/exit` when done; for
  `~/.claude` plain `claude`. The accounts left for later go into
  `AACP_SIGN_IN_LATER`, joined by `:`, so that a run keeping the settings does
  not open claude for them again.

**Codex** — when codex is chosen.
- *What starts codex?* — see `AACP_CODEX` in S3; where the run installs codex,
  `~/.local/bin/codex`, where OpenAI's install script links it.
- *Which codex homes does the panel watch?* — the homes `host.env` lists, or
  `~/.codex`, codex's own. `AACP_CODEX_HOMES`, joined by `:`. Each home that is
  there gets the hooks and the server of S12a; a home codex has not made yet is
  watched all the same and gets them from the run after codex's first start in
  it — the plan and the report say so.

- *What starts agy?* — the program `AACP_AGY` of an earlier install names, on
  `PATH`, or `~/.local/bin/agy`. The answer goes into `host.env` as
  `AACP_AGY`: the run after keeps a wrapper of your own, and the executor's
  poll of agy's quota runs the program it names.

**Prerequisites** — asked only for what the check found missing, yes each:
*docker is not installed. Install it with apt as part of the root step?*,
*docker compose v2 is missing…*, *tmux is missing. Install it?* — the packages
of S4; and for an agent chosen and missing, *claude is not installed. Install
it with Anthropic's native installer?* — S5a — and *codex is not installed.
Install it with OpenAI's install script?* — S5b — and *agy is not installed.
Install it with Google's install script?* — S5c — each with curl among the
packages of S4 on a machine with neither curl nor wget, and then *What starts
claude?* suggests `~/.local/bin/claude`, *What starts codex?*
`~/.local/bin/codex` and *What starts agy?* `~/.local/bin/agy`. A no stops the run with the command that installs it by
hand.

**Kit** — *What goes into this install?* The parts and what each puts where:

| Part | Checked | What it puts in place |
|---|---|---|
| Question relay | always | the `PreToolUse` hook on `AskUserQuestion`, `aacpanel-exec hook ask-hook` |
| Limits snapshot | always | the status line, `aacpanel-exec statusline`, before yours |
| Panel tools | always | the MCP server `aacpanel` with allow rules for the checklist, the role, publishing and deleting a brief, the call to the person, the notepad of secrets, requests, readiness and the session's own close, the list, the stop and the log of its observers, and its alarms — a letter, opening a session and starting an observer still ask, and so does the restart without Self-restart; `CLAUDE_CODE_MAX_MCP_DESCRIPTION_LENGTH` in the `env` of the settings, so that a session started by hand keeps the server's word whole; in every codex home, the server and the approval of the same tools (S12a); in agy's home, the server and the allow rules of the same tools (S12b); answered briefs of the directory are named at the handshake |
| Page copies | yes | the `PostToolUse` hook on `Artifact`, `aacpanel-exec hook artifact-copy` |
| Context cap | on the project map | the service coordinates saving and restarting; no hook is installed |
| Checklist nudge | yes | the `Stop` hook, `aacpanel-exec hook checklist-reminder`; not in agy's home, whose sessions it cannot read (S12b) |
| Self-restart | yes | the allow rule `mcp__aacpanel__session_restart` |
| Prompt stamp | yes | the `UserPromptSubmit` hook, `aacpanel-exec hook prompt-stamp`, and the marks of the role it told `<state>/role-*.state`, swept on each prompt once untouched for seven days. After a restart, a resume or a reopen the session's role reaches the model only through the stamp: claude keeps the word of the server a conversation started with; in agy's home on `PreInvocation`, once a new input (S12b) |
| Background work | no | the `Stop` hook, `aacpanel-exec hook background-reminder`, and its marks in `<state>/background-reminder/`; in agy's home as well (S12b) |
| Heavy-run queue | no | the `PreToolUse` hook on `Bash`, `aacpanel-exec hook heavy-gate`: a test or a build run outside the host's queue is refused, with the same line through `aacpanel-exec -heavy` to run instead; in every codex home as well (S12a), and in agy's home on `run_command` (S12b) |
| Docker cleanup | no | the weekly timer `aacpanel-docker-gc.timer` and its service, user units: S8a; left out over an install that has them, they go |
| Tailscale, Home network TLS, Own domain | no | the ways in, with the questions of the next block |
| Test database | no | S10a |

An addition a script of your own already does on this machine is left out: two
hooks on one event give two stamps in every message.

**Access** — only for the ways in the kit holds.
- *Tailscale auth key (one-time, admin console → Settings → Keys)* — nothing to
  suggest. `TS_AUTHKEY`, until the node signs in.
- *Node name in the tailnet?* — `aacpanel`. `AACP_TS_HOSTNAME`.
- *Which address should the panel listen on in the home network?* — the IPv4
  addresses of `ip -4 -o addr`, loopback, docker, bridges, `veth`, Tailscale
  and WireGuard left out. `AACP_LAN_BIND`.
- *Certificate and key of the home-network address?* — the pairs `<name>.crt`
  and `<name>.key` in `/etc/ssl/aacpanel` and `~/certs`; or plain http, where
  there is no domain. See S6 for the keys it writes.
- *Domain of the panel?* — nothing to suggest. `AACP_PUBLIC_URL`, and the
  passkey keys.
- *Where does your reverse proxy reach the panel?* — `127.0.0.1` for a proxy on
  this machine, the `docker0` address for one in a container, a WireGuard
  address for one on another machine, the home addresses. `AACP_BIND`.
- *How does a phone sign in over the home network?* — asked only when the home
  network is the one way in besides this machine: the passkeys then live at
  localhost, which a phone cannot open. With a token. `AACP_TOKEN`.
- *Terminal of live sessions from other devices?* — no. Yes is raw input into a
  live session past the confirmation gate, a shell as you from wherever the
  panel is reachable. `AACP_TERM_PUBLIC`.
- Moving the passkeys — asked only when the kit moves their home: *type the new
  address to go on*, since every enrolled passkey is void after it.

**More settings** — *Tune more settings?* No, unless asked:
- *Which cores should sessions run on?* — no binding: the system picks the
  cores, including with `--yes` or in plain mode. Efficiency cores are offered
  only when `/sys/devices/cpu_atom/cpus` lists them, with that list in the
  option. Typed cores take systemd's numbers and ranges, checked against this
  machine; a bad answer stays open for correction. A valid current setting is
  offered too; an invalid one is explained under the question. `AACP_CORES`
  in `host.env`, shared by sessions and their windows, terminals, codex and
  observers. Leaving tuning off keeps the file's value.
- *Which local services should the Machine screen probe?* — the ports `ss`
  finds listening, the panel's own left out; none checked. `AACP_PROBE_PORTS`
  in `host.env`, `name=host:port` joined by commas.
- *Contact for push services?* — `mailto:` the `git config user.email` of the
  clone, or left to the panel, which names its passkey address.
  `AACP_PUSH_CONTACT`.
- *How long does a sign-in last?* — 24 hours idle, 30 days at most, the defaults
  of the compose file; or 30 minutes and 12 hours. `AACP_SESSION_IDLE`,
  `AACP_SESSION_MAX`.

**Map**
- *Name of the contour for `<account>`?* — `personal` for `~/.claude`, the name
  of the directory without `.claude-` for the others.
- *Create a group for your projects?* — `Projects`.
- *Which projects go into the group?* — the projects under the roots, those
  claude opened in the last two weeks checked.

## S2a. `layout` — Panel configuration

A fresh install only; an install made before it keeps its configuration where
it is. An `AACP_ROOT` that names the home or a directory above it, symlinks
resolved, is refused — by the check of the machine and again by the step,
before anything is made there: unset it, or point it at a directory of its own.

- **Done when** `<home>/.aacpanel` and its `config/host`, `config/tls` and
  `config/lego` are directories of yours with mode 0700, and `layout` there
  reads `1`.
- **Do.** As you, the directories first and the marker last — the marker sends
  every process to them:

  ```bash
  install -d -m 0700 ~/.aacpanel ~/.aacpanel/config/host ~/.aacpanel/config/tls ~/.aacpanel/config/lego
  printf '1\n' > ~/.aacpanel/layout && chmod 600 ~/.aacpanel/layout
  ```

- **Check.** `stat -c '%a %U' ~/.aacpanel ~/.aacpanel/config/*` says `700` and
  you for each.
- **Manifest.** `layout	dir	<dir>	created` for each directory made, then
  `layout	file	<home>/.aacpanel/layout	created`.

## S3. `hostenv` — Host description

The one file all three processes read at startup: the service in its container,
the collector and the executor.

- **Done when** `<hostenv>` holds every key of the answers with its value.
- **Do.** Start from the commented template `deploy/host.env.example` and fill
  in the answers of S2, plus two keys the machine gives: `AACP_REPO=<clone>` —
  the collector starts from there — and `AACP_UNIX_USER=<user>`. A key is set
  on its own line, the live one or where the template has it commented out;
  never two lines for one key. Where the directory of `<hostenv>` is yours
  already — `config/host` of S2a, or a state directory of an earlier install —
  write the file in place. Where it is not there yet, keep it aside for S4:
  the installer writes it to `<install>/host.env.staged`.
- **Check.** Every key of the answers is in the file, and `AACP_TERMINAL` is
  there even when empty.
- **Manifest.** `hostenv	file	<hostenv>	created`, or `orig=<copy>` for
  a file that was there; for a staged file,
  `hostenv	file	<install>/host.env.staged	created`.

Among the keys the template carries and no question asks is how many processes
parse transcripts for usage (`AACP_USAGE_WORKERS`). One key the executor reads is not
in the template: `AACP_LIMITS_EVERY`, how old the snapshot of a contour's
limits may grow before the executor renews it with a probe — a `claude -p` on
haiku that says one word. A minute by default, in Go duration form (`30m`),
never under a minute. Its price is a claude start and a word on haiku for every
contour every minute, out of the very limit it reads. The executor looks once a
minute and renews a snapshot that would age past the interval before its next
look, so a terminal of the contour, whose status line keeps the snapshot fresh,
spares a probe only under a longer interval. With agy served, the same interval paces
the reading of agy's quota: `agy usage --json`, which takes no turn of a model,
in a unit of its own on the desktop's bus. A host with no agy found starts no
such unit.

`AACP_CLAUDE_REGISTRY` points at the registry of a contour router, if the
machine has one: a line an account, `name | prefix | config dir | token file`,
where the prefix is the directory a session must start under to go into that
account and `*` takes every directory no other line does. The collector reads
the accounts from it after `AACP_CLAUDE_HOME`, and a new contour on the map is
taken from them — without a registry a contour's paths are typed by hand.

`AACP_TOKEN_OWNERS_DIR` optionally names the wrapper's directory of `<pid>.json` marks (`pid`, `procStart`, `profile`, `owner`); the collector checks `/proc/<pid>/stat` before using the owner for the account badge, and empty disables it.

`AACP_CODEX_HOMES` names the codex accounts the panel watches, joined by `:`
like the claude ones; unset or empty, it is `~/.codex`. With codex on the
machine the installer asks *Which codex homes does the panel watch?* and writes
the answer here. The panel shows the conversations of each of them under the contour it pairs
with. A home is named the way a claude account is — `~/.codex` is the personal
one, any other directory its name without the leading dot — and pairs with the
claude account of that name: the registry's name where the registry holds the
account, the directory's otherwise, so `~/.claude-work` is `claude-work`.
Failing that, it pairs with the contour the installer put on the map under
that name: `work` for the same account. So `~/.codex-profiles/claude-work` and
`~/.codex-profiles/work` both serve `~/.claude-work`. Where both are listed,
the one named after the account wins and the other stands as a contour of its
own; of two homes of one name, the first listed. A contour renamed on the map
after the install pairs only by its account's name: the host does not read the
map. New of a project whose agent is codex starts in the home its contour
pairs with, and a contour with none is refused. The executor and the collector
read the key, each at its start.

`AACP_AGENTS` names the agents the run serves, joined by commas as `--agents`
takes them — names, not paths, so not by `:` — and the installer writes it on
every run. The executor and the collector list the contours and homes of those
agents alone: one left out has no claude contour, `~/.claude` included, no
codex home, `~/.codex` included, and no daemon; no session of it starts or
resumes — the panel refuses it before the executor is asked — no account of it
is made, and neither the sheet of New nor the form of a new account offers it.
Its own keys stay, for a run that chooses it again. Unset or empty, every
agent is served, as before the installer wrote the key. When neither the map
nor a launch request names an agent, the panel starts the first agent listed in
`AACP_AGENTS` (Claude when unset). The executor and the
collector read it, each at its start.

`AACP_CODEX` names the codex program the panel starts the daemon of a home and
codex in tmux with. With a codex home or program found, the installer asks
*What starts codex?* and writes the answer here. Its default keeps `host.env`,
then tries the installer's `AACP_CODEX`, `PATH`,
`~/.codex/packages/standalone/current/bin/codex` and `~/.local/bin/codex`, in
that order. Checks and updates keep the same answer. Without this key the
executor tries the standalone program, then its own `PATH`. The panel
sets `CODEX_HOME` itself, so a wrapper that picks the home by the directory
overrules it — on such a machine `AACP_CODEX` names the codex program itself,
or a New waits for a daemon in a home that never gets one and says so.

`AACP_CORES` names the cores every unit the executor starts runs on — a
session in tmux or on the stream with its window, a terminal of the panel, a
codex daemon, an observer — as systemd's `CPUAffinity=` takes them: core
numbers and ranges apart by commas, `8-23` or `0,2,4-7`. Unset, the units run
where the system puts them. The question is under *Tune more settings?*,
with no binding as its default. On a machine with two
kinds of core, naming the efficient ones keeps the fast ones for the person at
it; on an Intel processor of that kind the kernel lists the efficient ones in
`/sys/devices/cpu_atom/cpus`. The executor reads the key at its start. A value
systemd would not take, or one naming a core the machine does not have, is
logged with the key and the reason, and the executor runs without affinity:
a carried description must not take the panel down, at the cost of leaving
core placement to the system. A unit already running keeps the
cores it started on. A drop-in of the machine's own that sets `CPUAffinity=`
for the transient units of the user (`~/.config/systemd/user/run-.service.d/`)
adds its cores to the panel's — systemd merges the two — so the setting
narrows nothing until that drop-in is gone.

## S4. `root` — Root part

Everything as root, in one call. **Ask the person first**, with the command
whole. By the script, which prints a manifest line before every change:

```bash
sudo bash <clone>/deploy/install/root.sh apply --user <user> --state <state> \
  --host-env <hostenv> --package tmux
bash <clone>/deploy/install/root.sh apply --user <user> --dry-run   # what it would do, without root
```

`--package` takes only `tmux`, `curl`, `docker.io`, `docker-compose-v2`,
`docker-compose-plugin` and `docker-compose` — curl for claude's native
installer on a machine with neither curl nor wget; `--host-env` only when the
description is not `<state>/host.env`; `--staged <install>/host.env.staged`
only when S3 staged the file. Or the same by hand, as root:

| | Done when | Do | Check | Manifest |
|---|---|---|---|---|
| a. packages | `dpkg-query -W -f='${Status}' <pkg>` says `install ok installed` | `apt-get install -y --no-install-recommends <pkg>…`; on "Unable to locate", `apt-get update` first | `command -v <name>` | `root	pkg	<pkg>	by-installer` |
| b. the docker group | `id -nG <user>` holds `docker` | only when docker was installed now: `usermod -aG docker <user>`; the rest of the work reaches docker as `sg docker -c '…'` until the next login | `id -nG <user>` | `root	group	docker <user>	by-installer` |
| c. the state directory | it is there and belongs to `<uid>` | typed as you, so that the ids are yours: `sudo install -d -m 0755 -o "$(id -u)" -g "$(id -g)" <state>`. A directory that belongs to another user is left as it is — it is another install's: `chown -R` it only with the person's word | a file can be written into it as `<user>` | `root	dir	<state>	created` |
| d. the machine description | `<hostenv>` is the file of S3 | only when S3 staged it: `install -m 0644 -o <uid> -g <gid> <install>/host.env.staged <hostenv>` | the keys are there | `root	file	<hostenv>	created`, or `replaced` |
| e. linger | `/var/lib/systemd/linger/<user>` exists | `loginctl enable-linger <user>` | the file is there | `root	linger	<user>	by-installer` — only when it was not on |
| f. the collector's unit | `/etc/systemd/system/aacpanel-agent@.service` is the shipped one | `install -m 0644 deploy/systemd/aacpanel-agent@.service /etc/systemd/system/`, then `systemctl daemon-reload`. For a description or a state directory other than the default, change two lines of the installed file and nothing else: `EnvironmentFile=-<hostenv>` and `ReadWritePaths=<state>`, both whole — systemd expands no variable in them, and `%h` of a system unit is root's home | `systemctl cat aacpanel-agent@<user>` | `root	sysunit	/etc/systemd/system/aacpanel-agent@.service	created sha=<sha256 of the file>` |
| f2. the collector's socket | `/etc/systemd/system/aacpanel-agent@.socket` is the shipped one, `systemctl is-enabled` and `is-active` | `install -m 0644 deploy/systemd/aacpanel-agent@.socket /etc/systemd/system/`, `systemctl daemon-reload`, then `systemctl enable --now aacpanel-agent@<user>.socket` — before the collector, which takes the socket at its start. Over a collector that runs already PID 1 refuses to listen: `systemctl enable aacpanel-agent@<user>.socket` and `systemctl restart aacpanel-agent@<user>.service`, which starts the socket first | `stat -c '%U %a %F' /run/aacpanel-seen/seen.sock`: `<user> 600 socket` | `root	sysunit	/etc/systemd/system/aacpanel-agent@.socket	created sha=<sha256 of the file>`, `root	enabled	system aacpanel-agent@<user>.socket	by-installer` |
| g. the collector | `systemctl is-enabled` and `is-active` | `systemctl enable --now aacpanel-agent@<user>.service` | `is-active`, and `<state>/state.json` fresh within 30 seconds | `root	enabled	system aacpanel-agent@<user>.service	by-installer` |

Linger comes before the first `systemctl --user` of the next step: it is what
keeps the user's manager, and `/run/user/<uid>`, alive without a login. If the
collector does not write — `journalctl -u aacpanel-agent@<user> -n 30`; most
often `AACP_REPO` names a place the clone is not.

The socket the executor asks the collector on, `seen.sock`, is bound by PID 1,
not by the collector. The executor runs in a user namespace of its own, and
AppArmor on Ubuntu 23.10 and later (`kernel.apparmor_restrict_unprivileged_userns`)
refuses a connect from there to a socket bound inside the mount namespace of a
sandboxed unit, the collector's. A socket PID 1 binds takes the connect, and
the collector keeps its sandbox. A collector handed no socket binds one in
`/run/aacpanel-agent` itself, and the executor asks there while
`/run/aacpanel-seen` has none.

## S5. `usermgr` — User manager

- **Done when** `systemctl --user is-system-running` answers `running` or
  `degraded`, with `XDG_RUNTIME_DIR=/run/user/<uid>`.
- **Do.** Over ssh without a logind session, from a runner or under `sudo -u`,
  reach the manager by its address:
  `export XDG_RUNTIME_DIR=/run/user/<uid> DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/<uid>/bus`,
  and wait for the socket `/run/user/<uid>/bus` to appear, fifteen seconds at
  most.
- **Check.** The same `systemctl --user is-system-running`. `Failed to connect to
  bus` means linger is off or `user@<uid>` did not come up:
  `systemctl status user@<uid>`.
- **Manifest.** Nothing.

## S5a. `claude-install` — Install claude

Only on a machine without claude, with claude chosen, and only with the
person's yes. As the user,
never as root: the native installer puts everything under the home directory,
and under sudo it would land in root's.

- **Done when** `<claude> --version` answers, `<claude>` being the answer to
  *What starts claude?* — `~/.local/bin/claude` for the native installer.
- **Do.** Anthropic's native installer, as its documentation gives it:

  ```bash
  curl -fsSL https://claude.ai/install.sh | bash
  ```

  The installer fetches the same script with its own HTTP client and runs
  `bash <install>/claude-install.sh`, then deletes the file. The script needs
  curl or wget for its own downloads: on a machine with neither, S4 installs
  curl first (`root	pkg	curl	by-installer`, named and left at uninstall like
  the other packages).
- **Check.** `~/.local/bin/claude --version` prints a version. Signing in is
  the question of S2, not this step.
- **Manifest.** `claude-install	pkg	claude	by-installer native`, before the
  script runs. Uninstall names it and leaves it, as it leaves the packages of
  apt: `rm -f ~/.local/bin/claude && rm -rf ~/.local/share/claude` removes it.

## S5b. `codex-install` — Install codex

Only on a machine without codex, with codex chosen, and only with the person's
yes. As the user, never as root, and without npm.

- **Done when** `<codex> --version` answers, `<codex>` being the answer to
  *What starts codex?* — `~/.local/bin/codex` for the install script.
- **Do.** OpenAI's install script, as the README of `openai/codex` gives it:

  ```bash
  curl -fsSL https://chatgpt.com/codex/install.sh | sh
  ```

  The installer fetches the same script with its own HTTP client and runs
  `sh <install>/codex-install.sh` with `CODEX_NON_INTERACTIVE=1`, so that the
  script asks nothing — neither to start codex nor to take away a codex of
  npm — and without `CODEX_HOME`, so that the releases go under `~/.codex`;
  then it deletes the file. The script checks the download against the sums
  the release publishes, and needs `tar` and curl or wget: on a machine with
  neither of the two, S4 installs curl first.
- **Check.** `~/.local/bin/codex --version` prints a version.
- **Manifest.** `codex-install	pkg	codex	by-installer native`, before the
  script runs. Uninstall names it and leaves it: `rm -f ~/.local/bin/codex
  ~/.local/bin/codex-code-mode-host && rm -rf ~/.codex/packages/standalone`
  removes what the script put there — OpenAI documents no removal of its own —
  and the block the script marks `# >>> Codex installer >>>` in the profile of
  your shell, where it added `~/.local/bin` to `PATH`, is yours to take out.

## S5c. `agy-install` — Install agy

Only on a machine without agy, with agy chosen, and only with the person's
yes. As the user, never as root.

- **Done when** `<agy> --version` answers, `<agy>` being the answer to
  *What starts agy?* — `~/.local/bin/agy` for the install script.
- **Do.** Google's install script, as the documentation of Antigravity gives
  it:

  ```bash
  curl -fsSL https://antigravity.google/cli/install.sh | bash
  ```

  The installer fetches the same script with its own HTTP client and runs
  `bash <install>/agy-install.sh`, then deletes the file. The script downloads
  the build of the machine's platform, checks it against the SHA-512 sum the
  release names, puts it into `~/.local/bin/agy` and runs `agy install`, which
  puts `~/.local/bin` on `PATH` in the profile of your shell; the script takes
  no flag that turns that off. It needs curl or wget: on a machine with
  neither, S4 installs curl first. agy updates itself after.
- **Check.** `~/.local/bin/agy --version` prints a version.
- **Manifest.** `agy-install	pkg	agy	by-installer native`, before the
  script runs. Uninstall names it and leaves it: `rm -f ~/.local/bin/agy`
  removes what the script put there — Google documents no removal of its own
  — and what `agy install` wrote into the profile of your shell is yours to
  take out.

## S6. `envfile` — Panel settings

- **Done when** `<clone>/.env` is `0600`, holds `AACP_SECRET` and
  `AACP_DB_PASSWORD`, every key below has its value, and
  `docker compose config -q` passes.
- **Do.**

  ```bash
  cp .env.example .env && chmod 0600 .env
  sed -i "s|^#\?AACP_SECRET=.*|AACP_SECRET=$(openssl rand -hex 32)|" .env
  sed -i "s|^#\?AACP_DB_PASSWORD=.*|AACP_DB_PASSWORD=$(openssl rand -hex 24)|" .env
  ```

  The two secrets are made once and never again: a new `AACP_SECRET` signs every
  device out, a new `AACP_DB_PASSWORD` locks the database volume. Then set, on
  the template's own lines:

  | Key | Value |
  |---|---|
  | `AACP_UID`, `AACP_GID` | `<uid>` and `<gid>`: the service runs under them, and they must match the owner of the executor's socket |
  | `AACP_EXEC_DIR` | `/run/user/<uid>/aacpanel-exec` |
  | `AACP_STATE_DIR` | `<state>`: compose does not read the machine description |
  | `AACP_HOSTCFG_DIR` | only on a fresh install: `<home>/.aacpanel/config/host`, the directory compose mounts the description from; without it, `<state>` |
  | `AACP_RP_ID`, `AACP_RP_ORIGINS` | the home of the passkeys: `localhost` and `http://localhost:8776`; with a domain, `<domain>` and `https://<domain>`; with Tailscale and no domain, set in S11 |
  | `AACP_LAN_PORT` | only when 8443 is taken: a free port of 18443–18499 |

  And the keys of the ways in the kit holds:

  | Way in | Keys |
  |---|---|
  | own domain | `AACP_PUBLIC_URL=https://<domain>`, `AACP_BIND=<where the proxy reaches the panel>` |
  | home network, TLS | `AACP_LAN_BIND=<address>`, `AACP_TLS_DIR=<directory of the certificate>`, `AACP_TLS_CERT=/tls/<name>.crt`, `AACP_TLS_KEY=/tls/<name>.key`, `AACP_LAN_ADDR=:8443`, `AACP_LAN_PORT=<port on the host>`, `AACP_LAN_URL=https://<name the certificate is for>:<port>` |
  | home network, plain http | `AACP_LAN_BIND=<address>`, `AACP_BIND=<the same address>`, `AACP_SECURE=0` |
  | the home network alone, with a token | `AACP_TOKEN=$(openssl rand -hex 24)` |
  | any way in | `AACP_TERM_PUBLIC=0` or `1` |
  | tuned | `AACP_PUSH_CONTACT`, `AACP_SESSION_IDLE`, `AACP_SESSION_MAX` |

  A way in that is turned off takes its keys back to the template: the line
  returns to its commented form.
- **Check.** `stat -c %a .env` says `600`; `docker compose config --format json`
  runs the service as `<uid>:<gid>`, mounts `/run/user/<uid>/aacpanel-exec`
  as `/run/aacpanel-exec` and the directory of `<hostenv>` as `/host-config`.
  Its output carries the secrets: read those fields, keep nothing of it.
- **Manifest.** `envfile	file	<clone>/.env	created data`, then a line a
  secret made: `envfile	envkey	AACP_SECRET	generated`,
  `envfile	envkey	AACP_DB_PASSWORD	generated`, and `AACP_TOKEN` when it was.

`AACP_SECURE=0` lets the cookie travel over plain http too. It has to be set
only where the panel is opened at an address without a certificate: otherwise
the token is accepted, 200 comes back, and an empty sign-in screen returns — the
browser dropped the cookie silently. `AACP_TOKEN` is the second door next to the
passkey; empty, there is no such door, and on a domain that is how it should be.

`AACP_UPDATE_CHECK=0` turns off the check for newer releases. With it on — the
default — the service asks `api.github.com` for the latest release of the panel
a minute after its start and then once a day, with no token, and when one is
newer than the release it was built from, the Machine screen names it with
`./install.sh update` and one push says so. Nothing else goes with the request;
off, no request goes out at all. A machine without the network loses nothing
but the notice.

The local listener on `127.0.0.1:8777` is on unless `.env` says
`AACP_LOCAL_ADDR=` (empty). It lets in any process of the machine without a
sign-in, and the sessions rely on it: their restart, their letters to one
another and the note about an unsent brief go through it, and so do S13 and the
check. Close it only on a machine whose other users must not drive its sessions,
and those go with it.

`AACP_REVIVE_DELAY` sets how long after a host boot automatic reboot recovery
waits before resuming sessions (`10m` by default; `0` resumes at once). Root
sessions of places with `Revive at once` enabled start immediately without
waiting for this delay; their children and all other sessions wait until the
host reaches it.

### Optional voice input from a host container

Only an installation using a local voice consumer needs this. The installer
does not create its directory or token. As the owner whose numeric uid/gid
are `AACP_UID:AACP_GID`, create a dedicated directory and a secret without
printing it:

```bash
voice_dir="$HOME/.local/share/aacpanel/voice"
install -d -m 0700 "$voice_dir"
(umask 077; openssl rand -hex 32 > "$voice_dir/token.next")
mv "$voice_dir/token.next" "$voice_dir/token"
```

Set `AACP_VOICE_DIR` in `.env` to that directory's absolute host path, and
make the optional overlay part of **every `docker compose` call** on this
host, including updates. For example, add this to the compose `.env` (keep
any other overlays the host uses in the list too):

```dotenv
COMPOSE_FILE=docker-compose.yml:deploy/voice.yml
```

Then start or recreate the service with:

```bash
docker compose up -d --build aacpanel
```

Without this persistent overlay, the next plain `docker compose up` removes
the socket mount and disables the listener. Explicit `-f` options override
`COMPOSE_FILE`, so those calls must include `-f deploy/voice.yml` as well.
The executor has to be the one S7 builds from the same tree: for voice input
its `session.send` refuses a recipient without a stream or a reachable
terminal rather than send a letter, and reports lookup errors by their codes,
while the composer sends such a recipient a letter.

The service creates `/run/aacpanel-voice/sock`, visible on the host as
`<AACP_VOICE_DIR>/sock`. In the consumer's container, mount the **directory** read-only,
for example `<AACP_VOICE_DIR>:/run/aacpanel-voice:ro`, and run the consumer under
the same numeric `AACP_UID:AACP_GID` (without a user namespace remapping those
ids). Both `sock` and `token` are `0600`; do not share the executor's socket
directory. No port or network route is needed.

The consumer reads `/run/aacpanel-voice/token` for the bearer header and sends
HTTP `POST /session.send` over `/run/aacpanel-voice/sock`, with JSON
`{"to":"lab","text":"Run the tests"}`. The responses and limits are in
[Voice input](ARCHITECTURE.md#voice-input). Rotate by repeating the two token
creation and rename commands above; the service reads the file on every
request, and the consumer must do so too. Mounting the directory keeps the
replacement file and a recreated socket visible without restarting the
consumer. Remove the overlay to disable this listener.

### Optional external peers from host containers

Only an installation connecting external bots or bridges needs this. Create one
dedicated `0700` subdirectory per peer under a private peers root as `AACP_UID:AACP_GID`,
write `peer.json`, and create a `0600` token without printing it:

```bash
peers_dir="$HOME/.local/share/aacpanel/peers"
install -d -m 0700 "$peers_dir" "$peers_dir/bot"
cat > "$peers_dir/bot/peer.json" <<'EOF'
{
  "to": ["contour:personal"],
  "inbox": true,
  "maxChars": 8000,
  "perHour": 60,
  "about": "External bridge bot"
}
EOF
chmod 0600 "$peers_dir/bot/peer.json"
(umask 077; openssl rand -hex 32 > "$peers_dir/bot/token.next")
mv "$peers_dir/bot/token.next" "$peers_dir/bot/token"
```

Set `AACP_PEERS_DIR` in `.env` to `$HOME/.local/share/aacpanel/peers` (its
absolute host path) and include `deploy/peers.yml` in **every `docker compose`
call**, for example in `.env`:

```dotenv
COMPOSE_FILE=docker-compose.yml:deploy/peers.yml
```

Keep any other active overlays in that list, and include `-f deploy/peers.yml`
when passing explicit `-f` flags so plain compose runs do not drop the mount.
Start or recreate the service with:

```bash
docker compose up -d --build aacpanel
```

Mount only a peer's own subdirectory read-only into that consumer's container —
for example `<AACP_PEERS_DIR>/bot:/run/aacpanel-peer:ro` — running under
`AACP_UID:AACP_GID` without uid remapping. Never mount the parent peers
directory, the voice directory, or the executor socket into a peer consumer.

Inside the consumer container, read `/run/aacpanel-peer/token` on every request
and speak HTTP with `Authorization: Bearer <token>` over `/run/aacpanel-peer/sock`:
`GET /sessions`, `POST /letter`, `GET /inbox?wait=30`, and `POST /inbox/ack`.
Rotate `token` with the same `umask 077` + `mv` sequence; the running service and
consumer pick up the replaced file with no restart. See
[External peers](ARCHITECTURE.md#external-peers) for payloads, status codes, and
claim fields.

## S7. `exec-build` — Build the executor

The service travels as an image, the executor as a binary built on the machine.
Built from another tree than the image, it answers the panel with "unknown
action" while the button is alive.

- **Done when** a build of this tree comes out the same as `<home>/bin/aacpanel-exec`:
  with the same Go, `-trimpath` and `-buildvcs=false` the build is the same file.
- **Do.** Built beside itself and renamed into place:

  ```bash
  mkdir -p ~/bin
  GOTOOLCHAIN=local CGO_ENABLED=0 go build -trimpath -buildvcs=false -o ~/bin/aacpanel-exec.new ./cmd/aacpanel-exec
  mv ~/bin/aacpanel-exec.new ~/bin/aacpanel-exec
  ```

  Never over the file: the holders of sessions on the stream run from it, a
  build over a running file answers "text file busy", and a rename leaves the
  running holders on the old copy until their sessions end.
- **Check.** `~/bin/aacpanel-exec -list` names the actions of this machine, and
  every one of them is in `internal/action/action.go`. Without tmux the actions
  over sessions and windows are not in the list.
- **Manifest.** `exec-build	dir	<home>/bin	created` when it was made, and
  `exec-build	file	<home>/bin/aacpanel-exec	created sha=<sha256>`.

The following `cctm` step adds `<home>/bin/cctm` as a symlink to `aacpanel-exec`
when cc-task-manager is enabled in any Claude account. It guards panel-written
task registries and passes file projects to the plugin's own command. Its check
accepts an existing executor link; an unrelated file or link stays in place with
a warning. The manifest records the created link as `cctm\tfile\t<home>/bin/cctm\tcreated`,
so uninstall removes it. Put `<home>/bin` before the plugin's directory on PATH.

## S8. `exec-unit` — Executor unit

**The executor is a user unit**, because it needs the session bus and graphics.

- **Done when** `~/.config/systemd/user/aacpanel-exec.service` is the shipped
  file, the unit is enabled and active, and S7 did not replace the binary.
- **Do.**

  ```bash
  install -Dm644 deploy/systemd/aacpanel-exec.service ~/.config/systemd/user/aacpanel-exec.service
  systemctl --user daemon-reload
  systemctl --user enable aacpanel-exec.service
  systemctl --user restart aacpanel-exec.service
  ```

  For a description other than `/var/lib/aacpanel/host.env`, change its
  `EnvironmentFile=` line to `-<hostenv>`, whole. The executor starts before the
  stack on purpose: it makes the directory of its socket itself, and a directory
  compose makes first belongs to root.
- **Check.** `/run/user/<uid>/aacpanel-exec/sock` is a socket, the directory is
  `0700`, both belong to `<uid>`: `stat -c '%u %a %F' …`. No socket —
  `journalctl --user -u aacpanel-exec -n 30`. `226/NAMESPACE` there is an older
  unit without the minus in `InaccessiblePaths`: install the shipped one again.
  A directory of root — `sudo rmdir` it, restart the unit.
- **Manifest.** A line a directory made, from the top down:
  `exec-unit	dir	<home>/.config/systemd/user	created`;
  `exec-unit	userunit	<home>/.config/systemd/user/aacpanel-exec.service	created`;
  `exec-unit	enabled	user aacpanel-exec.service	by-installer`, and
  `exec-unit	dir	<home>/.config/systemd/user/default.target.wants	created` when
  `enable` made it.

## S8a. `gc-timer` — Docker cleanup timer

Only when the kit holds Docker cleanup. Once a week it removes build cache
older than two weeks and untagged images — of the whole machine, not only the
panel's. Both units are the user's: the service reaches docker through the
docker group, as you do.

- **Done when** `~/.config/systemd/user/aacpanel-docker-gc.service` and
  `aacpanel-docker-gc.timer` are the shipped files, and the timer is enabled and
  active.
- **Do.**

  ```bash
  install -Dm644 deploy/systemd/aacpanel-docker-gc.service ~/.config/systemd/user/aacpanel-docker-gc.service
  install -Dm644 deploy/systemd/aacpanel-docker-gc.timer   ~/.config/systemd/user/aacpanel-docker-gc.timer
  systemctl --user daemon-reload
  systemctl --user enable --now aacpanel-docker-gc.timer
  ```

  A timer enabled already, whose files changed, is restarted instead.
- **Check.** `systemctl --user is-enabled aacpanel-docker-gc.timer` and
  `is-active` say `enabled` and `active`; `systemctl --user list-timers` names
  its next run. S14 asks the same and warns when it is off.
- **Manifest.** A line a directory made, as in S8;
  `gc-timer	userunit	<home>/.config/systemd/user/aacpanel-docker-gc.service	created`;
  the same for `aacpanel-docker-gc.timer`;
  `gc-timer	enabled	user aacpanel-docker-gc.timer	by-installer`, and
  `gc-timer	dir	<home>/.config/systemd/user/timers.target.wants	created` when
  `enable` made it. Uninstall disables the timer, removes both files and the
  link, and the directories it made where nothing else lives.

**`gc-timer-off` — Remove the docker cleanup timer.** A later run whose kit
leaves Docker cleanup out, over units of it the manifest holds, takes them away
the way uninstall does: `systemctl --user disable --now` the timer and the
service, both files and the link removed, `systemctl --user daemon-reload`,
and `timers.target.wants` removed if nothing else lives there. Their lines
then leave the manifest; the directories the executor's unit shares stay on
record. Done when the manifest holds no line of the cleanup; units of it the
manifest does not hold are not the installer's and stay.

## S8b. `codex-timer` — Codex update timer

With codex chosen; a run that leaves codex out takes the timer away. Every six
hours the timer asks the executor to update the
standalone codex in `~/.codex/packages/standalone` and to check its protocol;
the service passes by a machine without that codex. Its installed file is how
another updater of codex on the machine knows that the panel owns the updates.

- **Done when** `~/.config/systemd/user/aacpanel-codex-update.service` and
  `aacpanel-codex-update.timer` are the shipped files, and the timer is enabled
  and active.
- **Do.**

  ```bash
  install -Dm644 deploy/systemd/aacpanel-codex-update.service ~/.config/systemd/user/aacpanel-codex-update.service
  install -Dm644 deploy/systemd/aacpanel-codex-update.timer   ~/.config/systemd/user/aacpanel-codex-update.timer
  systemctl --user daemon-reload
  systemctl --user enable --now aacpanel-codex-update.timer
  ```

  A timer enabled already, whose files changed, is restarted instead.
- **Check.** `systemctl --user is-enabled aacpanel-codex-update.timer` and
  `is-active` say `enabled` and `active`.
- **Manifest.** As in S8a, with `codex-timer` and the names of these units.
  Uninstall disables the timer and removes both files and the link.

## S9. `compose` — Panel stack

- **Done when** there is nothing to do: an image built again from the same tree
  comes out of the cache with the same id, and `docker compose up -d` recreates
  no container whose image and configuration hold.
- **Do.**

  ```bash
  BUILDX_NO_DEFAULT_ATTESTATIONS=1 docker compose build aacpanel   # minutes the first time
  docker compose up -d
  ```

  Without the attestation variable BuildKit writes the time of the build into
  the image, its id changes on every build, and `up` recreates the panel every
  time. The service rolls out the database schema itself on its first start.
  `--build-arg SKIP_VULNCHECK=1` builds without the check of the dependencies
  against published vulnerabilities: only knowingly, when one published after
  the release stops the build.
- **Check.** `aacpanel-db` is `healthy` within 90 seconds
  (`docker inspect -f '{{.State.Health.Status}}' aacpanel-db`); within 120
  seconds `http://<AACP_BIND or 127.0.0.1>:8776/healthz` answers 200 and
  `docker compose logs aacpanel` says `store: connected`. If not — the logs, and
  go no further.
- **Manifest.** `compose	compose	aacpanel	project`;
  `compose	volume	aacpanel_aacpanel-db	data` and
  `compose	volume	aacpanel_aacpanel-ts-state	data` for the volumes that were
  not there — `up` makes both, whether the node runs or not;
  `compose	image	aacpanel-aacpanel	local`; and a line
  `compose	image	<ref>	pulled` for every image of
  `docker compose config --images` the machine did not have.

## S10. `approle` — App role

The service works under this role: it has neither DDL nor `TRUNCATE`, so it
cannot wipe the action journal — and the immutability triggers do not hold the
table owner.

- **Done when** `.env` holds both `AACP_APP_ROLE` and `AACP_APP_PASSWORD`, the
  role is in `pg_roles`, and the panel's log since its start has no
  `authentication failed`.
- **Do.** The installer generates a password, records the role and both env keys
  in its manifest, and writes `AACP_APP_ROLE=monitor_app` and
  `AACP_APP_PASSWORD` together into `.env` with mode 0600. It then runs
  `docker compose up -d aacpanel` to recreate the service with that DSN.

  At startup the service connects as the owner, applies migrations, creates
  the application role or updates its LOGIN/password, and issues its rights.
  Only then does it connect under the application role. The password reaches
  Postgres as a SCRAM verifier, never as plaintext SQL, argv or a log line.
  A stop after writing `.env` heals on the next start; repeated starts restore
  the same role's password and rights.

  The name and the password go **together**: compose builds the DSN of the two,
  and a password without its name connects as the owner with a password not the
  owner's — the service comes up, `healthz` answers 200, and it is not connected
  to the database.
- **Check.** The checks of S9; `docker compose logs aacpanel | grep -c
  'authentication failed'` is 0; `http://127.0.0.1:8777/api/profiles` answers
  200.
- **Manifest.** `approle	dbrole	monitor_app	created`,
  `approle	envkey	AACP_APP_ROLE	generated`,
  `approle	envkey	AACP_APP_PASSWORD	generated`.

## S10a. `testdb` — Test database

Only when the kit holds it: the database `make check` gives the tests that need
one. Without it they are skipped silently, and the run reads green.

- **Done when** `.env` holds `AACP_TEST_DSN` and the container
  `aacpanel-test-db` runs and takes connections (`docker exec aacpanel-test-db
  pg_isready -q`).
- **Do.** Port `127.0.0.1:55432` has to be free.

  ```bash
  pw=$(openssl rand -hex 24)
  POSTGRES_PASSWORD=$pw docker run -d --restart unless-stopped --name aacpanel-test-db \
    -p 127.0.0.1:55432:5432 -e POSTGRES_USER=aacpanel -e POSTGRES_PASSWORD -e POSTGRES_DB=aacpanel \
    postgres:18-alpine
  echo "AACP_TEST_DSN=postgres://aacpanel:$pw@127.0.0.1:55432/aacpanel?sslmode=disable" >> .env   # the template has no such line
  unset pw
  ```

  `--restart unless-stopped`: a test database gone after a reboot turns
  `make check` green without its tests. A container of that name made earlier
  is kept, and the DSN is written from its own environment. `make check` reads
  the DSN from `.env`.
- **Check.** `pg_isready` as above.
- **Manifest.** `testdb	image	postgres:18-alpine	pulled` when the image was not
  there, `testdb	testdb	aacpanel-test-db	created`,
  `testdb	envkey	AACP_TEST_DSN	generated`.

## S11. `tailscale` — Tailscale

Only when the kit holds it. **The key is the person's**: ask for it, keep it off
the screen and off the command line.

- **Done when** `docker exec aacpanel-tailscale tailscale status --json` says
  `"BackendState": "Running"` with a `DNSName`, `.env` has no `TS_AUTHKEY`, and
  the keys below hold the node's name.
- **Do.** In `.env`: `AACP_TAILSCALE=1`, `AACP_TS_HOSTNAME=<node name>`,
  `TS_AUTHKEY=<the key>`; beside a domain also
  `AACP_TS_SERVE=./deploy/tailscale/serve-leg.json` and `AACP_TS_ADDR=:8778`.
  Then `docker compose up -d tailscale` and wait for `Running`, ninety seconds
  at most. The node's name, `DNSName` without its last dot, goes into `.env`:
  without a domain as the home of the passkeys, `AACP_RP_ID=<name>` and
  `AACP_RP_ORIGINS=https://<name>`; beside a domain as
  `AACP_TS_URL=https://<name>`. `TS_AUTHKEY` comes out of `.env`, and
  `docker compose up -d` brings the panel up with the new keys.
- **Check.** The node is `Running`, and `docker exec aacpanel-tailscale
  tailscale serve status` proxies to `http://aacpanel:8776` — to
  `http://aacpanel:8778` beside a domain. A node that did not sign in: the key
  expired or a one-time key was used already. A node without a name with a
  certificate: MagicDNS and HTTPS Certificates in the tailnet admin console → DNS.
- **Manifest.** `tailscale	volume	aacpanel_aacpanel-ts-state	data` unless S9
  wrote it, and `tailscale	tsnode	<node name>	` — uninstall reminds that the
  node is removed in the admin console.

## S12. `claude` — Claude settings

For every account of S2: `<account>/settings.json`, that is
`~/.claude/settings.json` and the same file in every other account's directory.
It is edited **as JSON**, not as text: your own hooks are in that file and they
stay.

**Keep a copy first** into `<install>/backups/` (see the manifest above), and
**stop at a file that does not parse** — `python3 -m json.tool <file>` shows
where — without writing to it.

The question hook and the status line go into every account. A session in tmux
reports a question to the panel only through the hook: the record of the call
reaches the transcript after the answer, and without the hook the card never
arrives. A session on the stream hands its question to its holder as a request,
hook or not. The status line command writes the 5-hour and weekly percentages
claude tells the status line of a terminal, at most every twenty seconds,
together with the model and the effort a session in tmux runs; without it the
limits come only from the executor's probe (S3, `AACP_LIMITS_EVERY`). It goes
first in the chain and passes the payload on to the command that was there:

```json
{
  "hooks": {
    "PreToolUse": [
      {"matcher": "AskUserQuestion",
       "hooks": [{"type": "command", "command": "<home>/bin/aacpanel-exec hook ask-hook", "timeout": 5}]}
    ]
  },
  "statusLine": {"type": "command",
    "command": "AACP_STATUSLINE_NEXT='<the command that was there>' <home>/bin/aacpanel-exec statusline"},
  "permissions": {"allow": [
    "mcp__aacpanel__checklist", "mcp__aacpanel__role",
    "mcp__aacpanel__brief_publish",
    "mcp__aacpanel__brief_delete", "mcp__aacpanel__notify", "mcp__aacpanel__file_send",
    "mcp__aacpanel__secret_ask", "mcp__aacpanel__request", "mcp__aacpanel__session_close", "mcp__aacpanel__session_ready",
    "mcp__aacpanel__observer_list", "mcp__aacpanel__observer_stop",
    "mcp__aacpanel__observer_tail", "mcp__aacpanel__alarm_set",
    "mcp__aacpanel__alarm_list", "mcp__aacpanel__alarm_cancel",
    "mcp__aacpanel__crew_status", "mcp__aacpanel__session_answer", "mcp__aacpanel__session_restart"]}
}
```

Without a status line of your own it is simply
`"<home>/bin/aacpanel-exec statusline"`. The close lets a session done with
the job it was opened for close itself with nobody at the screen; it closes
only the session that calls it, and its agents and background commands hold it
off. The last allow rule is Self-restart:
the model can restart its own session without asking whenever it decides to,
while its agents and background commands still hold the restart off.

The hooks of the kit, each an entry in a group of its own under its event, with
the matcher where there is one. Every hook the kit writes runs
`<home>/bin/aacpanel-exec hook <name>`:

| Part | Event | Matcher | Command | Timeout |
|---|---|---|---|---|
| Page copies | `PostToolUse` | `Artifact` | `<home>/bin/aacpanel-exec hook artifact-copy` | 10 |
| Checklist nudge | `Stop` | — | `<home>/bin/aacpanel-exec hook checklist-reminder` | 20 |
| Prompt stamp | `UserPromptSubmit` | — | `<home>/bin/aacpanel-exec hook prompt-stamp` | 5 |
| Background work | `Stop` | — | `<home>/bin/aacpanel-exec hook background-reminder` | 5 |
| Heavy-run queue | `PreToolUse` | `Bash` | `<home>/bin/aacpanel-exec hook heavy-gate` | 5 |

On the stream the holder serves the prompt stamp, checklist nudge and
background reminder through callbacks; their settings entries stay for tmux
and sessions started by hand, and are silent while the holder serves them.

The script forms an update recognises run as
`test -f <clone>/<script> && python3 <clone>/<script>`, with the hook's
arguments after the path. Python on a missing file exits
2, which claude reads as "do not stop" for a `Stop` hook, "throw the prompt
away" for `UserPromptSubmit` and "refuse the call" for `PreToolUse`: a clone
moved or a script renamed would hold every session of the account. Behind the
check such a hook exits 1 instead, an error claude reports under every turn and
passes over until the clone is back or the installer runs again. The
executor's hook needs no check: a binary that is not there makes the shell exit
127, and the executor itself exits 0 for every event and every outcome — it
holds a `Stop` with `{"decision": "block"}` in its answer, never with an exit
of 2. The service coordinates the context cap from the collector's snapshots,
asks the session to save and waits for `session_ready` and a fresh idle snapshot
with no background work before restarting it. No context hook is required; the
installer removes the `context-guard` Stop entry, whose handler answers nothing.

An entry is the panel's by what it runs, not by the whole command: the
executor's hook of the name, from wherever the executor lies, or the script of
the hook, from any clone, in every form an install wrote — `test -f … &&
python3 …` with `AACP_STATE_DIR` before `python3` or without, and a bare
`python3 <clone>/<script>` of a hand. That holds for a hook of the executor as
well: the script whose work it does is a former form of its entry. An entry of the
panel's is rewritten where it stands into the form of this install, under the
same matcher, and never added a second time; another entry of the same hook
goes. The cost snapshot and brief reminder are retired hooks: their entries go
from `Stop` and `SubagentStop`, and `SessionStart`, respectively, whatever
the kit. The brief reminder is part of the server's word at the handshake,
computed from the panel's shelf for the directory of that session: answered
and not yet sent, newest first, naming up to three and counting the rest.
A panel that does not answer within two seconds leaves the line empty.

The status line is rewritten in place too: `bash <clone>/agent/rate-snapshot.sh`
and `aacpanel-exec statusline`, from any path, belong to the panel. The
installer keeps the command after `AACP_STATUSLINE_NEXT`, with its quoting,
and uninstall restores it. The executor needs neither jq nor python: it
keeps `rate-limits.json` and `session-models/<session id>.json` in the account
directory and then runs the person's line with the payload on stdin.

For a state directory other than `/var/lib/aacpanel`, the commands of the
prompt stamp and the background reminder set
`AACP_STATE_DIR='<state>'` before the executor: both read the
collector's snapshot there, the stamp keeps there what it last said between
prompts and the reminder when it first saw each task.

**The panel's server**, through claude's own command — claude rewrites its
`.claude.json` all the time, so the file is never edited by hand:

```bash
claude mcp add --scope user aacpanel -- <home>/bin/aacpanel-exec -mcp                                  # ~/.claude
CLAUDE_CONFIG_DIR=<account> claude mcp add --scope user aacpanel -- <home>/bin/aacpanel-exec -mcp     # every other account
```

The name is `aacpanel` and no other: claude calls the tools
`mcp__aacpanel__<tool>`, and the allow rules name them so. For a state
directory other than the default, `-e AACP_STATE_DIR=<state>` goes after the
name. A second `add` of the name is refused: a new path goes in after
`claude mcp remove aacpanel -s user`. A session the panel starts gets the same
server on its command line anyway, and claude keeps one server of a name, so
the server in the account serves the sessions started by hand. claude keeps
2048 UTF-16 units of a server's word by default and cuts the rest, the lines of
the last tools first. The launcher lifts the ceiling for its own sessions with
`CLAUDE_CODE_MAX_MCP_DESCRIPTION_LENGTH=6912`; for a session started by hand the
Panel tools part writes the same into the `env` of the account's
`settings.json`, which claude puts into its own environment as it starts, and
the ceiling is read from there each time it takes a server's word in. A value
of yours at least as large stays; a smaller one is raised, and uninstall gives
it back:

```json
{
  "env": {"CLAUDE_CODE_MAX_MCP_DESCRIPTION_LENGTH": "6912"}
}
```

Rules of the machine's own for a brief are edited in Settings → Briefs and kept
in the panel's database; the first start imports an existing
`${XDG_CONFIG_HOME:-~/.config}/aacpanel/brief-guide.md` once, after which the file
can be deleted.

**Sign in** to an account the person chose to sign in to now:
`CLAUDE_CONFIG_DIR=<account> claude` (plain `claude` for `~/.claude`), `/exit`
once done. An account without a sign-in stops nothing; its sessions start once
it is signed in.

- **Done when** every account's settings carry the kit as it is, its
  `.claude.json` (`~/.claude.json` for `~/.claude`) holds the server `aacpanel`
  with this command, and no account chosen for a sign-in now is left without one.
- **Check.** In every account the question hook runs once:

  ```bash
  jq '[.hooks.PreToolUse[]?.hooks[]? | select((.command // "") | contains("hook ask-hook"))] | length' ~/.claude/settings.json      # 1
  jq '.statusLine.command | contains("aacpanel-exec statusline")' ~/.claude/settings.json                                     # true
  jq -r '.env.CLAUDE_CODE_MAX_MCP_DESCRIPTION_LENGTH' ~/.claude/settings.json                                              # 6912 or more
  claude mcp get aacpanel                                                                                                  # Scope: User config
  <home>/bin/aacpanel-exec statusline </dev/null                                                                           # exits 0
  ```

- **Manifest.** `claude	json	<account>/settings.json	orig=<copy> sha=<sha256 of the file as written>`,
  or `created sha=…` for a file that was not there, with
  `CLAUDE_CODE_MAX_MCP_DESCRIPTION_LENGTH=<what the env held>` after it once the
  install raised the value — empty for a key that was not there; and
  `claude	mcp	<account>	claude=<what starts claude> file=<its .claude.json>`.
  The sum lets uninstall tell whether the file is still as it was written: then
  the copy goes back byte for byte. A file changed since loses the panel's
  lines, and the value of the env goes back to what the line names while it is
  still 6912.

## S12a. `codex` — Codex hooks and tools

Only on a machine with codex: for every codex home of the answer to *Which
codex homes does the panel watch?* (`AACP_CODEX_HOMES`) that is there. codex runs hooks from
`<codex home>/hooks.json`, in the shape of claude's settings, and the kit puts
there the hooks codex runs as well, in the same form and by the same rules as
in S12 — an entry of the panel's rewritten where it stands, the retired hooks
out, the rest of the file as it was:

| Part | Event | Matcher | Command | Timeout |
|---|---|---|---|---|
| Question relay | `PreToolUse` | `AskUserQuestion` | `<home>/bin/aacpanel-exec hook ask-hook` | 5 |
| Checklist nudge | `Stop` | — | `<home>/bin/aacpanel-exec hook checklist-reminder` | 20 |
| Prompt stamp | `UserPromptSubmit` | — | `<home>/bin/aacpanel-exec hook prompt-stamp` | 5 |
| Background work | `Stop` | — | `<home>/bin/aacpanel-exec hook background-reminder` | 5 |
| Heavy-run queue | `PreToolUse` | `Bash` | `<home>/bin/aacpanel-exec hook heavy-gate` | 5 |
| Task context | `SessionStart` | — | `<home>/bin/aacpanel-exec hook task-context` | 3 |

**The trust.** codex runs a hook of the person's own only once it is trusted,
and passes over a hook new or changed since without a word. The trust lives in
`<codex home>/config.toml`, a table a hook, by the hook's place:

```toml
[hooks.state."<codex home>/hooks.json:pre_tool_use:0:0"]
trusted_hash = "sha256:…"
```

— the event in snake case, the group and the entry counted from 0, and the hash
codex computes: SHA-256 of the hook's identity as compact JSON with the keys
sorted, `{"event_name": …, "hooks": [{"async": false, "command": …,
"timeout": …, "type": "command"}], "matcher": …}`, the timeout 600 when none is
given, no matcher for `UserPromptSubmit` and `Stop`. The installer writes the
trust of every entry it wrote — `/hooks` in codex shows them as trusted — and,
since the trust goes with the place, carries the table of every other hook to
where that hook stands after the change: a hook of the person's after the
panel's in its event moves up when the panel's goes. A table of a place the
file no longer has goes.

**The panel's server.** codex started by hand reads its MCP servers from
`config.toml`, and asks the person before every call of a tool of a server
unless the tool's table approves it. The installer puts the server there with
the command, the arguments and the state directory of claude's (S12), and
approves the tools a thread the panel starts calls without asking:

```toml
[mcp_servers.aacpanel]
command = "<home>/bin/aacpanel-exec"
args = ["-mcp"]
env = { AACP_STATE_DIR = "<state>" }   # only for a state directory other than the default

[mcp_servers.aacpanel.tools.checklist]
approval_mode = "approve"
```

— and a table of the same form for `role`, `brief_publish`, `brief_delete`, `notify`,
`file_send`, `secret_ask`, `request`, `session_restart`, `session_ready`, `session_close`,
`crew_status`, `session_answer`, `observer_list`, `observer_stop`, `observer_tail`,
`alarm_set`, `alarm_list` and `alarm_cancel` — the very list
a thread the panel starts is given. A server of the name already
in the file is the panel's, as in a claude account: its `command`, `args` and
`env` are put in place where they stand, its other keys and the tables of other
tools stay, and the new tables go after its last one.

The rest of `config.toml` is codex's and the person's: the installer changes
only the lines of these tables, never runs `codex mcp add`, which prints the
whole file anew, and stops without writing either file when `config.toml` names
the trust of `hooks.json` or the server in another form — an inline table, a
dotted key from another table, a value of its own keys that goes on past its
line — with the line named.

- **Done when** every home's `hooks.json` carries the hooks of the kit, each
  trusted and enabled as the daemon sees it, and its `config.toml` holds the
  server and the approvals as above.
- **Check.** Verify and `./install.sh check` ask each home's running daemon
  for `hooks/list`. If its socket is absent, they start the program selected
  by *What starts codex?* as a private `app-server --stdio` with that `CODEX_HOME`, then
  close it and wait for its exit. The context kills it at the deadline. The
  verdict names which server answered. The question relay and every selected
  optional hook must be listed with the installed command,
  `trustStatus: "trusted"` and `enabled: true`. A missing hook fails the check; a trust mismatch names the
  hook and asks whether the trust formula changed. A program that cannot start
  is reported as such.
  `CODEX_HOME=<codex home> make codex-contract` checks the same trust and the
  installed release's protocol. Neither check opens a thread, spends tokens or
  starts or stops the shared daemon.

  The server is checked against `config.toml` itself, and
  `CODEX_HOME=<codex home> <codex> mcp get aacpanel` shows it as codex reads it.

  ```bash
  jq '[.hooks.PreToolUse[]?.hooks[]? | select((.command // "") | contains("hook ask-hook"))] | length' ~/.codex/hooks.json      # 1
  CODEX_HOME=~/.codex <codex> mcp get aacpanel
  ./install.sh check
  ```

- **Manifest.** `codex	codex	<codex home>	hooks=<copy> config=<copy>`, `created`
  for a file that was not there; and, when the run wrote the server,
  `codex	codexmcp	<codex home>	config=<copy>` or `created`. A server already in
  place as the install writes it gets no line, and uninstall leaves it. Uninstall
  takes the panel's hooks out of `hooks.json` and their tables out of
  `config.toml`, carrying the person's as above, and the server with every table
  under it — `claude mcp remove` takes an account's whole — whatever codex wrote
  there since; a `hooks.json` or a `config.toml` the installer made and that
  holds nothing else goes.

## S12b. `agy` — Antigravity tools and hooks

Only with agy chosen. agy keeps its settings, hooks and conversations in a
data directory: `~/.gemini`, or the one `--gemini_dir` names (`--gemini-dir`
of `agy acp`). This step wires `~/.gemini`, the personal contour's; the home
of an agy account of a working contour is a data directory of its own, which
S12c wires the same way. agy keeps its sign-in in the Secret Service of the
desktop and in no data directory: every directory runs on the one sign-in of
the host, and `HOME` stays yours. A host without a desktop is the exception, in
"A server without a desktop" above.

agy reads the MCP servers of every project from
`config/mcp_config.json` of the data directory — a file it makes empty, with
no command to add a server — and asks the person before every call of a tool
of a server unless an allow rule of `antigravity-cli/settings.json` there
lets it run. The installer puts the panel's server into the first:

```json
{
  "mcpServers": {
    "aacpanel": {
      "command": "<home>/bin/aacpanel-exec",
      "args": ["-mcp"],
      "env": {"AACP_STATE_DIR": "<state>"}
    }
  }
}
```

— `env` only for a state directory other than `/var/lib/aacpanel` — and into
`permissions.allow` of the second the rule `mcp(aacpanel/<tool>)` of every tool
codex approves in S12a, after the rules of your own. A server of the name
already there is the panel's: its `command`, `args` and `env` are put in place
where they stand, its other keys stay. Both files are edited as JSON keeping
the order of their keys, a file that needs nothing is not rewritten, an empty
or absent file is an empty object, and `settings.json` stays readable only by
you (`0600`), as agy writes it. A file that does not parse, or holds
`mcpServers`, the server, `permissions` or `permissions.allow` in another shape,
stops the step, and neither file is written. The directories of `~/.gemini`
the step makes are its own.

agy runs hooks from `config/hooks.json` of the data directory: groups by their
name, each of events, with a protocol of agy's own. The installer puts the hooks of the
kit agy runs as well into a group of the panel's, `aacpanel`, in the same form
— `SessionStart`, `PreInvocation` and `Stop` a list of handlers, `PreToolUse` a
list of `{"matcher", "hooks"}`:

| Part | Event | Matcher | Command | Timeout |
|---|---|---|---|---|
| Prompt stamp | `PreInvocation` | — | `AACP_HOOK_AGY=1 <home>/bin/aacpanel-exec hook prompt-stamp` | 5 |
| Background work | `Stop` | — | `AACP_HOOK_AGY=1 <home>/bin/aacpanel-exec hook background-reminder` | 5 |
| Heavy-run queue | `PreToolUse` | `run_command` | `AACP_HOOK_AGY=1 <home>/bin/aacpanel-exec hook heavy-gate` | 5 |
| Task context | `SessionStart` | — | `AACP_HOOK_AGY=1 <home>/bin/aacpanel-exec hook task-context` | 3 |

each for its part of the kit, with `AACP_STATE_DIR=<state>` after the mark for
the stamp and the reminder where the state directory is not the default.
`AACP_HOOK_AGY=1` has the executor read agy's payload and answer in agy's
words: the gate refuses with `{"decision": "deny"}` and otherwise answers
`{"decision": "allow"}`, which agy documents as delegating to the next hook or
its default policy, so your rules and agy's own questions stand; a `Stop` held
is `{"decision": "continue"}` for one round; words for the model go as a system
message of `injectSteps`. `PreInvocation` comes before every call of the model,
and the stamp is said once a new input: the last input of a conversation is
marked in `<state>/stamp-input-<conversation>.state`, swept with the stamp's
files. The stamp names the date, the load, the disks and the alarms — the
snapshot keeps no context or limits of agy's. The background reminder goes by
agy's `fullyIdle`: background work present at successive stops for an hour is
named once in two hours, by no task, with `manage_task` to review it. The
checklist nudge is not there: it finds the checklist of a session and the work
since by the files of claude's or codex's sessions, and agy keeps neither. The
question relay and page copies hook tools of claude's. The rest of the group
— `enabled`, which you may set to `false` — and every other group stay as they
are; a group of no hook goes.

- **Done when** in `~/.gemini` `mcp_config.json` holds the server,
  `settings.json` the rules and `hooks.json` the group, as above.
- **Check.** Verify and `./install.sh check` read the three files. Signing in
  cannot be checked: agy keeps its sign-in in the Secret Service, and only a
  request to its model tells — the plan says that agy signs in on its first
  start.

  ```bash
  jq '.mcpServers.aacpanel' ~/.gemini/config/mcp_config.json
  jq '[.permissions.allow[] | select(startswith("mcp(aacpanel/"))] | length' ~/.gemini/antigravity-cli/settings.json
  jq '.aacpanel | keys' ~/.gemini/config/hooks.json
  ./install.sh check
  ```

- **Manifest.** `agy	agymcp	~/.gemini/config/mcp_config.json	orig=<copy>`,
  `agy	agyallow	~/.gemini/antigravity-cli/settings.json	orig=<copy>`
  and `agy	agyhooks	~/.gemini/config/hooks.json	orig=<copy>`, `created`
  for a file that was not there, and `agy	dir	<dir>	created` for a directory
  of `~/.gemini` the step made. Uninstall, and a run that leaves agy out, take
  the server, the rules and the group out, whatever agy wrote there since; a
  file that, without them, reads as it read before the installer gets the copy
  kept aside back byte for byte, a file the installer made that holds nothing
  else goes, and so does a directory it made once nothing else lives in it.

## S12c. `contours` — Working contours

Only on a panel's root that holds working contours, `<home>/.aacpanel/contours`.
The accounts of an agent in a contour share all but their sign-in through
`shared/`, and the panel is wired into `shared/` once for them all, with the
kit of this run and by the code of S12 and S12a: claude's
`shared/settings.json` gets the hooks, the status line and the rules; codex's
`shared/hooks.json` the hooks, and `shared/config.toml` the panel's server and
the trust of the hooks at the path of every home of the contour — codex keys
the trust by the path it reads `hooks.json` at, and every home reads it
through a link of its own. Every home of claude keeps a `.claude.json` of its
own, and gets the panel's server there by `claude mcp add` with the home as
`CLAUDE_CONFIG_DIR` — of claude's own program, `~/.local/bin/claude`, never the
claude S12 answers or one of PATH: a wrapper may drop `CLAUDE_CONFIG_DIR` and
put the server into `~/.claude.json`. Without that program the step warns and
the homes get no server until a run finds it. agy's accounts share nothing —
its conversations are SQLite databases, whose journals lie beside the path a
database is opened by, so two homes opening one through links would write two
journals of it — and every home of agy gets the server, the rules and the
group of hooks of S12b in its own files. The executor wires a contour the
same way when the map makes an account in it; this step carries a kit changed
since to every contour at once. The person's own entries stay, and a contour
wired already is left as it is.

- **Done when** every `shared/` holds what the wiring of this run puts there,
  every home of claude the panel's server of this install, and every home of
  agy the three files of S12b.
- **Check.** By hand: `<contour>/claude/shared/settings.json` runs
  `<home>/bin/aacpanel-exec hook ask-hook`, and `CLAUDE_CONFIG_DIR=<home> claude
  mcp get aacpanel` names the executor.
- **Manifest.** None: uninstall finds the contours on the disk and takes the
  panel out of the ones it leaves (Removing the panel).

## S13. `map` — Map

The first contours, a group and its projects, through the panel's local
listener, as the Profiles screen does: the map keeps its own checks and its
journal. Only with the local listener on.

- **Done when** `curl -s http://127.0.0.1:8777/api/profiles` has a contour of
  every account (by `configDir`), the group in the first one, and every project
  anywhere on the map.
- **Do.** A request a thing, without an `Origin` header:

  ```bash
  curl -s -X POST http://127.0.0.1:8777/api/profiles -H 'Content-Type: application/json' \
    -d '{"name":"personal","configDir":"/home/dev/.claude","launch":{"transport":"stream"}}'
  curl -s -X POST http://127.0.0.1:8777/api/profiles/<contour id>/groups -H 'Content-Type: application/json' \
    -d '{"name":"Projects"}'
  curl -s -X POST http://127.0.0.1:8777/api/groups/<group id>/projects -H 'Content-Type: application/json' \
    -d '{"name":"shop","path":"/home/dev/code/shop"}'
  ```

  A contour, a group or a project that is there already is left where it is. A
  contour name answered with 409 stands for another account: pick another
  name.
- **Check.** `GET /api/profiles` again.
- **Manifest.** `map	profile	contour <name>	created`,
  `map	profile	group <name>	created`, `map	profile	project <path>	created`.
  They live in the database volume and go with it.

## S13a. `collector-restart` — Restart the collector

The collector runs from the tree, so its restart is its rollout.

- **Done when** the collector started after the tree was last installed, and
  neither `host.env` nor its unit changed since.
- **Do.** First the check that every module imports — one that does not keeps
  the collector from starting at all: `(cd agent && python3 importcheck.py)`.
  Then `sudo systemctl restart aacpanel-agent@<user>.service` — **root, so ask**
  — or `sudo bash <clone>/deploy/install/root.sh restart-agent --user <user>`.
  A collector the root part started in this run is on this tree already.
- **Check.** `<state>/state.json` is newer than the restart within 30 seconds.
- **Manifest.** `collector-restart	rev	<git rev-parse --short HEAD>	`.

## S14. `check` — Check

Every link, and a different thing fixes each:

```bash
curl -s -o /dev/null -w '%{http_code}\n' http://127.0.0.1:8776/healthz   # the service: 200
curl -s -o /dev/null -w '%{http_code}\n' http://127.0.0.1:8777/healthz   # the local listener: 200
echo $(( $(date +%s) - $(stat -c %Y /var/lib/aacpanel/state.json) ))      # the collector writes: seconds < 60
~/bin/aacpanel-exec -list | head -3                                      # the binary knows the actions
stat -c '%u %F' "/run/user/$(id -u)/aacpanel-exec/sock"                  # the socket: <uid>, "socket"
curl -s http://127.0.0.1:8777/api/exec                                   # "available": true
curl -s -o /dev/null -w '%{http_code}\n' http://127.0.0.1:8777/api/profiles                 # the database: 200
docker compose logs aacpanel | grep -c 'authentication failed'                              # 0
docker inspect -f '{{.Name}} {{.State.Status}} {{if .State.Health}}{{.State.Health.Status}}{{end}}' \
  aacpanel aacpanel-db aacpanel-socket-proxy                             # running, and healthy where it has a healthcheck
systemctl is-active "aacpanel-agent@$USER"; systemctl --user is-active aacpanel-exec          # active, active
systemctl is-active "aacpanel-agent@$USER.socket"; stat -c %F /run/aacpanel-seen/seen.sock    # active, socket
stat -c %F /run/aacpanel-agent/ask.sock                                  # the questions of sessions: socket
systemctl --user is-active aacpanel-docker-gc.timer                      # with the docker cleanup: active
```

| Silent | Where to look |
|---|---|
| the service | `docker compose ps`, `docker compose logs aacpanel`; a wrong `AACP_BIND` |
| the collector | `systemctl status "aacpanel-agent@$USER"`, `journalctl -u "aacpanel-agent@$USER" -n 50`; `AACP_REPO` |
| the binary | S7 |
| the socket | none — `systemctl --user status aacpanel-exec`; another uid — `AACP_UID` in `.env` does not match the owner, and the service will not open a `0600` socket |
| the database | `AACP_APP_ROLE` and `AACP_APP_PASSWORD` — both or neither; `docker compose ps aacpanel-db` healthy |
| `seen.sock` | `journalctl -u "aacpanel-agent@$USER.socket" -n 30`; the executor journals "the collector does not answer" without it |
| `ask.sock` | `journalctl -u "aacpanel-agent@$USER" -n 30`: the collector opens it |
| the cleanup's timer | `systemctl --user status aacpanel-docker-gc.timer`; the panel works without it, so it is a warning |

**The test session** — *Open a test session to check the whole chain?*, yes
unless claude is not signed in to the first account, whose session would stop
at the sign-in. When the person agrees: open a session named
`aacpanel-check` through the executor's socket (`session.open`), see it in
`<state>/state.json`, close it (`session.close`) — only it; a live session of
that name already there is not the check's and is left alone.
`./install.sh check --session` does exactly this.

Nothing for the manifest.

## S15. `enroll` — First device

- **Done when** a device is enrolled: `curl -s http://127.0.0.1:8777/api/devices`
  lists one.
- **Do.** `docker compose exec -T aacpanel /aacpanel -enroll` prints a code that
  lives five minutes and works once; show it to the person with the address,
  `http://localhost:8776` — or the domain, or the tailnet name, where the
  passkeys live — and on a machine without a browser
  `ssh -L 8776:127.0.0.1:8776 <user>@<host>` from their computer.
- **Manifest.** Nothing.

## S16. The report

Say what was changed, what was in place and left, and what is left to the
person: an account to sign in to, a phone that signs in with the token, a
docker group that reaches new terminals only after a new login, a codex home
codex has not made yet — start codex in it once, then `./install.sh` again
puts the hooks and the server into it.

## Updating by hand

The whole stack, in this order, every time — also when a change seems to live
in one part:

```bash
git pull
BUILDX_NO_DEFAULT_ATTESTATIONS=1 docker compose build aacpanel
docker compose pull socket-proxy aacpanel-db     # and tailscale where the node runs
docker compose up -d
go build -trimpath -buildvcs=false -o ~/bin/aacpanel-exec.new ./cmd/aacpanel-exec
mv ~/bin/aacpanel-exec.new ~/bin/aacpanel-exec
systemctl --user restart aacpanel-exec.service
sudo systemctl restart "aacpanel-agent@$USER.service"   # the collector runs from the tree
```

The executor restarted after the rename is the new one, while a session on the
stream takes what the new build brings to it only after its own restart, which
keeps the conversation; until then an operation its holder does not know is
refused with those words. Keys of the template missing from `.env` are worth
carrying over:

```bash
diff <(grep -oE '^#?[A-Z_]+=' .env.example | tr -d '#') <(grep -oE '^[A-Z_]+=' .env) | grep '^<'
```

The units are installed again when the shipped ones changed their directives,
with the same edits for a description or a state directory of your own. Then
the checks of S14.

## Removing the panel

For an install by hand, without the installer's manifest. The order keeps the
machine working to the end: claude's wiring goes first, while its commands are
still there. A bare
`python3 <script>` on a missing file exits 2 and holds the event; the kit's
`test -f <script> && python3 <script>` form exits 1, and a missing executor
exits 127. Those errors are passed over but reported at each event, and a
missing MCP server fails to connect at every session start.

1. In every account's `settings.json`: the question hook, the status line
   (put back the command after `AACP_STATUSLINE_NEXT=`, or remove the status
   line), the hooks of `aacpanel-exec hook` and their older script forms, the rules
   allowing `mcp__aacpanel__*`, and `CLAUDE_CODE_MAX_MCP_DESCRIPTION_LENGTH`
   from `env` where it is 6912 and you did not set it. In every codex home: the
   same hooks of `hooks.json`, their `[hooks.state."…/hooks.json:…"]` tables in
   `config.toml` — the trust of a hook of yours that moves up in `hooks.json`
   goes with it to its new place — and `[mcp_servers.aacpanel]` with every
   `[mcp_servers.aacpanel.…]` table under it. In `~/.gemini` and in the home of
   every agy account of a working contour you keep: the server `aacpanel` of
   `config/mcp_config.json` and the rules `mcp(aacpanel/…)` of
   `permissions.allow` in `antigravity-cli/settings.json`, and the group
   `aacpanel` of `config/hooks.json`.
   Then `claude mcp remove aacpanel -s user` in every account that has the
   server, or each session there starts with a server that fails to connect.
2. The units and the executor:

   ```bash
   systemctl --user disable --now aacpanel-exec.service aacpanel-codex-update.timer aacpanel-docker-gc.timer
   rm -f ~/.config/systemd/user/aacpanel-*.{service,timer} ~/bin/aacpanel-exec
   systemctl --user daemon-reload
   ```

3. The stack: `docker compose down --rmi local`.
4. As root — **ask first**:

   ```bash
   sudo systemctl disable --now "aacpanel-agent@$USER.socket" "aacpanel-agent@$USER.service"
   sudo rm -f /etc/systemd/system/aacpanel-agent@.service /etc/systemd/system/aacpanel-agent@.socket && sudo systemctl daemon-reload
   ```

The rest is data, one thing at a time and with the person's word:

- `docker volume rm aacpanel_aacpanel-db` — the profile map, the journal, the
  history, the device passkeys;
- `docker volume rm aacpanel_aacpanel-ts-state` — the tailnet node's keys;
- `<state>` — the snapshot, the session questions, the conversation index;
- `.env` of the clone — the secrets, without which a volume kept does not open;
- `<home>/.aacpanel` — the machine description, the TLS answers, lego's account
  and certificates: after the units, since they read the description there;
- `<home>/.local/state/aacpanel` and `<home>/.local/state/aacpanel-stream` —
  the guards of the map, the checklists of sessions, the answers to permissions
  kept for the feed; `<home>/.local/share/aacpanel-exec` — the files a phone
  sent; `<home>/.cache/aacpanel` — where the executor's probe of the limits
  starts claude;
- `docker rm -f -v aacpanel-test-db` — the test database;
- `sudo loginctl disable-linger "$USER"`, unless something else of yours needs
  user units without a login;
- claude, where the native installer put it for the panel and nothing else of
  yours uses it: `rm -f ~/.local/bin/claude && rm -rf ~/.local/share/claude`;
  agy, where Google's install script put it: `rm -f ~/.local/bin/agy`.

Delete the clone only after step 1.
