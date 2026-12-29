# aacpanel

A control panel for one machine and the [Claude Code](https://claude.com/claude-code),
Codex and Gemini (`agy`) sessions on it — from a phone and from a monitor.

Not a dashboard: the panel does not only show containers, load and live
sessions, it **runs** them — brings containers up and down, opens and closes
sessions, coordinates them with letters, requests, briefs and contour plugins,
writes messages into them, answers the model's questions, sends files and slash
commands.

One Go binary in a container, the front end embedded with `embed`, no npm in
the project.

- [What it does](#what-it-does)
- [How it works](#how-it-works)
- [Sign-in](#sign-in)
- [What the machine needs](#what-the-machine-needs)
- [Stack](#stack)
- [The tree](#the-tree)
- [Next](#next)

## What it does

| Screen | What is on it |
|---|---|
| **Sessions** | live sessions of Claude Code, Codex and Gemini (`agy`) by contour and project — who waits for you, who works, who is quiet — a counter of open requests, unseen calls, unanswered briefs and unfilled secrets opens their queue over the composer; a queue item finds its card in the feed, where a request is answered Done or Can't with a note — with the model, how full the context is and what each one does; the conversation as a feed — messages, thinking, tool calls, letters from other sessions and external peers, subagents, attachments — with the timeline of its work beside it, and a search through the whole of it that jumps to the place; the composer, typed or dictated (browser speech or an optional local voice socket), with files, a queue, `/` commands and `!` shell commands (where the agent supports them); the question sheet — an option, several, your own words, a note, skip one, or dismiss them all; the permission dock; stopping the turn, a piece of background work or a subagent, and the feeds of subagents and workflows; the checklist the session keeps and the person edits; the session card behind the icon in the header; its own first and restart messages, and its role in the project, which tells it from the other sessions of its repository; its briefs and published pages; the notepad of a secret it asks for, saved to a file on the host and never into the conversation; slash commands and screens such as `/mcp`, `/status` and `/hooks`; model, effort and permission mode picked from a list; Remote Control; observers and alarms with stop and cancel; context reset in place, conversion between agents, and moving a Gemini ACP session between project directories; the session terminal; a window on the host desktop; restart, freeze/thaw, Wrap up, Save and close, and close; session groups pinned first in their contour on every device; an archive of closed conversations, with resume. Claude lives in tmux or on the stream (`claude -p` under a holder) and moves between them; Codex runs under its home's app-server daemon or in tmux attached to it; Gemini runs under a per-session ACP holder (`aacpanel-exec -hold-agy`) or in tmux |
| **Plugins** | contour-scoped integrations built on a manifest and JSON Schemas — shipped with GitHub (PRs and CI), GitLab (MRs and pipelines) and YouGile (task board and filters) — approved by content hash and run in isolated systemd units; status chips in Sessions, view screens (including a task board with saved filters), gated actions with confirmation, plugin event notifications, and `<instance>__<tool>` MCP tools exposed to all three agents with `allow`, `ask` or `off` policy |
| **Terminals** | the panel's own shells on the host, opened at home or in a project of the map, and every other live tmux session of the user, to attach to or close |
| **Containers** | the "stack → containers" tree with processor, memory and size on disk; logs, starting and stopping a container, bringing a whole stack up and down |
| **Machine** | processor, memory, disks, network, top processes, checks on ports and external services; history with rollups by minute and by hour, charts from half an hour to a month; the versions of the enabled agents — Claude, Codex (both with updates) and Gemini (`agy`, read-only) — and the release of the panel with a newer one when it is out; planned host shutdown with staged warnings and automatic session revival after reboot; the heavy-run queue and LAN certificate status |
| **Profile map & Accounts** | "contour → group → project": where sessions may be opened, with what parameters, under which accounts (multi-account working contours with isolated homes, bindings, drift guard, login terminal and token storage). Settings inherit across six layers (`claude`, `panel`, `account`, `contour`, `group`, `project`) drawn from one schema, with a command preview; every change goes into a journal of the map covering contours, groups, projects, accounts, bindings and contour rules, with undo for a deleted project |
| **Repository** | the code of a project, read from the conversation that writes it: the run of what the branch changed, the tree of the working tree, `Files` and `Changes` views (the diff tells committed and uncommitted layers apart), who wrote each line and in which conversation, and notes on lines handed to the session |
| **Briefs** | long pieces a session publishes with questions in them, read and answered at whatever length it takes; decisions and notes go back to the session as a message, and so does word that you dismissed one |
| **Usage** | Claude, Codex and Gemini (`agy`) transcripts broken down: what went out over a day, by model, by tool, by account (including who ate each window), by project and session; the 5-hour and weekly limits of Claude, Codex and Gemini accounts |
| **Alerts** | 15 rule sources with thresholds and degradations against a container's own norm, acknowledged from the screen; 23 Web Push (VAPID) kinds chosen by kind and source, with a button in the push that quiets its source |
| **Journal** | everything the panel did on the host: who, when, from which device, how it ended |

The panel's own container is not shut down from here, and a push about a
session does not go to the device where that session is open right now.

An answer to a request stands in the feed as a panel card with the title,
Done or Can't, and the note. The text delivered to the session, including its
request id, opens under "What the session got". The time over the composer
and in the desktop graph is labelled "last reply".

A pin moves its group as it is pressed, ahead of the ordinary sections on
the phone and the project order at a desk. Its dimmed mark waits for the host
snapshot to confirm; a refusal restores the order and says why.
The phone reads **pinned → needs you → sessions**: pins in the order they
were set, unpinned projects waiting for you, then the rest in map order.
Working and idle rows keep their places. Closed conversations remain on the
list according to the Sessions preferences: `showClosed` (on by default) and
`listCards` (`1..100`, default `30`), plus anything closed within the last five
minutes.

**Dictation into the composer** is off until it is switched on for a device, in
Settings. With nothing to send the button is a switch — one press starts
listening, the next stops it, and what was heard stays in the field to be read
over before it goes; with words in it the button sends, and only a press held
talks. By default recognition uses the browser's speech API, which in Chrome
sends audio to Google; the switch says so before it is flipped. An optional
local voice compose override (`deploy/voice.yml`, `AACP_VOICE_DIR`) mounts a
private directory for a host dictation service instead. External host peers can
also exchange letters with sessions over per-peer unix sockets via
`deploy/peers.yml` (`AACP_PEERS_DIR`).

Beyond browser speech, the panel reaches out on its own for: Web Push
notifications; liveness probes of configured external services; the daily GitHub release check
(`AACP_UPDATE_CHECK=0` turns it off); periodic quota probes for Claude, Codex
and Gemini, plus Codex update checks and `claude.update` / `codex.update`;
optional Sonnet turn-end checks and `task.summary` calls; approved plugins that
declare network access; optional `lego` ACME/DNS-01 certificate renewal; and
the optional Tailscale container.

## How it works

Three processes, and this is the main decision of the project: **their sets of
rights are opposite, so they have no business being in one process**.

| Process | Where it lives | What it can do |
|---|---|---|
| `aacpanel` | container, distroless | nothing on the host; docker read-only through socket-proxy; optional private voice and peer sockets |
| `aacpanel-agent` | host, system unit | reading only, no graphics and no docker |
| `aacpanel-exec` | host, user unit | `docker.sock` and the graphical session; transcripts closed off explicitly; spawns approved plugins in transient systemd units |

The service faces the internet — so it must not read the conversation with the
model. The collector reads transcripts — so it must not run programs. The
executor runs programs — so transcripts are closed to it.

```
phone ──https──► aacpanel (container)
                    │
                    ├──► socket-proxy (GET-only) ──► docker.sock
                    ├──► Postgres (history, profile map, journal, devices)
                    ├──► host snapshot  ◄── aacpanel-agent (host)
                    ├──► optional private sockets (deploy/voice.yml, deploy/peers.yml)
                    └──► unix socket    ──► aacpanel-exec (host) ──► docker, tmux, claude, codex, agy
                                                       ├──► aacpanel-exec -hold     ──► claude -p (the stream)
                                                       ├──► aacpanel-exec -hold-agy ──► agy acp (Gemini)
                                                       ├──► codex app-server daemon (per codex home)
                                                       ├──► aacpanel-exec -heavy    ──► heavy-run queue
                                                       └──► systemd-run plugin unit ──► approved plugin

claude / codex / agy ──stdio──► aacpanel-exec -mcp: panel & plugin tools for the session
```

The service passes the executor a structure, not a string for a shell. An
unknown action is rejected, a container name is checked against the list docker
gives. Even full capture of the container yields exactly the list of actions
written down in `internal/action/action.go`.

The boundaries between the processes, and what the panel deliberately does not
have, are in [`ARCHITECTURE.md`](ARCHITECTURE.md).

## Sign-in

There are no passwords. The main door is a **passkey (WebAuthn)**: the first
device is enrolled with a one-time code from the machine itself, the next ones
with a code from the panel. The second door, a **long-lived token**, is for
where a passkey cannot work at all: a browser hands out a key only over https or
on localhost.

The session lives in a signed cookie: two deadlines, idle and absolute, both
mandatory. Devices are revoked one at a time; changing the signing key signs
everyone out at once.

The panel answers on several addresses at once — the domain, the local network
with its own certificate, a tailnet node, localhost — and after signing in the
client goes for data to the nearest one that answered.

## What the machine needs

| What | Without it |
|---|---|
| Linux with systemd | there is nothing to install |
| docker + compose v2 | there is no panel |
| tmux | no session will open |
| python3 | every screen is empty |
| claude, codex or agy | at least one of the three agents; the installer can install missing ones with their official scripts |
| a terminal (`konsole`, `gnome-terminal`, `alacritty`…) | no windows; the normal mode for a machine without graphics |

Postgres does not have to be installed, it arrives as a container, and neither
does Go: the installer downloads its own into a cache and builds itself and the
executor with it. On Debian, Ubuntu and their kin it offers to install docker,
compose, tmux, curl and lego with apt as well:

```bash
git clone https://github.com/BeMySlaveDarlin/aacpanel ~/aacpanel && ~/aacpanel/install.sh
```

What it asks, what it changes, and each of its steps done by hand —
[`INSTALL.md`](INSTALL.md).

## Stack

**The service** — Go, the standard library plus `pgx`, `go-webauthn`, `esbuild`
as a library, `coder/websocket`, `jsonschema/v6`, `yaml.v3`, `bubbletea/v2`
(with `bubbles/v2` and `lipgloss/v2`) for the installer UI, and two the viewer
needs: `go-gitdiff` to cut a diff into hunks and `chroma` to colour it. The
colouring is done here rather than in the browser — it costs about three
megabytes of the image and nothing on the wire, where a line travels as a run
length and a class number. The image is multi-stage and ends at `distroless`;
`govulncheck` sits inside the build, not in the memory of whoever builds it.

**The front end** — preact and htm, vendored as files; uPlot for charts, xterm
for the terminal, and lazy-loaded `mermaid.min.js` for diagrams. There is no
`package.json` and there will not be: the bundle is assembled by `cmd/webbuild`
with the same toolchain as the service and embedded into the binary. Inter and
JetBrains Mono lie next to it in the service worker precache — the page has no
external domains at all. The panel installs
as a PWA and works offline as far as that makes sense. Session names and
project task numbers inside conversations link straight to those sessions and
tasks. Links, text, files and local host paths can also be shared into any
session from other apps, OS menus, a bookmarklet or desktop drag-and-drop.

**The database** — Postgres in its own container. Metrics are partitioned,
retention detaches whole partitions. The service works under a role that cannot
wipe its own journal; DDL goes through a second connection under the schema
owner.

**The collector** — python3 with no dependencies, reads `/proc`, Claude, Codex
and Gemini transcripts, git metadata and file-backed task registries, writes a
snapshot that the container mounts read-only.

## The tree

| Path | What for |
|---|---|
| `cmd/aacpanel/` | the service: pages, API, streams, the action gate |
| `cmd/aacpanel-exec/` | the executor of actions on the host, plugin CLI (`new`, `check`, `dev`), heavy-run queue and MCP server |
| `cmd/webbuild/` | the front-end build |
| `cmd/aacpanel-install/` | the installer behind `./install.sh`: its commands and flags |
| `cmd/stream-contract/`, `cmd/codex-contract/`, `cmd/agy-contract/` | protocol contract checks for Claude stream, Codex daemon and Gemini ACP |
| `internal/install/` | the installer's engine: the check of the machine, the questions, the steps with their manifest and undo; `view/` and `ui/` draw it |
| `internal/release/` | a release of the panel: the order of releases, and the daily question to GitHub about the latest |
| `internal/action/` | the protocol between the service and the executor: the closed list of actions |
| `internal/executor/` | the actions themselves: containers, stacks, sessions, windows, accounts, plugins |
| `internal/launcher/` | starting Claude, Codex and Gemini sessions: environment, tmux, window, MCP wiring |
| `internal/stream/` | the holder of a Claude session on the stream: `claude -p` on the stream protocol |
| `internal/codex/` | the link to the app-server daemon of every codex home, and the contract of its protocol |
| `internal/agy/` | the per-session ACP holder for Gemini (`agy`), its turn-report spool, release tracking and protocol contract |
| `internal/mcp/`, `internal/toolset/` | the panel's MCP server and the one list of its tools (25 core tools plus 6 task-registry tools when panel-backed, plus approved plugin tools) |
| `internal/plugin/`, `internal/plugintools/` | plugin manifests, JSON Schema validation, hash approval, systemd isolation and MCP exposure |
| `internal/contourhome/`, `internal/contours/`, `internal/contourrules/` | multi-account working contours, shared/own home layout, drift guard and contour rules |
| `internal/schema/` | the launch parameters of the map as data: six inheritance layers, options, effective values and previews |
| `internal/heavy/` | the serialized heavy-run queue for session tests and builds |
| `internal/repo/` | the repository of a project for a screen: tree, files, history, notes |
| `internal/auth/` | passkeys, enrolment codes, cookie, token |
| `internal/store/` | Postgres: pool, migrations, partitions, writing metrics |
| `internal/chat/`, `internal/usage/` | the conversation feed and token usage |
| `internal/rules/`, `internal/notify/` | alert rules and pushes |
| `plugins/` | built-in contour plugins (`github`, `gitlab`, `yougile`, `jira`) and the stdlib-only Go `sdk` |
| `site/` | static landing page source (`index.src.html`, `style.css`), `build.py` and generated `index.html` |
| `web/` | the front end and `embed.go`, which embeds what was built |
| `web/check/` | front-end checks: sources and styles are read as text |
| `agent/` | the host collector of metrics and sessions |
| `deploy/` | schema migrations, systemd units, optional voice and peer compose files, claude hooks, the stand |

## Next

- [Wiki](https://github.com/BeMySlaveDarlin/aacpanel/wiki) — task-oriented guides for installing, sessions, agents, plugins, contours, accounts and operations.
- [Landing page](https://aacpanel.bemyslavedarlin.ru/) — overview of the workflow.
- [`INSTALL.md`](INSTALL.md) — `./install.sh`, and what each of its steps does, for doing it by hand.
- [`ARCHITECTURE.md`](ARCHITECTURE.md) — how it is built, the boundaries and what the panel does not have.
- [`CONTRIBUTING.md`](CONTRIBUTING.md) — build, checks, what is expected of a change.
- [`AGENTS.md`](AGENTS.md) — the same for a coding agent, plus the traps of this code.

## License

MIT — [`LICENSE`](LICENSE).
