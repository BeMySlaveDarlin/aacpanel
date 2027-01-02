# Architecture

What the panel is made of, who talks to whom, why the parts are split exactly
this way and what the panel deliberately does not have.

---

## The main constraint

The panel faces the internet and runs the machine. These two things do not live
in one process:

> **The web service has no rights on the host and will not get any.** It reaches
> docker through a proxy that passes reads only, and everything
> that changes the state of the machine it asks a separate process for, from a
> closed list of actions.

Everything else follows from that. Between the service and `docker.sock` stands
a socket-proxy with `POST` switched off — starting or removing a container this
way is physically impossible. The transcripts of the agents do not reach the
container at all: another process reads them and hands out only numbers. The
service passes the executor **a structure, not a string for a shell**, and even
full capture of the container yields exactly the lists of actions and questions
written down in `internal/action`.

---

## Three processes

| Process | Where | Rights | Job |
|---|---|---|---|
| `aacpanel` | container, distroless, under the owner's uid | nothing on the host; docker read-only | HTTP, API, streams, rules, pushes, database |
| `aacpanel-agent` | host, system unit | reading only, no graphics and no docker | metrics and agent sessions → snapshot |
| `aacpanel-exec` | host, user unit | `docker.sock`, the graphical session; transcripts closed off | carrying out actions |

The sets of rights of the collector and the executor are **opposite**, and that
is the reason there are two of them and not one.

The collector needs the agents' transcripts — the whole conversation with the
model is in there, keys, code, everything at once. That is why its unit is cut
down: `ProtectSystem=strict`, `ProtectHome=read-only`, it may write only into
its own state directory, and it has no graphics and no docker at all.

The executor needs exactly the opposite: `docker.sock`, the session bus, the
display — otherwise it will not open a terminal window. Transcripts it does not
need, and they are closed to it explicitly (`InaccessiblePaths` on the claude
projects directory). Folding this into one process would mean giving the reader
of the conversation the right to run programs.

The executor's unit is a user unit and not a system one for the same reason: a
system unit gets neither the address of the session bus, nor `XDG_RUNTIME_DIR`,
nor any link to the graphical shell.

**The executor does not see into other processes.** In the user manager of
systemd, every setting of a unit that needs a mount namespace of its own —
`ProtectKernelTunables`, `ProtectControlGroups` and `InaccessiblePaths` in the
executor's — brings `PrivateUsers` along, and the executor runs in a user
namespace of its own, its uid mapped onto itself and nothing else. The kernel
lets a reader there trace no process outside it, so `/proc/<pid>/environ`,
`cwd`, `exe`, `fd` and the rest of what it shows only to a tracer are refused
to the executor for every process it did not start; `stat`, `comm` and
`cmdline` are not. A test that lays out a `/proc` of its own reads all of it,
so the wall shows only on a live host. Every such read goes through
`internal/hostproc`. In a namespace of its own it asks the collector over
`seen.sock` — a system unit of the same user, in no namespace of its own — for
a variable out of the few the collector reads (`agent/seen.py`) or for the
working directory, never for a whole environment; outside one, it reads `/proc`
itself. PID 1 binds `seen.sock` for the collector, as "The delivery socket"
says. A collector that does not answer leaves the reading refused, as it was,
and the executor's journal says so once. A reading refused is told from a
variable a process has not, and unknown is not free: a session in the
directory the accounts share that nothing places, or an app-server of codex
whose home is not read, keeps the deletion of an account it may run on off.
`TestOnlyHostprocReadsWhatTheKernelGuards` refuses such a read anywhere else.

---

## Reading a repository

Git runs in the collector and nowhere else. The service has no rights on the
host, and that is not suspended for the sake of a diff: reading a repository is
reading, which is the collector's half of the split above. What comes back is
raw — the list of changed files, the listing of one directory, one blob, the
diff of one file, the trailer of one commit. Cutting a diff into hunks and
colouring it happens in the service, where a mistake costs a redraw rather than
a shell command on the host.

**One list of changes.** What the commits of a branch did, what the working tree
has done since, and what git does not know about at all arrive together. The
tree and the Changed list on a screen are the same set of files:
counted twice they come apart, and the file a person taps is not the file they
were shown. A file that is both in a commit and changed again since is marked as
not yet committed — that is the half still unanswered for.

**Files stay with the conversation.** At a desk the open file takes the feed's
place while its composer stays, under a row of open tabs (up to 8 per
conversation, kept in `localStorage` with least-recently-used eviction and
per-tab mode, window and scroll position). Returning to the feed leaves the
tabs intact. The directory tree and unified search open as an overlay drawer on
the right (`Files` button or `Ctrl K`), and `Pin` turns that drawer into a
resizable side column remembered on the device; while the feed is visible, open
files stand at the top of the panel under `Open`. On a phone, `Files` opens the
last file when one is open or the files sheet otherwise; the file fills the
screen with one back step straight back to the conversation, while the tree,
search and `Open` list open in a sheet above it. The tree expands directories
inline on both screens, compacts single-child folder chains into one row and
reveals the active file. File modes follow the file kind (`md`, `svg` and
`html` open in `Preview`, `csv`/`tsv` in `Table`, images, audio, video and PDF
in their viewers, logs over 2 MB at their `End` with `End / Start`, and unknown
binaries with name, size, mode, `Download` and `Ask about this file`), reusing
the viewer pieces from `filebody.js`. Large files stream line windows up to
256 MB without loading the whole file into memory, and a `tail` request reads
the last window with true line numbers. Unified search pairs file-name matching
with `GET /api/repo/search`, which runs literal case-insensitive `git grep`
(`LC_ALL=C.UTF-8`, untracked included, ignored and binary skipped, optional
subdirectory scope, capped at 100 files, 50 lines per file, 240 chars per
match and 5 seconds) and bypasses the service worker. Text scripts with the
execute bit are shown as code in both viewers; only compiled binaries stay
hidden. The local listener allows same-origin framing (`SAMEORIGIN` /
`frame-ancestors 'self'`) only for embedded page and inline-file routes and
keeps `DENY` / `frame-ancestors 'none'` everywhere else. Notes replace the list
inside the panel with a way back to Files. The side chat docks to the central
column, so it leaves the files column free even when the feed is showing code.

**References from code and documents.** Selecting lines in code, diffs (new
side, or deleted lines marked `deleted`), blame, numbered CSV tables or rendered
Markdown raises a compact action bar (`Ask`, `Note`, `Copy`) above the selection
at a desk and in the footer on a phone. `Ask` appends a reference card to a
horizontal scrolling row above the composer (up to 8 cards per message, kept in
`localStorage` under the conversation key so sessions stay isolated and cards
survive reloads; shared host paths append to the same row without overwriting
existing cards, and recalling a queued message merges returned cards ahead of
existing draft cards without duplicates). Cards travel to all three agents in one
format: `> [file /abs/path:40-52]` (or `· deleted`, plus optional `· "word"`)
followed by quoted excerpt lines (capped at 20 lines and 2000 chars, with
`@path` tokens containing `.` or `/` after line start or whitespace escaped in
one place — `escapeExcerptAt` in `web/src/screens/chat/place.js`, leaving bare
annotations like `@param`, `@Override` and `@media` untouched), back-to-back
before a blank line and the person's text; legacy `> [file /abs/path]` and call
cards continue to parse, and file excerpts are preserved on read. Context menus
(`ui/menu.js`) cover files, folders (`Search inside`), tabs (`Show in the tree`,
`Close`, `Close the others`), lines and code selections (`Find in the project`),
with `allowSelection` opting code lines in while the rest of the panel keeps the
browser's menu over selected text. On a desk, clicking a line number opens its
menu to the right of the gutter so line numbers below remain clickable; on a
phone, tapping a line number only selects and stretches the range using the
bottom bar without a popup menu. A second press stretches the range; `Escape`
clears it at a desk, and on a phone a tap on the code or on the same number.
Changing the file, mode or line window clears the selection too.
Matching an existing note (`noteAt`) compares path, range bounds and the first
line of the quote because the server caps stored quotes at 2000 runes. Name
search (`GET /api/repo/find`) accepts an optional `path` folder scope for
`Search inside`. Rendered Markdown inside Files carries `data-line` /
`data-end-line` (absent from feed Markdown), renders non-interactive task
checkboxes, resolves relative images through inline file download, renders
network images as clickable links without loading them (and local images without
`resolveImage` as file links with their alt text), uses GitHub-style heading
slugs (preserving `_`, single-space hyphens without collapsing, `-1`/`-2`
duplicate suffixes), safely decodes percent-encoded paths and anchors, and
follows `#anchor` and sibling file links. Live `path:line` and `path:start-end`
references resolve relative paths against the session/document directory while
checking containment and repository-relative paths against the collector's git
`root`, and work in subagent chats, tasks, handoffs, briefs, requests, side chat
and task reports (staying plain text when a document has no root or the path
lies outside it). The modal gallery file viewer (`Look`) mounts its `QuoteTip`
only inside `<dialog.pv>` and adds a file reference card when the file carries
a path; ordinary sheets mount no second quote button.

Diff hunks keep `content-visibility: auto` with per-hunk
`contain-intrinsic-size` derived from their row count so switching tabs returns
to the same spot in a multi-hunk diff.

**A revision travels with every window.** It holds the head, the branch, the
index state and the working-tree changes, independent of the comparison base.
A repository under a working session moves between two requests, and a window
answered from the new state while the list came from the old one is a diff
nobody can trust: it comes back stale, with the revision to ask again under.

**Where a branch came from is named, not guessed.** Git keeps no record of it.
The order is the project's own setting, then the upstream of the branch, then
the reflog, then the trunk — and which of them answered is said on the screen,
because none of them is right every time. An upstream or a parent from the
reflog that the trunk has outgrown gives way to the trunk: a branch
fast-forwarded onto the trunk after its upstream was merged would otherwise
count every later commit of the trunk as its own work.

**Colour travels as spans, not as html.** The service colours a file and sends a
run length and a class number per span: the same file as html is six to ten
times its own size on the wire. The colouring is keyed by the id of the blob it
came from — an id changes with the content and with nothing else, so an entry
never goes stale and nothing is invalidated by hand.

**Git is asked in one language.** Its output is read, not shown: under the
language of the host the messages arrive translated, and a reply parsed by its
words comes apart.

**The files do not need git.** A directory that is not a repository is a state
of the screen, not a failure — a project can be a shelf of notes. Its tree, its
files and a search by name are read off the disk: a file carries the id git
would give its content, counted by the collector, so its colouring is kept
under the same key either way. A search walks the disk breadth first under a
ceiling of names and of seconds, skips the directories tools fill, and says
when it stopped short — typing more of a name narrows what was found, not what
was walked. What belongs to a branch — the changes, a diff, the base, a commit,
the notes — answers that there is no repository, and the screen leaves it out
rather than drawing it empty.

---

## Who talks to whom

```
              ┌──────────────────────────────────────────────┐
  browser ───►│ aacpanel (container)                         │
   https      │  · pages and bundle (embed)                  │
              │  · /api/*, SSE                               │
              │  · alert rules, pushes, history              │
              └───┬───────┬──────────┬──────────┬────────────┘
                  │       │          │          │
        compose   │       │ volume   │ socket   │ socket
        network   │       │ :ro      │          │
                  ▼       ▼          ▼          ▼
          socket-proxy  snapshot  chat.sock  sock / term.sock
           (GET-only)  state.json usage.sock
                                  review.sock
                  │       ▲          ▲          ▲
                  ▼       │          │          │
            docker.sock   └── aacpanel-agent    └── aacpanel-exec
                                 (host)                (host)
                                    │  ◄── seen.sock ───  │
                                    │                     │
                            /proc, claude           docker, tmux, claude,
                            transcripts;            the terminal window,
                            ask, brief, page,       the holders of the
                            notify.sock for the     stream sessions
                            hooks and tools of
                            sessions
```

**The docker proxy ends itself when the socket under it is gone.** The socket
is mounted as a file, since its directory is `/run` with the sockets of every
user in it, and a file holds its inode: once the daemon makes its socket anew
while live-restore keeps the containers running, the proxy answers 503 until
its healthcheck, a ping through the proxy itself, ends it and the restart
policy mounts the new socket. While docker is silent the panel itself refuses
the tree, and every answer of the panel carries `X-Aacpanel`: with it the
client keeps the link live and says on the screen of the containers that
docker is silent, while the same 502 without it — a proxy in front of a panel
that is down — is no connection.

**The snapshot.** The collector writes the state of the machine as a file into
the state directory; that directory is mounted into the service read-only.
Everything else that only the host knows goes through it as well: the socket of
the conversation feed, the socket of token usage collection, the shelf of
readings.

**The action socket.** `0600` owned by the session owner — behind it is the
whole list of actions on the host, and its permissions must not be loosened.
That is why the service in the container runs under the same uid (`user:` in
compose). What is mounted is the **directory**, not the socket itself: a
bind-mount of a file is tied to the inode, and a restart of the executor would
silently break the link until the container was recreated.

**Every socket of the host is dialled at the request.** The container may come
up before the executor and the collector — the system docker starts it on a
reboot ahead of the owner's units, and a restart of either makes its socket
anew. So the service keeps each path it is given and never decides at its
start whether a part is there: the terminal, the chat, the shelf of readings
and usage collection dial their socket on every request, answer that the part
is unavailable for now while it is missing, and come alive with the first
request after it appears.

**Questions go down the same socket.** Besides actions, the service asks the
executor what it can do here, which permission a session is standing on,
whether it has a window open, its models, its MCP servers, what it says about
itself, its commands, one of its read-only screens of settings, a question
aside, and the models codex offers — asked of the daemon of any codex home,
since a launch parameter is picked before any session runs. A question changes
nothing on the host and is written to no journal, but its list is closed the
same way (`internal/action/validate.go`): an unknown one is refused without
being parsed.

One question does write: the service hands the executor the context guard of
every place the map knows — the cap and whether a session past it restarts —
and the executor keeps them in `~/.local/state/aacpanel/guards.tsv`, where the
prompt stamp reads them. That file is the only thing it touches, and it is
replaced whole. The guards go out at the start of the
service, after every change of the map and every five minutes, and every
fifteen seconds while they fail: an executor that was down when the map changed
catches up on its own, and a deploy does not leave the host unguarded while the
database migrates.

**The service coordinates restarts at the context cap.** Every five seconds it
reads the collector's snapshot. A Claude session, Codex daemon thread or Gemini ACP
session in a project with
`autoRestart`, with its turn over and no question or permission pending, is
asked to save once its context reaches the cap minus `guards.RestartMargin`,
or after at least ten minutes idle by `statusUpdatedAt` with context at 95% of
the cap. Both entrances require a known model window and use the same cycle.
The idle entrance gives up the remaining share of the cap so a session stopped
near it can prepare without another prompt growing its context. Background work
does not delay this command: the command asks the session to update its task
registry, save a handoff through its project's finalize skill where present,
commit completed work and cleanly stop its agents, workflows, background
commands and panel observers. The command and its reminders travel through
`session.send` inside a `<panel-message from="context restart">` tag: the session
receives a user prompt, and the feed draws a panel card. The session calls
`session_ready` and ends its turn; it does not call `session_restart` or tell
the person about the context or restart.
Paused sessions, sessions outside the map and projects without `autoRestart` are excluded.
Claude summarizes a conversation on its own once it nears its auto-compact
window, and its auto window folds a 1M context at about 40%, below any cap the
map allows, so the cap would never be reached; a window set to the cap still
folds a little before it. Every Claude session the panel starts therefore
carries `DISABLE_AUTO_COMPACT=1`: it never summarizes on its own, and `/compact`
by hand still works. The price: a session whose project has no `autoRestart`
grows to the model's limit and then fails with a prompt that is too long. A
launch whose `env` names `DISABLE_AUTO_COMPACT`, `DISABLE_COMPACT` or
`CLAUDE_CODE_AUTO_COMPACT_WINDOW` keeps its own values.
Codex and Gemini have no such switch, so the panel moves their summarizing as
far as it goes. Every Codex thread the panel starts, resumes or takes back
carries `model_auto_compact_token_limit` above any window, counted over
`body_after_prefix`: counted over the whole context it would be held to nine
tenths of the window. Codex then summarizes only at the very edge, 95% of the
window. A Gemini session gets `AGY_CLI_AUTO_COMPACT_OVERRIDE=99%`, unless the
environment of the host names another threshold; left alone, `agy` summarizes at
half of a 1M window. `/compact` by hand works in both.
Codex receives the command through its daemon's message path, without terminal
keystrokes, and its `session_ready` call is bound to the calling thread.
The cycle excludes Codex in tmux, and the prompt stamp gives it no automatic restart instruction.
The stamp confirms restart eligibility through the service's read-only
`/api/session/restart-policy` endpoint, which shares the cycle's map, pause and
transport checks and waits at most 100 ms; without confirmation it only warns
about the context cap.
With automatic restart confirmed, the stamp's context line gives only the
fill and model window, retaining a warning when that window is not exact.
It leaves out the cap and restart threshold so a session does not anticipate
the command and stop work short of the cycle's entrance. Without confirmation,
the line still names where to finalize.

The cycle is kept by conversation in `session_restarts`. A service replacement
keeps its command, readiness, reminder and restart attempt. Readiness alone
cannot end a process: a snapshot newer than readiness must show an idle session
with no agents, workflows, background commands or observers at work. The
collector dates the start of its read, so an idle read before readiness cannot
look newer just because collection ended later. Wake-ups
and alarms run nothing and do not hold it. On the stream, the holder's
`turnOver` also proves idleness when Claude still reports busy for a background
agent. The service then asks for a fresh
`session.restart`, naming the conversation; the executor checks that the named
conversation still runs. Codex starts a fresh thread in the same place in the
tree and transfers its children and their opening records to the replacement.
The readiness intent, when present, is the first message and wins over the session sheet, project and
contour. Without it the usual restart message inheritance applies, ending in
an empty composer when no level names a message.
The opening message travels in a `panel-message` tag and the feed draws it as a panel card.

A turn ending without readiness gets one reminder. Readiness followed by idle
with running work gets one reminder naming that work. Five minutes after the
reminder, an unmet condition permits a forced fresh restart, including stopping
an unfinished turn and its background work. A session whose answer after the
command is the subscription's limit cannot save until its window starts over,
so a restart or close goes ahead at once, without the reminder and the five
minutes; a wrap-up keeps waiting. A failed action is logged and
journaled and is retried no sooner than five minutes later, with at most three
restart or recovery attempts. If the old conversation disappeared during an
attempt, the cycle opens its project again and sends the saved readiness intent
in a `<panel-message from="context restart">` tag, as the panel's words rather than the person's.
The recovered session keeps the opener of the old conversation.
The opened session's name is persisted before delivery so a failed send retries
there instead of opening another session. A live replacement, an explicit close
outside the cycle or an exhausted attempt budget completes the cycle. Completed cycles
remain while their conversation lives; absent conversations older than a week
are pruned. Snapshots older than thirty seconds cannot advance a cycle.
Stopping the executor closes its listener and gives accepted session opens,
resumes, restarts and transport switches thirty seconds to finish before cancelling
them. Other requests are cancelled at once. Its unit signals only the main process
during this drain and allows forty-five seconds before killing remaining helpers.
The `context-guard` hook answers nothing so an installed Stop entry cannot
block finalization; the installer removes that entry and offers no cap hook.

**A restart can be prepared at the person's request.** The restart sheet offers
an empty conversation with no opening message, a restart that resumes the same
conversation, and the readiness cycle above. A clean restart suppresses the
session's saved message as well as the map's. On a same-conversation stream
restart (`resume`) with no explicit message, `OpClose` reports whether a turn was
running and not waiting on a request; if a turn was interrupted (and `Said` holds),
the executor passes a `<panel-message from="session restart">` continuation naming
the interruption time, active checklist step and lost tasks or panel shell commands
to the replacement without double-wrapping or saving it in `Launched`, while idle,
waiting and fresh restarts keep their own opening messages. A requested preparation is kept
with `manual` in `session_restarts`; it needs a live Claude session, Codex
daemon thread or Gemini ACP session in a mapped project, but no context
threshold or enabled automatic restart. It waits for the same idle and readiness
conditions, tells the session the person requested it, and marks its live row as
restarting until the cycle finishes. A repeated request preserves readiness and
the cycle's deadlines.

**Close and Wrap up use the same preparation cycle.** For a live Claude,
Codex daemon or Gemini ACP session in a mapped project with panel tools, the
close confirmation offers saving before closing by default and an immediate
close as its second choice. The panel asks for the task registry, handoff,
completed commits and background work to be settled, then waits for
`session_ready` and a fresh idle snapshot before issuing a conversation-bound
`session.close` through the ordinary executor and journal. A missing readiness
or unfinished work gets a reminder and the same five-minute grace before a
forced close. Codex and Gemini in tmux, sessions outside the panel's reach
and sessions without panel tools close directly. Wrap up uses the service
action `session.finalize`: it sends the same saving instruction and accepts
readiness, leaving the session open. It is offered in Claude's command picker,
Codex's thread actions and Gemini's command list. It has no forced close and
sends no plugin slash command. Readiness outside an active panel cycle is
refused.

Readiness for Close or Wrap up persists its acceptance time by conversation in
`session_finalizations`. An idle session shows `finalized`, and a close of that
quiet, saved conversation skips the saving instruction. The collector's
`lastTurnAt` dates incoming messages that start a turn (for Codex, `task_started`
events in the rollout), including pictures and panel instructions; a later input
removes the mark. Tool results, compact summaries and model requests do not
advance it, so the final model response after `session_ready` cannot undo its
own readiness. A restart makes a new conversation and needs no mark on the one
it replaces.

**Agent conversion rides the same save-ready cycle.** A managed live session
can switch between Claude, Codex and Gemini through `session.convert` (from the
session tools, conversation pie, desktop menu or the `session_convert` MCP
tool), queued under the same `pauseMu` lock as automatic restarts with
`finish='convert'` in `session_restarts` and its target agent in
`session_converts`. After the session writes a handoff and answers
`session_ready`, the service resolves the target agent's contour account and
model from the map, points the replacement's first message at that handoff
through `handoff_read`, and calls `session.convert` on the executor. The
executor opens the replacement first — always on the stream or Codex daemon so
it reports a real conversation id, excluding the outgoing conversation from
free-name checks so it keeps the session name — carries over the directory,
name, visual parent, opener, role and checklist across agent config
directories, moves live children's visual parents and transfers their opening
records (`PassOwners` and `PassPauseOwners`), and only then closes the old
session and removes its old role and checklist. A pre-existing role at the
target key is saved before pre-writing and restored if opening fails or the
replacement takes another name. If the replacement does not come up — including
an incomplete, unheld Codex thread or a Codex replacement whose opening handoff
message fails all retries, either of which is closed — the old session remains
open untouched. Once the replacement is live, the outgoing conversation is
marked superseded on disk so name-addressed actions resolve to the replacement
while conversation-addressed close and kill still reach the old session; a
failed close escalates to kill and keeps the conversion cycle open for retries
on later ticks until the old session is gone. Non-fatal post-start errors (such
as recording the opener) complete carry-over with a warning so conversion never
leaves zero sessions.

**The person can call a preparation off.** A cycle has no deadline of its own
before the reminder: a session busy with a turn, standing on a question or
paused holds it for as long as it stays so. Its row carries the cycle in
`restartPhase` — `queued` until the session can take the command, `saving`,
then `forcing`, with `since`, when the phase was asked for — and the button
that asked for it turns into its cancel in the same place; a preparation with
no button there, a wrap-up among them, is cancelled in place of the restart.
A question or a permission the session stands on keeps its place in the state
line over the phase, since the session cannot save before it is answered.

The service action `session.prepare.cancel` finds the active cycle by its
conversation, live or not, or by the name of its session. One statement marks
the cycle done, dates it in `cancelled_at` and drops its row of
`session_converts`; readiness that comes later is answered as cancelled. The
cancel takes `pauseMu` between two steps of the cycle. The tick holds it while
the host restarts or converts a session, so the cancel waits ten seconds and
then refuses, naming a step on its own conversation as too late. A conversion
whose replacement is already open cannot be undone: the cancel stops the
attempts to close the old session, and both stay.

A session that had the command is told, in the same envelope, that it goes on
with its context. The message is left out where it would do harm: over an open
question or permission, into a paused session it would wake, into a turn in
tmux where it would be typed on the screen, and on a stale snapshot. The cancel
holds without it, and its answer says the session was not told. A restart at
the cap cancelled so does not start on that conversation by itself again, and
the restart policy says so to the prompt stamp; the price is a session that
grows to its window until the person restarts it. Cancelling a preparation the
person asked for leaves the cap to its own rule ten minutes later: a request
that had hung for hours would otherwise be followed by the cap's at the next tick.

**A project pause belongs to the panel.** The `project.pause` service action
resolves a project, its map group or one session. Project and group scopes
include the sessions those sessions had the panel open one step down,
wherever they run. A session card defaults to that session alone and offers
its directly opened sessions through an initially off toggle. The request's
`alone` flag requires a session; without it, that session's scope includes the
sessions it opened. A paused card opens a viewing dial with its current end
marked; Continue includes its paused opened sessions by default, and the
toggle can leave them asleep. Change the end edits the same scope. The journal
records the scope and delivery failures. The pie's crown selects an end,
including a day from its second ring, within seven days or until lifted.
Pause and Continue toggle the crown by a press, including a release from
the opening gesture; hover and focus only read sector hints. The crown reads
live during a drag and keeps its chosen value otherwise. A click on the
chosen value clears it; a drag release and keyboard arrows choose it.
Days and project scopes are selected by a press and keep their marks across
hover. Pressing the chosen day clears its hour too; another day carries the
hour only while it fits the seven-day limit. Only the bar confirms the pause;
a release from a sliding gesture cannot press that bar. The project heading
and desktop menus share this dial, with project and map-group scope sectors;
once every live session under a heading
sleeps, the heading continues them all at a tap. Undo lifts the requested pause in the
same scope. Claude receives an instruction to
finish at a clean stopping point, start no new work and end its turn. The
panel keeps the conversation, name, project, contour, directory, transport,
parent conversation and deadline in `session_pauses`; a null deadline never
wakes on its own. A fresh census must show a completed turn
after that instruction, no pending question or permission, and no agents,
workflows, background commands or observers running. Alarms and wake-ups run
nothing and do not hold sleep. A stream session sleeps through
`session.freeze`, bound to its conversation.
The executor marks its alarms sleeping, freezes its dedicated transient unit
by writing `1` to its `cgroup.freeze`, writes its current memory to
`memory.reclaim` and confirms `frozen 1` in `cgroup.events`. Reclaim is best
effort: a refusal leaves the session frozen and names the reason in the result, with memory
left to the kernel under pressure. A partial reclaim is accepted without a
failure clause; pinned pages and the swap ceiling can leave memory resident.
A failed sleep thaws the unit and restores its alarms. The holder, Claude and
their MCP servers stay alive and visible to process and working-directory
inventories. The launcher can be gone while its cgroup remains populated, so
the manager's unit state does not govern sleep.
A session in tmux sleeps through `session.close` with the conversation check
and a sleep mark: its unit can hold every session of that tmux server and
cannot be frozen as one session. The database marks sleep before either
action so a reboot does not revive it as work that was running.

Sleeping cards remain in the sessions list, marked by the service in the
live census or supplied from their saved snapshot when the process is gone,
with `sleeping until` and the person's local clock, or
`sleeping` for a pause with no end. Continue wakes the conversation and removes
its pause; Close removes the sleep permanently. Other card actions are
unavailable while sleeping. A deadline that passed during a service or host
restart wakes from the database after startup. A sleeping conversation still
live wakes through `session.thaw`: the executor writes `0` to `cgroup.freeze`,
waits at most three seconds for `frozen 0` and restores its alarms before
delivery. Every wake of a live Claude stream conversation sends thaw, even
when its saved pause is not sleeping: a lost freeze reply can roll back the
record while leaving the process frozen. The live census supplies its
transport; a tmux session receives no thaw. A sleeping conversation absent
after a host reboot, or closed for tmux sleep, shares reboot recovery's silent
resume, batches of at most five, host memory admission and fresh census
confirmation. Parents precede their children when both wake in the same batch
sequence. A child woken alone keeps its sleeping parent by name through the
manual resume path, without waking it or lifting its pause. Its report reaches
the parent as a letter, which wakes the parent and lifts that pause before
delivery. Name, conversation, contour and transport remain those saved for
sleep. A deadline or Continue sends the instruction to continue after wake-up.
The sleep timer reads all sleeping alarms from the executor once per tick and
wakes at the earlier of the pause deadline and the next ring, including a
pause with no end. A ring lifts the pause and sends no continuation message:
the alarm delivers its own letter after thaw or resume. An absent process
uses the same admission and batches. The same tick cancels a sleeping alarm
whose conversation
is neither sleeping in the database nor live in the census. The alarm file
is the only schedule; the service keeps no copy. The price is a query to the
executor each tick and, for an absent process, memory admission and a fresh
census before the ring can be delivered.

Sleep keeps the visual parent and the opener as separate identities. The
fresh census before sleep supplies the parent, and the executor supplies
the opener. A conversation-bound close completes the child conversation in
its opening record before ending the process. Wake-up forwards the saved
opener and preserves the parent without requiring that session to be live
or sleeping. A live opener is resolved directly; an absent opener is restored
only from a record for that same child conversation and opener. A reused name
inherits no right to close or answer the child.

A `session.letter` from another session wakes the recipient and lifts its
pause, delivering the letter after the conversation is live. A person's
`session.send` wakes it for one answer and retains the deadline: a fresh census
after that message must show its turn and background work over before it sleeps
again. The `send_to_session` address list reads the panel's enriched snapshot,
marks sleeping recipients and names their deadlines; its letter wakes them.
A holder confirmed frozen is refused before any stream socket call, since a
connection to it would wait unanswered in the backlog. Close thaws it first
and then ends it normally. An unreadable freeze state leaves requests and
close on their ordinary path. Native Claude `SendMessage` cannot run in a
frozen process, and cannot reach one closed for tmux sleep. Sleep state belongs
to the panel; a sleeping pause is never put to sleep again by a later census tick.
Context-cap restarts wait while the conversation is paused.

Codex keeps its pause inside its process. Its instruction sets `pause`, or a
weekly `pause-no-end` alarm for a pause with no end, and ends its turn. A
replacement pause cancels its existing process alarm before sending the new
instruction. Continue
cancels that alarm before sending the continuation; a failed cancellation sends
nothing. Its `pauseAlarm` remains the collector's proof of a pause. Claude's
`pauseAlarm` in the service response is derived from the database. Both carry
the deadline in the message envelope so the feed does not parse prose. Codex's
indefinite pause costs one short model turn per week.

A Claude or Gemini (`agy`) row carries `limitHit` as `{at, window}` (`5h`, `7d`,
or empty for unknown) while its last answer is a usage-limit or quota error. The
collector reads Claude's through incremental session state and normalizes the
Gemini holder's timestamp string to `{at, window: ""}`; prompts and background
notifications leave it in place, and the next reply replaces it. The screen
checks that session's own account row or its agent's contour block (`gemini`,
`codex`, or root Claude) for the reset time and marks a conversation still
stopped after the reset as waiting for a person.

**Questions use the client's question tool.** The `turn` Stop hook checks
candidate turn endings synchronously. Claude uses Sonnet, Codex uses
`gpt-6-luna` low, and Gemini uses `gemini-4-hydrogen` low (both sharing the
one-off summary runner behind per-agent switches in `internal/question`, with
`CodexQuestionEnabled`, `AgyQuestionEnabled` and `AgyChecklistEnabled` on and
`CodexChecklistEnabled` off). A confirmed question to the person holds the stop
and asks the session to use its client question tool (`AskUserQuestion`, the
client's question tool on Codex, or `ask_question` on Gemini). A question in
prose creates no waiting card, act, parent letter or push. The collector indexes
actionable cards without inferring questions from assistant text or treating
human input as an answer to that text. Native question dialogs keep their own
answer path.

The model check runs only through the hook. Notifications holds its live switch,
on by default: off lets candidate turns stop without the model check. A missing
hook, an unreachable panel or an unreadable verdict also lets the turn stop;
there is no background classifier to recover those turns. The detailed blocking
rule and the cost of the check are described with tasks for the person's hands.

**The delivery socket.** The executor has no access to transcripts, yet typing
into a session in tmux is blind without them: whether the message landed, whether the
turn is over, which permission mode the session was last in — only the
transcript says. So it asks the collector over `seen.sock`, which PID 1 binds
for the collector: it names the conversation and a mark cut from the message,
and gets back a fact — found, seen, queued, ended, a mode — never a line of the
conversation. The reader of the conversation answers yes or no; the one that
types does not read.

PID 1 binds `seen.sock` (`aacpanel-agent@.socket`) in `/run/aacpanel-seen` and
hands it to the collector. The sandbox of the executor's unit puts it in a user
namespace of its own, and AppArmor on Ubuntu 23.10 and later refuses a connect
from there to a socket bound inside the mount namespace of a sandboxed unit, the
collector's; it takes one to a socket PID 1 binds. The collector keeps its
sandbox. Handed no socket, it binds one in its runtime directory,
`/run/aacpanel-agent`, where the executor asks while the unit's directory has
none.

After a successful pin, close, kill, restart, switch, open or resume, the executor
also sends `{"wake":"sessions"}` on that socket without waiting for the answer.
The session reader wakes, keeps a wake received during its pass for the next one,
and wakes the snapshot loop once its read is ready to publish.

The starting position is taken before typing. If that lookup fails, only the
screen can confirm the send: taking a position after typing would skip the
reply, and reading from the start could count an older one. Once a position is
known, a silent answer keeps it for the next check; a conversation known not to
exist starts at zero so its first reply can still be seen.

**The hooks of sessions.** Every hook the kit writes runs the executor's
binary: `aacpanel-exec hook <name>` reads the event's payload on stdin and
answers on stdout, and needs nothing on the machine but the binary every
install has. Its exit is 0 for every event and every outcome, a panic
included: an exit of 2 holds a `Stop` in a loop, refuses a tool call and throws
a prompt away. A hook that holds a `Stop` says so in its answer,
`{"decision": "block"}`, which lets the turn go on for one round. The
installer recognises the python forms too, including
`test -f <script> && python3 <script>`, and rewrites them in place. The limits
and session model are kept by `aacpanel-exec statusline`, which passes the
payload to the person's line through `AACP_STATUSLINE_NEXT`. codex runs the
hooks it shares with claude from `hooks.json` in its
home and only once they are trusted in its `config.toml`; the installer writes
both (INSTALL.md, S12a). The wiring's verification and `./install.sh check`
ask each home's daemon for `hooks/list`, with no thread: the installed entries
must be present, trusted and enabled. Without its socket the check runs a
private `codex app-server --stdio` with that `CODEX_HOME`, closes stdin after
the answer and waits for its exit; the context kills it at the deadline. The
program is the installer's answer to "What starts codex?", saved as `AACP_CODEX`
in `host.env` for the executor, updates and checks. Its default keeps that
file's value, then tries the installer's `AACP_CODEX`, `PATH`, the standalone
`~/.codex/packages/standalone/current/bin/codex` and `~/.local/bin/codex`, in
that order. The question appears only with a codex home or a launcher found.
The report names the server used, and neither path starts or stops the shared
daemon. Recomputing the
installer's hash alone would miss a change to codex's trust formula.

agy runs hooks of its own protocol from `~/.gemini/config/hooks.json`: a
payload in camelCase — `conversationId`, `cwd`, `lastUserInput`, `toolCall`
with `run_command`'s `CommandLine` — and answers of its own words. The
installer puts the hooks agy runs as well into a group of the panel's,
`aacpanel`, each command marked with `AACP_HOOK_AGY=1` (INSTALL.md, S12b), and
the dispatcher reads such a payload into claude's shape and says the reply in
agy's: a refusal is `{"decision": "deny"}`, any other answer of `PreToolUse`
is `{"decision": "allow"}` — agy's word that delegates to the next hook and the
person's rules, never `auto_approve`, which would pass agy's question by; a
held `Stop` is `{"decision": "continue"}` for one round, and the round after it
comes with `continuationActive`, read as `stop_hook_active`; words for the
model are a system message of `injectSteps`. `PreInvocation` comes before
every call of the model and stands for `UserPromptSubmit` only at the first
call after a new input of the person — the executor marks the last input of a
conversation in the state directory — since agy keeps every injected step in
the conversation. The stamp names the date, the load, the disks and the
alarms: the snapshot keeps no context or limits of agy's. The background
reminder goes by `fullyIdle`, background work present at successive stops,
and the checklist nudge reads the session's checklist and transcript
(`transcript_full.jsonl` when present), and the `turn` Stop hook checks
candidate turn endings when enabled for Gemini. A holder of the stream
serves no agy, so an agy hook answers wherever agy runs.

**The heavy gate.** On a machine of many sessions their tests at once take
more memory than it has, and the ceilings of memory kill a run without putting
runs in order; the host's queue, `aacpanel-exec -heavy`, does. The kit's part
Heavy-run queue puts `aacpanel-exec hook heavy-gate` on `PreToolUse` of `Bash`.
It reads the line the way the shell splits it — quotes, comments,
here-documents and substitutions honoured, each simple command at its command
word past assignments and the commands that only run the next one (`env`,
`nice`, `ionice`, `timeout`, `flock`, `time`, `taskset`, `npx`, `php`), one
level into `bash -c`, into the command of `docker exec` and `docker compose
run|exec` — and refuses a line that runs a test runner or a build of its table
outside the queue; a simple command already under `aacpanel-exec -heavy` is let
through. The reason gives the whole line back as `<executor> -heavy -- bash -c
'<line>'`, the executor being the binary that answered the hook, and asks for
`run_in_background` for a run that may wait. A refusal and not a rewrite of
the input: `updatedInput` comes with an allow, which would pass the question
of permission by, while a refusal reads the same to every version of claude.
codex calls the hook before a command of its shell with the same payload —
`tool_name` `Bash`, the command a string, `turn_id` besides — and takes the
same `permissionDecision: deny`, so the part goes into codex homes as well;
agy calls it before `run_command` and takes `{"decision": "deny"}`. Neither
has `run_in_background`, and their refusal does not point at it.
What the gate does not see — a heavy command inside a script of its own such as
`./run.sh`, a build under `npm run build`, a run nested deeper than one shell —
goes past the queue on purpose and is held by the ceilings of memory alone.

**The question socket.** The claude hook reports a session's question through
`ask.sock`, and that one lives in the collector's separate runtime directory,
not in the state directory: the latter is mounted into the service, and "a
session's question" would become data the panel accepts from whatever sticks out
into the internet.

**The brief socket.** A session can publish a brief: a task, why it matters,
and decisions whose options name a reason, a cost and estimated agent hours.
Each single choice has one recommendation; multiple choices have at least one.
Supporting context is folded on the screen. Reading without decisions travels
through `file_send`. The document stays whole on the host beside the question
book. It takes the same road as a question and for the same reason — data from
a session is taken by the host, never by the service that faces the internet —
but it is a different kind of thing, and the differences are what shape it.

A question stops the turn and is answered in seconds; a brief is read for as
long as it takes and **outlives the conversation that wrote it**. So it is swept
by age and by count, never by whether its session is still alive: a sweep on a
dead session would take the document out from under the person reading it. It
is kept one file per brief, because a brief runs to tens of kilobytes and the
screen opens one at a time.

**The document never enters the database.** What the panel keeps is the part a
person typed into it — the picks, the notes, the mark that it was sent. The
brief itself carries whatever the session was talking about, and that belongs
on the host with the transcripts, not in the store of a service exposed to the
internet.

**The answers belong to one publication.** A brief is named by its id and
born when it first goes on the shelf; a reissue under the same id keeps the
birth and the answers. A session removes its brief through the collector,
which does not tell the panel, so the draft of a removed brief stays in the
database — and a brief published again under the same id is born anew: the
answers typed into the first do not show in it, on its screen, on the shelf or
in what goes to the session, and the mark that the first was sent does not
lock it. The draft names the birth it was typed into, and the collector puts
the birth on every card of the shelf, so the list tells the two apart without
opening either.

**The answers travel back as an ordinary message.** The person sends the
saved draft through `POST /api/briefs/{id}/send`. The service locks the draft,
checks that at least one decision has a pick, builds the message in document
order, sends it through the existing `session.send` gate and journal, and marks
it sent before releasing the row. Each decision title has its own numbered line, followed by `picked:` with
the selected labels and whether they match the recommendation, or `no answer`.
Separating the lines keeps a colon in a title from being read as the choice.
Decision notes and the shared task note follow their choices. Saving and a
second send wait for the same row, and a sent publication is closed.

The message id is derived from the brief id and its birth, so retrying after
an interrupted acknowledgement uses the same delivery identity. The database
and the executor cannot commit together: delivery can succeed while saving the
mark fails. The response says so, and retry uses that identity rather than
creating another letter. The live author receives it, or a live session in the
same directory carries the work on. Without either, the send is refused and
the draft stays open. No new right or action is needed.

**A brief not sent yet is dismissed, not just removed.** Its session may be
waiting for the answers, so `POST /api/briefs/{id}/dismiss` first sends it a
letter the way decisions go — no decisions were made, the person will answer in
the conversation, and the notes they had typed — and then takes the document
and its draft off the shelf. With no live session to tell, the brief goes all
the same and the screen says so; a live session that did not take the letter
keeps the brief. The document staying after the letter went leaves
`dismissed_at` on the draft: dismissing again only removes it, and the mark
belongs to one publication as the answers do. A sent brief is refused here and
keeps Remove, which tells nobody. The cross on the shelf follows the same rule,
and a document of the unsupported form is only removed.

The collector accepts only the task-and-decisions form for publication.
A question document found on the shelf still has a card, but opening or
answering it reports that its format is unsupported. Drafts use only the
decision shape. Replies already sent in the question form remain folded cards
in the transcript; their parser is kept for reading that history.

**The shelf of readings.** A review of a branch travels the other way: the
person writes notes on lines of code, and the session is handed them. The notes
are kept in the database while they are being written, the way the answers of a
brief are, and go out as a file on a shelf of the host — a file can grow a field
without breaking whoever already reads it, and a session finds a path in its
composer instead of a wall of quotes.

Writing the file is the one operation of the viewer that writes at all, so the
directory is fixed in the code and the name of the file is made by the panel
from the name of the reading; a name that is not a plain one is refused rather
than repaired into something that lands elsewhere. It has a socket of its own
because a reading is up to two hundred notes with the lines they stand on, and
the socket of the conversation feed answers a request that fits in one read.

The session is told the same way a brief is answered — through `session.send`,
through the queue of a busy composer — and the reading is written down as gone
only once that has happened. Told before the file exists, a session would open a
path to nothing; settled before the signal, a reading that never left would read
as delivered.

Every note carries the text of its line and an optional `endLine` when it spans
a range (`endLine` is omitted for single-line notes and rejected when it precedes
`line`). A branch moves while it is being read, so a number alone stops meaning
anything the moment somebody commits above it: the text identifies the line, the
number says where to look first, and three lines is as far as it looks. Further
than that is different code wearing the same words, and such a note is set apart
as outdated rather than dropped onto a stranger.

**Nothing the session writes is markup.** Every field of the document is text
carrying inline markdown at most, and the panel turns that into nodes on its
own side. A brief is written by a model and read in an application that runs
the machine; html from there would be a hole with an author.

**The page socket.** A session publishes an artifact into the account it works
under. The person reading the panel is signed into one account at a time, and a
machine that serves several contours publishes under several: the address on
the card then opens for whoever happens to match and refuses everyone else. So
the page is copied as it goes out, on a socket of its own beside the brief, and
the panel shows the copy.

The copy is the page and nothing else. Its supporting files and its uploaded
assets stay where they were published: a page built from several files shows
here without them. It is swept by age, by count and by the room the copies take
together, and it never enters the database — it is somebody's document, and it
belongs on the host with the transcripts.

**A kept page is foreign code, and it runs.** A page that draws nothing is not
the page anybody published, so the frame it opens in may run scripts. What it
may not have is the origin of the panel: without that the cookie is not the
page's to read, and the route serving the copy repeats the sandbox in a header
of its own, so the rule holds even when the address is opened outside any
frame. HTML project files use a sandboxed response route too, with the same
session and path check as file downloads. Their policy allows inline scripts
and styles, the pictures, fonts, sound and video the page carries inside, file
downloads and clipboard writing while denying network access, forms, popups,
clipboard reading and top navigation.
When the opaque origin denies local or session storage, an inline shim gives
the document storage in memory, discarded when that document is left.
Inline documents keep an empty sandbox; scripts never run in srcdoc.

**The call socket.** A session can also call the person to it: one line through
`notify.sock`, in the same runtime directory and for the same reason, which the
panel carries to their phone as a push that opens that session. It is not a
question and not a request for a permission — nothing waits for an answer, and
the turn goes on. What keeps it from becoming a bell nobody hears is the
collector, which takes one call a minute from a session and cuts the line to a
length a phone shows; a call the panel has not carried away within a few minutes
goes stale there, because a push is for now.

A call also stays where the person looks next. The feed draws it as a card
from the call itself, the line the phone got, and a refusal of the tool marks
the card with its reason, as a letter that reached nobody is marked. The panel
keeps the last open call of each conversation in `acts` and marks the
session in the lists until the person opens its feed on any device: the call
was for the person, not for a device, and the mark does not go stale. Opening
is the view mark a poll of the host carries, and a screen polls the moment a
feed opens, so a glance shorter than the gap between polls still counts; until
that poll answers, the device that opened the feed hides the mark itself. A
call made while some device has the session on screen sets no mark, as it
sends that device no push. A new call withdraws the previous open call; closed calls are kept for a month.

A call does not travel in the snapshot. The panel keeps a request for the calls
waiting on the chat socket, and the collector answers it the moment it takes
one, so the push is in the queue within a second of the tool saying the person
was called; the snapshot is written on a tick and read on a slower one, and a
call standing in it would reach the phone up to a minute late. The price is a
thread of the collector held by the waiting request and a fresh request every
few seconds while nobody calls. Whether the phone is looking at that session is
still asked when the push is sent.

**Tasks for the person's hands.** `request` reaches the local listener named
by `AACP_PANEL_URL`, for Claude and Codex alike. Its caller supplies the
conversation through the MCP binding; the service finds its live session
name in the snapshot. The public listener cannot create or withdraw these
tasks. A `do` act holds a title (120 characters), a blocking flag and one to
ten steps. Each step names its executor (`you` or `agent`) and Markdown text
(500 characters); only a person's step may carry a command (2000 characters).
The first step belongs to the person. Commands run in individual panel
terminals in the live conversation's cwd, including a worktree. Their output
stays in the act, outside the conversation. Done applies only to a human step
without a command; a successful command closes its step by exit status.

`act.run` and `act.stop` pass the action gate on every listener that signs a
person in, the terminals served there or not: nobody types into the terminal of
a step, and the command is the one the act keeps. The key of another machine
and an outside participant have neither. The service takes the command from the act, locks its row and saves
an assigned terminal before starting it. Retries use that terminal and the same
executor request id, so a second press or a service restart cannot run a second
command. The executor checks the real directory against home and project roots;
the human terminal-place menu does not limit a chain's cwd. Stop captures the
output, closes the terminal and leaves the step stopped, ready for another Run,
without waking the agent.

A human command step runs with its input on `/dev/null`: a prompt meets the end
of input at once, and a program that asks only on a terminal does not ask, so
a step never waits on a question nobody watches; a step that needs typed input
is the person's without a command. The service polls running command steps every two seconds through its private
`term.peek` action. A read that answered is no action and is not journaled;
a refused one is, with its reason. Exit zero advances the chain. A nonzero exit pauses it in
`failed`, with its current step unchanged and no closing time. The agent can
reopen that failed human step, withdraw the chain, or replace it. Can't declines
the chain with the person's reason. The person cancels an open or failed chain
from its card, whatever step it stands on: `act.cancel` captures and stops a
running command as Stop does, closes every terminal of the chain, and withdraws
it with the person as its closer and `cancel` as its outcome, beside their
optional reason. The session's own withdrawal carries no outcome, so the two
are told apart. A cancel starts no terminal, so it is served wherever Can't is,
a running command included; like Done and Can't, it waits while a preceding
summary is undelivered. A step's terminal lives only while its step
runs: once the poll has read the exit status, saved the capture and advanced
the step, it closes that terminal, though the chain may wait hours on an agent
or a failed step; otherwise remain-on-exit leaves a dead pane on the Terminals
screen. Withdrawal, a cancel, reopening, Stop and a completed chain close the rest. A
terminal that did not close is tried again on the next poll and never rolls
back the step it belonged to. An agent reports only its own current step through
`request {id, step, outcome, note?}`; it cannot mark a human step done.

A following human step without `from` pushes with the title without waking the model. A
following agent step, a failure, the end of a chain and the person's cancel
each deliver one summary through `session.send`, for Claude and Codex alike.
The summary names the act, steps since the preceding wake, exit codes,
durations and log paths; only the failed step and the last step with output
include their tails. The summary of a cancel tells the session to stop waiting
on the chain and carries the person's reason; a failed step its failure
already told is not told again. Each tail is
bounded to forty lines and four thousand characters. The full terminal capture
is kept on the host under `~/.local/state/aacpanel/acts/<id>/<step>.log`, mode
0600. Neither capture nor command text enters the action journal. A pending
summary is saved in the same transaction as the step and retried with its own
message identity after a failed delivery or a service restart.

`acts` owns the waiting lifecycle: `do`, `secret`, `call` and `claim` share open,
answered, declined and withdrawn states; a chain also has the paused `failed`
state. Its current step is numbered from one and its output array has one slot
per step, null until used. Markdown requests in stored history keep their
string-shaped body and rendering.

Closed `ask` acts remain cards in the conversation, including their recorded
questions and answers. Open asks are withdrawn by migration, and the act API
neither creates nor answers them. Questions use the client's question tool,
which holds the request until the answer arrives. Turn classification keeps only
its claim and verdict in `text_questions`; saving a question verdict creates no
act and sends no notification.

A letter with `expects: reply` or `expects: done` creates a `claim` act.
Its sender is the act's conversation and session; its recipient is kept by
session name, with the receiving conversation for the feed. A replacement
conversation under the same name inherits incoming claims. The act stores the
subject and expectation, never the letter's text. The delivered letter carries
the claim id. Only an explicit `re` from its recipient can answer it; `done`
settles either expectation, `cant` declines, and `reply` settles a reply claim
but leaves a work claim open. The sender can withdraw by letter; a recipient
that is neither live nor sleeping gets no letter, and the claim closes all the
same. When the panel permanently closes or kills a session — by direct close or
kill, prepared close, close of a sleeping session, or `session_close` of a
session or child, excluding sleep closes and conversions — open incoming claims
addressed to it are declined immediately (`cant`, by `panel`) and each sender
receives a panel letter naming the claim, its subject and the closed recipient.
When a recipient disappears outside the panel, `acts.peer_seen_at` keeps when it
was last seen live or sleeping so service restarts do not reset the countdown;
after an hour absent the panel declines the claim and mails the sender the same
way. A recipient back under its name within the hour refreshes that timestamp
and keeps its claims; an empty host snapshot declines nothing. The person's
`act.withdraw` journals the withdrawal in the service and tells both sides,
without adding a host action. Reply delivery precedes closure under a row lock,
so failed delivery leaves the claim open.

Claims have no due unless the sender gives one or the recipient's project,
group or contour sets `claimDue`. Without it there are no reminders. At the due the
panel mails the recipient; after `parentQuestionWait` it tells the sender and,
when `parentQuestions` permits and the recipient has an opener, that opener.
After another wait it pushes to the person. Without that parent stage the push
goes with the sender's overdue letter. A rung is committed before delivery,
with a distinct message id per recipient and rung: delivery failure is logged
and still spends the rung. This trades retry for bounded reminders across
service restarts. Closure stops the ladder. Open incoming and outgoing claims
travel in the session snapshot separately from the person's waiting work and
do not contribute to the move counter.

The synchronous `turn` Stop hook takes `last_assistant_message` from the
event, falling back to the transcript (`transcript_path` on Claude, rollout
items on Codex, `transcript_full.jsonl` on Gemini) when that text is absent or
empty, then calls the local `/api/turn` endpoint with a fifteen-second deadline
(fourteen seconds on the service). On Claude, a matching text record in the
current turn supplies the message UUID; without one (and on Codex, or on Gemini
with Stop text), the hook uses a deterministic version-eight UUID from SHA-256
of the conversation, a NUL separator and the trimmed text. The hook does not
wait for the transcript write: stream callbacks can precede it. A shared cheap
filter admits a question mark outside code and links, request words in the last
eight hundred characters, or a code fence in the last twelve hundred. Claude runs Sonnet in the session's contour with no conversation, tools or MCP:
haiku read the same text differently from run to run. Codex (`gpt-6-luna` low)
and Gemini (`gemini-4-hydrogen` low) run through `internal/launcher`'s one-off
`Summarize` path (controlled by `CodexQuestionEnabled` and `AgyQuestionEnabled`
in `internal/question`, both enabled) with the same system prompt, no tools, and
no saved session. Codex runs with a temporary `CODEX_HOME` containing only a
symlink to the real home's `auth.json` so `AGENTS.md` and `config.toml` do not
bloat every prompt while in-place token refreshes still hit the real file; a
home without `auth.json` fails explicitly. Gemini places the system prompt in
its temporary custom agent file and sends only the JSON data in `session/prompt`.
With
the text goes what the person said in the turn (prompt and queued input on
Claude, `UserMessage` on Codex, unwrapped `USER_INPUT` or `lastUserInput` on
Gemini), so that waiting for what the person said they would send is not taken
for a question; and what the agent already asked through its question form
(`AskUserQuestion` on Claude, `verified_answer` / async `AgentMessage` on Codex,
`ask_question` on Gemini): at most eight questions, newest first, each bounded
to 200 characters and with its answer when it has one, so a retelling of a form,
a report of its answer or waiting on it is not taken for a new question. The
claim keyed by conversation and message prevents a second paid call. The hook
holds the stop for a confirmed question to the person and requires the agent's
question tool. A question takes priority over a manual action in the same
verdict. Only Claude handles `action` and drafts a card: on Codex and Gemini,
`action` neither calls `draftCard` nor holds the turn. Without a question on
Claude, a nonempty manual action is drafted into a card, and holds the stop
only when the draft leaves it to the session and no `do` act is open and
requires `request` or `secret_ask`. A timeout, missing model, unreadable
verdict, subagent, disabled agent switch, session outside the panel or
answering round holds nothing. Repeated and concurrent Stops read the saved
verdict instead of spending another call. The price is one model call and its
latency on each candidate, plus a correction turn when the hook blocks; failure
leaves the turn free to stop. Disabling the live model check removes both
corrections. No scan of the collector's waiting cards classifies prose.

A manual action rarely needs the session again: its message usually holds the
whole step. When the conversation has no open `do` act, the service asks haiku,
run as the check above runs sonnet, to draft the request from the message, what
the person said, and the open requests of the same contour; those of another
contour are never told. The whole conversation is not given: the models share
no prompt cache, so reading it would cost what the saved turn does. The draft
ends in a card, in no card because one stands or another session leads the
step, or in the step left to the session, which the hook then holds as before —
as it does when the draft fails, comes late or names any other reason. A
command enters a card only when the message holds it character for character,
since it gets a Run button; one the model wrote or completed leaves the step to
the session. Such an act carries `source: panel`. No tool call stands behind it
in the transcript, so the feed places it by its time and its header says it is
from the agent's words. The turn stays ended: the hook leaves a line in the
state directory, and the stamp tells the session with its next prompt which
request stands and not to post it again. The price is a second model call on
turns that ask for manual work, several seconds before they end, and now and
then a card nobody needed, which the person cancels.

A new call withdraws its open predecessor, and closed calls expire after thirty
days.

The quick commands are the person's acts towards the session, opened from ⌘ in
the strip under the composer as a ring rather than a sheet. Its sectors are
phrases: each goes to the session through `session.send` exactly as written,
as if typed, and wakes it like any message. The phrases are the `quick`
session message, one per line and at most five, inherited from session to
project to contour like the restart message, with an English default when
nothing above sets them; a person keeps their own words there. The crown over
the ring holds what the panel does itself: Restart through `session.restart`,
Pause of this session alone on the dial, and Report & close, which is a fixed
phrase asking the session to report to its opener, or to the person when none
opened it, and close itself. Restart and Report & close take a tap only, since
a slide that ends over them by accident ends work. A tap on ⌘ opens the ring
with nothing chosen; the first sector is chosen only for the keyboard.

The counter in both session lists opens the conversation. Its lower strip
counts open acts and briefs together with the native question or permission.
The oldest blocking item opens first, then the oldest item; a new arrival does
not replace the form the person is filling in. The form stands at the end of
the feed as its last message on both phone and desktop: the feed above it
scrolls as ever, and the message field and its strips stay whole under it.
Sessions outside the panel get no form, since nothing could deliver the answer.
A chain is never put into the form. It stays open for hours, often on the
agent's step, and everything the session writes meanwhile would pile up above
a card held at the end; it stands where it was posted and is worked there. A
press on the counter cycles the items: one the form takes is put into it, and
a chain is revealed in its own row, read in a window around it when it is above
the feed on screen. The push of a chain's human step names the act in its
address, `/app?session=<name>&act=<id>`, and the conversation opens on that row
once the feed and the act are read, once a tap, so the reader's scrolling after
it stays theirs. Opening the session
settles its call through `acts`, on every device, and none of the other items.
The service adds the summary to the host snapshot: the collector supplies card
anchors, the database supplies open acts and brief state. The collector indexes
only these cards and reads new transcript records after the first listing; it
keeps no second copy of the whole feed.

The device keeps the reading position of its last fifty scrolled-up conversations
in one local storage entry: the row's position and its offset from the feed's
top edge. The map is read once per page; row measurement and storage writes
wait for a pause in scrolling, with an immediate flush before the feed leaves
the document or the page becomes hidden. Returning reads a window around an
anchor outside the fresh tail; a missing row uses the nearest surviving position. The end needs no entry,
so returning there follows everything that arrived while away. A row anchor
costs the extra window read when the tail no longer contains it.

**The feed goes on above the start of a conversation with the one the session
ran before it.** A restart, a reset, a conversion or a move to another directory
gives the session a new conversation, and the files and answers given before it
stay in the old transcript. Once its own rows reach the start, the feed asks
`GET /api/chat/previous` which conversation this one took over from, and a scroll
up reads that one by the same pages, above a line that says what ended it and
when, and so on up the chain. Positions are places in one transcript and repeat in another, so each
earlier conversation is a list of its own, everything opened from it is asked by
its id, and its rows carry no position: the search and the reading position see
only the conversation on screen. An earlier conversation is only read — nothing in
it is answered, edited or run — and none of it reaches the model. The price is
that a feed left inside an earlier conversation comes back at the start of the
present one, and that a handover the host did not name leaves no way up.

A chain whose current human command is running, including a reserved terminal
awaiting launch, carries `running` in the waiting summary. Its card, move pill
and session state stay calm: Run hands the step to the command, so it is no
longer the person's move until the command stops or another human step begins.

A human command step accepts optional `from` and `until` in RFC 3339 with an
offset. Run is admitted only from the opening until the closing time; a command
admitted inside the window finishes even after it closes. Before the opening
the chain is quiet and is not the person's move. Its waiting summary carries
`scheduled`, `from` and `until`; screens follow those times with a timer, and
the session card puts the opening in its time corner without the task title.
After the closing the person must answer Can't or cancel. A step with `from`
replaces its ordinary request push with one five minutes before opening and
one when it opens. A chain created less than five minutes before opening skips
the advance push; a poll after closing sends neither. Each push spends a mark
in the step's output before delivery, under the act's row lock. A restart
cannot repeat it; a crash between commit and delivery can lose it.

A chain's card shows every step open, its current step marked. Human command steps
have Run, terminal access and Stop; human steps without a command have Done
and Can't, with a note or reason above the answer row. Agent steps show their
status and reported note. An open chain, failed or not and on any step, has
Cancel chain at its foot: the first press opens an optional reason and turns
into the button that confirms, as Can't does, since a chain stays open for
hours and a press on the way past must not end it. A cancelled chain's head
says it was cancelled by the person, its reason under the steps, and the line
of its summary says the same. Archived Markdown requests retain the feed's copy
and Run buttons. For those requests and secret refusals, `session.send`
accepts the act id and answer; the service builds the message from the stored
title, checks its conversation and locks the row while the executor accepts
it. Only then is it marked answered. A failed delivery leaves it open, and a
retry preserves the message id where the transport deduplicates messages.

Every act stands in the feed as its card where it was posted: a chain, a
Markdown request, a secret, a question. The head of a request or a secret
says where it stands — the person's to answer, done, can't, filled in, won't
give, withdrawn. An open request or secret is answered in the form at the end
of the feed: its card carries no steps, only a button that puts it into the
form, and no button where no form stands, in an archived session or one
outside the panel. A closed one keeps what it was answered with: a request
its steps and the person's note, a secret the time and the path it was saved
to, or the reason it was refused — never its value or template. A chain whose
act has not been read yet stands as a marker until it is.

A reply carrying an id in `GET /api/acts` is matched to its act by that id.
Under a chain or a question it stays a quiet line; under a request or a
secret it is not drawn, since the card says the same. A reply whose act's row
is outside the loaded window stands as a quiet line of its own that opens in
full on a press. Matching by stored id keeps the reply independent of its
wording. The whole-text parsers remain for history without act data.
The time over the composer and in the desktop graph says "last reply" so it
does not read as the time of a task for the person's hands.

**The notepad of secrets.** A session that needs a credential — a token, a
password, the env file of a database — asks the person for it with
`secret_ask`, not in the conversation, where the value would settle in the
transcript, in the feed and in whatever the phone keeps of the feed. The tool
takes a name, a title and the notepad to start from — `KEY=` lines with a
comment on where each value is found — calls the phone through `notify.sock`,
and answers with the name first. The feed draws a card from the call and that
answer, as it draws the card of a brief. The tool first records a `secret`
act through the local `/api/acts` endpoint, then calls the phone. The template
is a description of the requested values, not a place for those values.

The person fills the notepad in the composer form and saves it. The text
travels in the body of `secret.put` and nowhere else: the service journals the
name and the length, the executor writes the file and answers with the name
and the size, and no journal, audit line, log, snapshot, socket answer or
refusal carries a byte of it. The form holds the text in memory until it
leaves, never in a draft or in the storage of the browser, and the service
worker keeps only answers to GET, which never carry it. The file is
`~/.local/state/aacpanel/secrets/<name>` (`$XDG_STATE_HOME` moves it), 0600 in a
directory of 0700 — outside the state directory of the panel, which is mounted
into the container, and outside the directory of files sent from the phone,
which the feed opens. A save under a name already there replaces the file
through a temporary one beside it and a rename: that is how a token is rotated.
The act holds the name, title and template, never the secret values. Saving
with an act settles that act; saving from Secrets settles every open secret act
with the same name. A refusal is a person's message with the act id, delivered
through `session.send`. The id also names the answer message in the transport.
Then the session is told the path the way any message of the panel reaches it —
typed, sent on the stream, or queued behind a busy composer — with the names of
the keys and of the ones left empty, never a value; a session that could not be
told leaves the file in place, and the refusal names it. The list on the screen
is a question to the executor that names the files with their sizes and
times, and `secret.drop` removes one.

**What keeps a secret out of the transcript is a rule, not a wall.** The
session runs as the owner, and the owner reads the owner's files: the tool's
word tells the model to use the file by its path — `--env-file`, a redirect,
`--password-stdin` — and never to read or print it, since whatever it reads
goes into the transcript, and nothing on the host enforces that. What the panel
holds itself is its readers of files, the one of the feed and the screen of
files of a project: both refuse a path whose real path lies in the directory of
secrets, even for a conversation running in the home directory, because the message names the path, the feed makes a path a link,
and the service worker would keep what the link opened on the phone.

---

## Claude Code background sessions

A `claude --bg` conversation is kept by Claude Code's own daemon, outside the
panel's holders and tmux sessions. The collector recognises `kind: "bg"` in a
live process's session file and reports transport `bg`. One-shot `claude -p`
runs without a panel holder remain excluded. Project placement and the feed
use the same working directory and transcript as other Claude conversations.

The public `claude agents --json` catalogue is read per config directory with
a timeout, no more often than the session collection interval. `blocked`
means waiting for a person, `working` or busy means working, and idle means
free. A failed or unmatched catalogue entry leaves a live session visible
with unknown state. These sessions are marked outside the panel's input
transport, so automatic restart, pause instructions, questions, permissions
and the composer cannot write to them.

The executor provides `session.bgattach`, `session.bgstop` and
`session.bgadopt`. Attachment opens a panel terminal running `claude attach`
with the file's job id; stop calls `claude stop`. Adoption stops the background
session, waits for its process to exit with a deadline, then resumes the same
conversation and name on the stream with its mapped project's launch settings.
An expired wait never starts a second process. All three use the real Claude
binary and the session's own `CLAUDE_CONFIG_DIR`; a profile wrapper cannot
reroute the conversation into another account. The feed becomes writable only
after adoption produces an ordinary panel stream session.

## Sessions on the stream

A session is kept one of two ways, chosen by the launch parameters of its
project. In **tmux** it is a terminal: text goes in as keystrokes, and a
question or a permission is read off the screen and answered with keys. On
the **stream** it is `claude -p` with stream-json on both pipes: a message is
a line of JSON, a question and a permission are requests with an id, and an
answer is a reply to that id — nothing is guessed from what a terminal drew.
A `<panel-message>` sent via `OpSend` writes directly to `claude`'s stdin as
a `type: "user"` frame absorbed mid-turn without entering `State.Queue` or
`Summary.Queued`.

The pipes of a stream session need a process that outlives the executor and
the panel, the way the tmux server does for a terminal. That is the
**holder**: the executor's own binary in its holding mode, started by the
launcher in place of `tmux new-session`, in the same transient unit and for
the same reason — a child of the executor's unit could not write its
transcript. It is not a fourth set of rights: it runs as the owner, like the
tmux server, and like the tmux server it holds the whole conversation in
passing, because it is claude's parent.

At the handshake the holder registers `prompt-stamp` for `UserPromptSubmit`
and `checklist-reminder` and `background-reminder` for `Stop`. Each
`hook_callback` runs `aacpanel-exec hook <name> <event>` at the installed path
the holder resolved at startup, with the event payload on stdin and the
environment claude runs with, read from `/proc/<pid>/environ`. The one the
holder started it with is not enough: the wrapper of the contours picks the
account by the directory and execs claude with its own `CLAUDE_CONFIG_DIR`,
and a hook without it reads the limits and the checklist of the first
contour. The start environment stands in only when the process cannot be
read. The path is opened anew for every callback: the holder
keeps its running program, while a replacement of the executor updates hook
logic for sessions already open. The hook's JSON becomes the callback reply;
silence, failure or a timeout becomes an empty object. Callbacks run beside
the reader, so a hook waiting does not stop the stream.

The holder sets `AACP_HOOKS_HELD=1` for claude and adds `AACP_HOOK_PID` for
each hook process. That pid lets the hook check the live process and its
session file even though claude is its sibling. Settings invocations of these
three hooks stay silent when held; the other hooks still run from settings.
`SessionStart` stays there because it fires before the handshake can register
a callback. A holder without callback registration sets no flag, so its
session keeps using settings hooks. The launcher drops inherited hook flags
before starting a new session, so a move into tmux restores settings calls.

What it lets out of that is narrow:

- **Its socket** answers the executor with the state of the session and the
  requests that wait for a person — the input of a tool asking for
  permission, the questions of a question: what the executor of a tmux session
  reads off the screen. It passes on only a closed list of control requests.
  The socket does not live beside the executor's: that directory is mounted
  into the service's container, and a holder's socket there would let the
  service talk to a session past the closed list of actions.
- **Its state file** is what the collector reads to put the session on the
  map: busy or free, the mode, the model, the names of the tools that wait,
  counts. No text of the conversation is in it.
- **The feed** is still read off the transcript by the collector, as for any
  session.

**A `claude -p` is a session of the panel only when a holder keeps it.** The
flags do not say it: an SDK reviewer or a script runs `-p` on the stream too.
A holder's state file names the conversation and the pid of its claude, and
a process that matches none is somebody else's run — seen in the archive, not
on the list of live sessions.

**A session on the stream gets Claude in Chrome where a terminal one would.**
claude turns Chrome on by the account's own setting only when it runs
interactively; on the stream it runs `-p`, where only the `--chrome` flag
turns it on. The launcher reads the setting from the account's `.claude.json`,
where claude itself keeps it, and passes the flag when it is on. The setting
is read at the start: turned on later, it reaches a stream session with its
next start.

**Undelivered stream input survives restarts.** Queued human messages (`OpSend`,
excluding transient `<panel-message>` frames) and peer letters (`OpLetter`) are
written atomically to `<stateDir>/stream-pending/<sid>.json` before writing to
`claude` and never enter the public state file (`Summary`). Items leave that file
when `claude` accepts them (`command_lifecycle started` or `completed`, or an
echoed `user` message), when withdrawn (`cancel_async_message`), or when rejected
from a permission hold (`peer_message_hold`). A held peer letter remains pending
until accepted or rejected. A resumed session reloads its own pending file at
startup; a fresh restart or reboot revival receives the previous conversation id
in `PendingFrom` so the replacement holder adopts the file and replays items in
order after any restart opening message while holding concurrent input until
replay finishes. Permanent `session.close` and `session.kill` remove the pending
file.

**A holder runs the program it was started with until its session ends.** It is
the process claude's pipes belong to, so a new build of the executor reaches it
only through a new start. An operation or a control request the running holder
does not know is refused with what to do: the session was started before the
panel could do this, and a restart, which keeps the conversation, brings it.

**A call the turn waits on goes to the background the way Ctrl+B moves it.**
A shell command or a subagent claude runs in the foreground is a task it can
move: the call answers at once, the turn goes on, and the work runs on as a
background task, which the collector reads off that answer like any other. On
the stream one call is named by the id of its tool_use block, and the holder
follows the calls in the foreground by claude's task events and their answers.
In the console one key moves every call at once, so only all of them are
offered there, and the key is pressed only while claude shows its hint under a
running call: the hint names the key the terminal takes, and the same key into
a free composer is a keystroke into the conversation.

**The stream is claude's control protocol, and part of it is not public.** Any
release may change a request the feed leans on without a word, so
`make stream-contract` runs every such request against the installed claude
and names the one that no longer holds. It also runs after the host's Update
Claude button: the panel does not hold sessions against
the version it last passed on. The check spends tokens on haiku and goes to
the network, which is why it is not part of `make check`. The Go runner in
`cmd/stream-contract` also sends the holder's letter frame: `origin.kind=peer`
and `fromMode` matching the session's permission class. A letter must reach
the model without an error, permission request or hold, in both prompting and
bypass modes. It carries a fact, and a user turn asks for that fact after the
letter has been processed: reading a peer's information does not require
obeying its instructions. The transcript must keep its text as a user message
or a queued command attachment; claude does not persist the input origin. The framing of
a mid-turn letter is printed as information. Parsing and verdict tests use
sanitized protocol samples without starting claude.

**A model, an effort and a permission mode are picked from a list, not
typed.** The list is the session's own where it has one — a session on the
stream gives the models its claude named at the handshake, with the efforts
each takes — and the catalogue of the account where it has not: the aliases a
terminal takes are named after it, and the older models no alias reaches are
taken by id, which the check holds to the shape of one.

**The catalogue of an account is the menu claude gave it.** The panel never
asks Anthropic which models an account has: claude alone talks to Anthropic,
and an account may reach it through an address of its own. At the handshake
the holder writes the menu claude named — each alias or version, the model it
stands for now, its name — into a file of the account under the directory of
the stream, named by a hash of the config directory claude runs on with its
links resolved (the one the wrapper of the contours picked, read from the
process). The next
handshake of the account replaces the file whole, so a model the account no
longer offers leaves the list; two sessions starting at once each rename a
file of their own over it, and the last stands. The collector reads the file
of each contour's account; a contour none of whose sessions has run on the
stream has no catalogue, and the screens of the map offer the aliases alone
and say the list comes with the first session there. A session in tmux gives
no handshake and writes nothing. The menu names no context window: the
windows are the collector's own table by id. A row tapped in the
list is the choice, so the change goes out without a sheet asking again; the
two modes that stop a session asking at all are not in the list, because a tap
on a phone is not how that is decided. A mode on the stream is claude's own
request; a terminal has only a key that cycles the modes on its screen.

**How long a pick holds is chosen where the session can hold it either
way.** On the stream a model or an effort typed as a command holds for the
session. Saved as the default besides, an effort is written by claude itself,
for the model the session runs (max it never saves), and a model by the
executor into the settings file of the contour — rewritten key by key in
claude's own layout, so the change is one line. A terminal saves what is
typed as a command as the default, and holds a pick for the session alone
only through a dialog of its own that the panel does not drive: there the
pick is the default, and the list says so. Ultracode — xhigh with workflows
run for every task — holds for one session wherever it is set. Before it
changes the model or the effort of a conversation it holds cached, a terminal
asks whether the next answer may read the whole history again; the person
has already chosen in the list, so the panel agrees and says the price —
unless a hook is what asks, and then the question is the person's.

**The requests about settings pass only in the shape the panel sends.**
`apply_flag_settings` would merge any settings into a session, its hooks and
permissions among them, so the holder passes it with ultracode alone;
`update_settings` passes with an effort for the settings of the user alone;
and the answer to `get_settings` comes back with what the session runs with
and the merged settings bar the environment, the rules of permissions and the
hooks — whole, it carries the environment of every source, tokens and all.
The hooks listing comes back without the entries as stored, which a host would
edit by and which hold the headers of an http hook.
Claude answers an ultracode it cannot run with success and turns nothing on,
so the holder asks what the session runs with before it says ultracode is on.

**A question aside carries only what the person sends.**
On the stream `/btw` is a request of its own: claude answers it from what the
conversation holds and writes neither the question nor the answer into the
transcript, so the collector has nothing to read it from. It goes to the
executor as a question, not an action — the answer returns to the one who
asked and is not kept in the journal of actions, nor anywhere in the panel.
Claude keeps no side chat either: the page holds it and sends it back with
every question.

**The rules of permissions are not opened from the panel in any form.** Their
screen is driven by keys, awkward even at a terminal; `/permissions` and its
older name are refused as a command and as a message that starts with one, on
either side, and the composer says so before the press.

**A slash command is a message on the stream**, as `claude -p` takes one; the
holder remembers a model and an effort picked that way — the model as it was
picked, since the id claude resolves it to loses the context window. A clear
starts a fresh context in place via `session.reset`: on the stream the holder
runs `OpReset`, in tmux it sends `/clear`, on Codex it opens a new thread on the
same daemon and unloads the old one, and on Gemini ACP it switches to a new ACP
session inside the same holder. A Gemini session in tmux refuses `session.reset`
until moved to the stream or restarted. The first message of the fresh
context — the handoff pointer and the intent the reset puts together — travels
in a `panel-message` tag signed `session reset`, as the reset's cycle signs its
command, reminders and journal entries apart from a context restart, so the
feed draws it as the panel's on every agent; a reset
with nothing to say sends nothing. The `/clear` of a reset is written into the
conversation as one the person typed is, so the feed draws it as a command card
either way.

**A command typed after "!" is claude's to run, not the model's**
(`session.shell`). At a terminal the composer runs it in a shell of the
session with no turn of the model, writes the command and what it printed
into the conversation, and the model answers that. On the stream claude takes
such a command as a line of its own kind and runs it the same way — in the
session's directory, with its environment, beside an answer in progress — but
keeps the output out of the conversation and hands it to its host alone. So
the holder passes the output on to claude as a message in the terminal's
shape once the command ends, cut the way a terminal cuts it for the model, and
the model reads it and answers as it does there. Claude runs the command in a
fresh shell each time: a `cd` does not outlast its line. The feed follows the
command as a card: the page draws it going out and running, and once the
output reaches the transcript the card says how the command ended, shows the
last lines of what it printed and opens the whole. A running command holds off
a switch — closing claude would stop it, and its output would never arrive. A
session in tmux gets the line as typed, since its own composer runs the command.
In a stream session's feed, shell, Python and unlabelled code blocks also offer
a run button through the same path, after the gate shows the exact command for
confirmation.

**A question on the stream is answered with structure, not with keys**, so the
limits a terminal dialog puts on a layout do not hold there: a free answer and
dismissing the question are open whatever the layout, a note can go beside a
pick, and a permission shows the tool's whole input rather than what fits a
screen. A round of several questions goes one question at a time under thin
strips of its steps, a single pick moving on by itself, and ends in a review
of every answer before it is sent. The message field under the form dismisses
the question with the words typed into it, and the form still draws its own way
to dismiss for a person with nothing to type, which does what the field does
before its words go; for a question codex asked without waiting, that way tells
codex the person will answer in the conversation. A note
sent to a terminal session is refused with the answer: its dialog has no field
for one, and an answer that silently lost it would say less than the person did.

**Any question of a round can be skipped, and a whole round is dismissed.** On a
step with no answer the way on reads "Skip ›", the review marks the question
Skipped, and the answer goes with the rest; with nothing answered Send stays
shut and the executor refuses the answer. What the session reads for a skipped
question is its agent's own: claude on the stream gets no entry for it in
`answers`, in a terminal its tab is passed with an arrow or Tab, codex gets an
empty list of answers, Gemini on the stream reads `User Skipped` on the line of
the question, the words agy itself writes for one. A Gemini dialog in a terminal
is the exception: it names Esc as skip, but not whether Esc passes the question
or closes the round, so the panel waits there for every answer, the review says
why, and the executor refuses a skip before it presses a key.

The question's prose uses the feed's Markdown renderer for Claude, Codex and
MCP forms. An inline plan becomes a list only when consecutive `1)` and `2)`
items follow a colon, period or semicolon; code and isolated numbers stay as
written. Permission tool names and the answer review keep their short headings.

**A message waiting in the queue of a stream session can be taken back**
(`session.unqueue`). The panel names each message it sends there, the holder
passes the name on, and taking back is claude's own request to drop a queued
message: the holder forgets it too, or its queue would block a switch for good.
Editing is taking back into the composer. A message read before the press is
not in the queue any more, and the answer says it was delivered. The holder
learns a message is read when claude echoes it back, or — for a slash command
claude runs itself, which is never echoed — when claude reports the command
started. The
transcript writes the same record for a message taken back and one read, so
the holder keeps the fingerprints of the messages taken back — hashes, not
words — in a file that outlives it, and the feed shows those as taken back,
live and in the archive alike.

The feed's queue state travels independently of transcript rows: delivery or
withdrawal can change it without a byte being appended to the transcript.
The holder's summary names pending inputs by UUID, time and fingerprint, with
no words. A queued transcript row carries the fingerprint of its full input,
before truncation. Claude's queue records do not retain the input UUID, so the
screen joins only an exact fingerprint with a unique occurrence after the send;
ambiguous repeats offer no cancellation of a guessed message. This keeps edit
and take back on a row after its local copy gives way and after a page reload.
An input with file paths has the same identity. A truncated row can be taken
back, but cannot be edited from an incomplete copy of its words.

**An answered permission stays in the feed as a card**, drawn like an
answered question. On the stream a permission is a request and a reply, and
the transcript gets the call and its result with nothing of the question
between them. The holder keeps each answer — the call, the tool, allowed once,
allowed for good or refused, none of the words of the call — in a file that
outlives it, and writes it before claude has the answer: the collector parses
a record once, and a result read before its answer would stay without a card
for good. For the same reason the collector reads that file after it has
taken the length of the transcript and parses nothing past that length. The
card stands at the result of the call; what the call was about comes from the
transcript. A permission answered at a terminal leaves no card: claude in tmux
keeps nothing of it.

**A switch moves a live session between tmux and the stream**
(`session.switch`): the executor closes the process in one and resumes the
same conversation in the other, under the same name. The id and the history
stay; the process does not, and what lives only inside it goes with it — a
turn in progress, an open question or permission, messages in the queue,
background tasks, Monitor, wakeups, agents. So a switch happens only between turns and never under an
open request: the executor refuses rather than cut anything off. Background
work is the one loss a person may accept: the sheet names it before the press,
and on the stream, where the holder knows the tasks exactly, the executor
refuses a switch nobody agreed to.

The new process is started with the project's launch parameters and what the
session changed since its start. On the stream that is the model and the
effort picked there, as they were picked, and the permission mode:
always when the start named one, and otherwise only when the holder saw it
change since the handshake — a mode nobody chose is claude's own name for the
default, and carrying it would override the project's choice. From tmux it
is the model and the effort its status line shows, which names the model with
its context window, and the mode claude last wrote into the transcript since
the session started, or the mode it was started with. The transcript is read
for it by the collector: the executor has no access to transcripts. The
opening message of the project is dropped — a resumed conversation would read
it as a new request. A stream session can always go to tmux; a session in tmux goes to
the stream only when its project lives there, because which projects live on
the stream is decided in the map, not by a button in one conversation.

**Where a session lives and what it is watched with are two things.** It
lives in tmux or on the stream, and it is watched with the Feed or the
Terminal. The pair of views only watches; the move is a line of its own,
named by where the session goes — Move to the stream, Move to tmux — and a
window holds a session in tmux. A session on the stream has only its feed:
the terminal of the conversation header is tmux, reached by the move, and
pressing it opens the move rather than making it. A session in tmux is
watched either way — its terminal, or its transcript read as a feed — and the
pair only picks which: the session stays in tmux, where an agent that started
it may be following its pane. The pick is the session's own, kept on the device by the session's
name; a session never picked opens in the terminal on a wide screen and in
the feed on a phone, and a renamed one opens that way again. A session in
tmux whose project lives on the stream moves there from the tools of the
session. A session on the stream has nothing a window on the host could show,
so the window button moves it to tmux and opens the window in one action.
While a terminal outside the panel shows a session in tmux — a window on the
host, an ssh attached to its tmux, or a terminal of its own when it runs
outside tmux — the executor refuses to move it to the stream: the
conversation would end under the eyes of whoever reads it there. The panel's
own view of it, the terminal of the session or the Terminals screen, does not
hold it. While the window on the host is open, the tools do not offer the move
at all.

**A claude typed into a terminal of the panel is a session in tmux.** The
executor looks for the pane of a session on the user's own tmux server and on
the server of the panel's terminals, and every call about the session — what
is typed into it, its screen, its terminal, its window, the move — goes to the
server the pane was found on. Closed or moved, it ends the way a session the
panel started does, and the shell of the terminal stays where it was: the
terminal is the person's, and it closes from the Terminals screen. A tmux
server on a socket of any other name is out of reach: a claude under it is
only read, like one typed into a terminal by hand.

**A session in tmux has started once its claude is past its setup.** claude
writes the file of its session, `sessions/<pid>.json` of its config directory,
once its setup screens are past — the check of the connection is one of them —
and a claude that ends on one of them never writes it. Until the file comes,
or the wait for it runs out, the launcher holds the pane with `remain-on-exit`,
set in the same command that makes the session, before tmux could reap a
process that ends at once. A pane whose claude ended is read, the session is
killed, and the start is refused with the last lines the pane showed; without
the hold the pane would close with its session, take the reason along, and the
start would pass for done. A claude still up when the wait runs out has
started, slow or at a question of its setup for a person to answer, and either
way the window gets its option back. codex in tmux is not held: its start is
told by the file of the environment its pane reads.

**A close takes the tmux session along only when the launcher started it.**
Claude gets its signal and the transcript is waited for; then a session the
launcher started is killed by its exact name, so that a terminal with
`remain-on-exit` does not hang there empty. The launcher's session is known by
the command tmux keeps for its pane for the pane's whole life — the
environment of the launch read from its file, then claude — which nothing a
person starts by hand carries. Claude typed into a shell, in a tmux session of
the person's own or in a terminal of the panel, loses only itself, and the
shell stays. The exact name is the point: a session that already ended with its
claude, looked for by the start of its name, is a neighbour named after it.

**Remote Control is a second way in, past the panel.** It is claude's bridge
to claude.ai: while it is up, the session is reached from the Claude app and
the web under the account it runs in. Where the launch parameters ask for it,
a session in tmux gets it as a flag of the start, and a stream session from its
holder, which asks claude for it as a control request right after the handshake
and before the project's opening message. From the panel it is switched with
`session.remote`: on the stream that is the same request, and its answer is the
proof; in tmux it is `/remote-control` typed into the terminal, the dialog
that disconnects is walked by reading the screen after every key, and the
switch is known to have landed when claude writes the id of the bridge into the
file of the session or takes it out. What the bridge lets in is decided by
claude.ai, not by the panel's door: whoever holds the account reaches the
session, which is why it is off unless the map turns it on.

**A stream session is reached from the host when the panel is down.** A tmux
session is reached with `tmux attach` whatever happens to the panel; a stream
session has only its holder's pipes, and the panel is the way to them.
`aacpanel-exec -sessions` lists the live sessions with how each is kept, and
`aacpanel-exec -console <name>` asks the running executor to move one to
tmux, after which `tmux attach -t <name>` reaches it. The session is started
in tmux from what the holder keeps it was started with — the project, its
launch parameters and its contour, so it runs under the same account; a holder
that does not keep it is refused rather than guessed around, since a project
found by its directory carries no contour. The executor outlives the service's
container, and a restart of the executor leaves the holders alive. A holder
that ends ends its session: the conversation stays on the disk and resumes in
a terminal.

### Codex sessions

A codex conversation is a thread of the app-server daemon of its codex home
(`AACP_CODEX_HOMES`, `~/.codex` by default), which serves every client of that
home — the terminal client of codex, an editor, the panel. The daemon plays
the holder's part: it outlives its clients and keeps the turn and the requests
that wait for a person. The executor keeps one connection per home, WebSocket
over the daemon's control socket, and dials again ten seconds after the socket
appears or the connection drops — at once when an action waits for it.

**The home of a codex account runs a daemon of its own.** Each account of a
working contour has its sign-in and the daemon's control socket in its home,
and two daemons on one socket would take each other's clients, so the homes
of the accounts are homes like the listed ones (`CodexHomes`, see Collection).
The executor links every home it finds as it starts, so it takes back the
threads a daemon of an account holds, and links the home of an account made
later when a thread first starts on it; it starts no daemon as it comes up,
only when a thread needs one. What a link keeps on the disk — the marks of the
threads it holds, the messages queued for them, the limits and the release its
daemon told — goes by the home's name, its contour and its account after it
(`work/one`): a daemon takes back only its own threads after a restart, since
two daemons on one thread would write one rollout. The accounts of a contour
share the rollouts and the database through `shared/`, so a thread begun on
one account goes on in the daemon of another.

**Run on a code block uses the thread's shell through `thread/shellCommand`.**
The existing `session.shell` gate confirms the exact command before the daemon
runs it with full host access, independently of the model's sandbox. Shell
syntax reaches the daemon unchanged. The page shows the command starting and
running until the rollout supplies its completed `CommandExecution` item with
`source: user_shell`, aggregated output and exit code. These become the same
shell card and composer bar as Claude's; commands with any other source remain
model tool calls. The daemon keeps the command and its output in the thread;
an idle thread runs no model turn to answer it. A thread served in tmux uses
the same daemon path.

**A session can open a Codex helper through `session_open`, send its task with
`send_to_session`, receive a report after each turn, continue by letter and
close the child by name with `session_close`.** The helper is held in the
contour's daemon and takes a letter as soon as the open returns. It starts
without the map's opening message; the task arrives in an envelope naming the
opening session as its parent. Model and effort inherit the map unless the
call overrides them. Helpers start and restart out of plan mode regardless of the map's
`codexPermissionMode`, with `approvalPolicy: on-request` and
`approvalsReviewer: auto_review`, taken from the Auto preset. The sandbox
is the person's where they set one, and the panel's preset fills only what
nothing says: the call's `sandbox`, else the sandbox of the effective
`codexPermissionMode` (resolved across contour, group and project, the held
`danger-full-access` included), else the `sandbox_mode` that
`config/read` of the home gives the helper's directory, else `workspace-write`.
The thread starts with that sandbox by name, so its mark carries it through a
recovery, and a restart keeps the sandbox the replaced thread ran with.
Read-only and full-access helpers get no workspace overrides. A workspace
helper's network is config.toml's when it has a `sandbox_workspace_write`
table: codex answers such a table with every key filled in, so a table without
`network_access` reads as network off, which is how codex runs an ordinary
session under it; with no table the preset turns the network on. The override
of writable roots replaces codex's list rather than adding to it, so it carries
config.toml's roots, the caller's explicit ones, both the common git directory
and the checkout's own gitdir, and existing Go build and module caches, without
duplicates. The executor uses cache environment values or Go's standard cache
directories, so this needs no Go program in its PATH. TMPDIR is writable through
the daemon's environment and is not added as another root. A `config/read`
that fails leaves the preset in force and is named among the warnings of the
open or the restart. These choices affect the helper and leave the map intact;
ordinary sessions keep the map's policy. An ordinary session given Codex
options by the call passes on only the call's or the map's sandbox, and
config.toml decides where neither names one. When that sandbox is
`workspace-write`, the session takes the same network rule, and its roots
override carries config.toml's roots and the explicit ones, without
duplicates.

A held helper survives a daemon restart or an executor absent past the daemon's
unload timeout. Its mark retains the launch parameters, without messages or
credentials, so `thread/resume` restores the same model, effort, sandbox, roots,
approval reviewer and panel tools. The conversation, session name, parent and
opener stay, and queued messages wait through recovery; recovery itself sends
no message. Explicitly closed threads lose their marks and stay closed. A
thread that cannot be loaded is released after three failed attempts, with its
mark and queue removed and the reason in the executor's log. A lost connection
does not spend an attempt. Empty marks carry no launch overrides and resume
with the daemon's settings.

Automatic approval reviews are not requests for the owner. The link reads the
review lifecycle and correlates it with server requests by thread, turn and
item or callback. A matching request stays off the owner's pending list and
out of the collector's waiting state while the guardian reviews or has decided
it, including when the daemon's approval flag lags behind. Strict review alone
creates no prompt: it allows a matching actual server request to reach the
owner. Managed human-command requests, questions and requests outside an
automatic review keep the ordinary card, notification and answer path.

**Roles and session messages use the Codex home's directory, the thread's
repository and its panel session name.** `session.role` and the thread-bound
`role` tool keep the same role that `session_open(role=…)` gives a new thread;
the collector carries it to the prompt stamp, which tells the main conversation
once and again after a change or compaction. `session.intent` keeps the first
message and the message after a restart in the same place as Claude's overrides.
A restart changes the panel name to the new thread ID's tail, so the role and
both messages move from the old name to the replacement's name.

**`session_restart` replaces a Codex thread in the same place in the session
tree.** The replacement starts with an empty conversation in the old thread's
directory, including a worktree, on the same home's daemon and held by the
panel. Its parent is the old thread's parent, so a top-level thread stays at
the top. Its opening record keeps the same report recipient, and it goes by
the name the panel gave the old thread. Live Codex and Claude children move
under the replacement, and opening records belonging to the old conversation
pass to the new one. A Claude child is known by the opening record of its
process or a parent stood later, since the executor's sandbox does not let it
read the environment the child was given its parent in. A child that cannot
be moved is named in the action's detail.

The model, effort and sandbox come from the live link where it knows them,
otherwise from the project's launch on the map. Approvals and workspace
configuration follow the rules of `session_open`, and the panel's tools are
installed at the new start. The link does not retain the writable roots a
start was given: a replacement that can write has config.toml's roots, those
supplied with the launch and the panel's own, and the action reports that
roots given only to the replaced thread's start are not carried over. Its
first message is the restart's `intent`, otherwise the saved session message
after a restart, then the map's `restartIntent`; `clean` suppresses them all.
It goes in a `panel-message` tag signed as claude's first message after a
restart is. Without a message it waits. A thread running in tmux must be restarted from
the Codex terminal.

The restart dialog offers a clean replacement with no first message, a reload
of the same thread with its conversation intact, and preparation followed by a
replacement. Preparation uses the same persisted `session_restarts` cycle and
`session_ready` acknowledgment as the context cap. It waits for the saving
turn and background work to finish; the reminder and forced deadline apply
too. The replacement takes the readiness intent or the session's restart
message, falling back to the map's. The `session_restart` tool without options
still replaces its caller after the calling turn.

A reload (`resume`) archives, unarchives and resumes the same thread. Archive
unloads it even while subscribed, ending the running turn and background
terminals; no daemon process is restarted. The held launch overrides and
current settings are restored, and the directory, parent, report recipient
and thread ID stay. Without an explicit intent, a thread whose reload interrupted an
`inProgress` turn that was not waiting on approval or user input receives a
`<panel-message from="session restart">` continuation naming the interruption time
and active checklist step; an idle or waiting reload starts no turn. A thread not yet
written to disk cannot be reloaded.

The old thread stays open until the replacement starts and accepts its first
message. Failure leaves it and its children alone and releases an incomplete
replacement. Once the new thread is ready, the old one is marked to close
after its current turn: the calling model receives the tool's answer and ends
the turn. The mark survives an executor restart. The poll checks the turn
itself before unsubscribing, since an idle status can lag behind a turn's
start, and sends no queued messages into a thread marked to close. A forced
context restart or a clean restart from the screen instead interrupts and
closes the old thread after the replacement is ready. The price is a new thread ID and lost
conversation context; without force both threads can run until the old turn
ends, and a turn that never ends holds the close. The old rollout
remains available through `codex resume`.

The opening record is separate from the visual parent and names the parent's
conversation as well as its session. Manual grouping grants no reports or
closing rights, and another conversation under the same name inherits none.
A parent restarted anew runs a new conversation that the panel itself names
at the start, and its records move to that conversation; a restart that goes
on keeps the conversation and the records as they are. A tmux parent names no
conversation at its start, and its records stay with the previous one.
Restarting a Claude child carries its own opening record to the replacement
process, so its original parent can still close it, answer it and receive its reports.

The same `PassOwners` result travels in the restart reply. Both the manual
restart and the context cycle pass the panel's pause records to that UUID and
name while holding the pause lock. Opener and visual parent move independently;
deadlines and sleep state remain intact. Sleeping children require a census
newer than the handover before waking, while awake pauses keep their turn
barrier. Every handover leaves its pair of conversations in `session_switches`
with what made it, in the transaction that moves the acts; the feed reads the
pair, and the census takes one it finds for a switch already handled. A switch
the census heals has no reason until the action's own reply adds it. Claude and
Gemini in tmux name no conversation at a fresh start, so their restart leaves no
pair. A transfer already completed on the host remains in a failed reply when a
later restart step fails. A database failure is reported as an action failure
even though the replacement process can already be running.

The record survives an executor restart; resuming a closed thread from the
archive clears it. `turn/completed` queues one delivery attempt per thread and
turn in the connected executor, including failure and interruption. A separate
worker reads the last agent message with `thread/items/list`: it cannot call
back into the daemon from the connection's reader. The parent receives it
through the stream holder's peer `OpLetter` or a Codex `Link.Send`. A live tmux or
closed parent receives none; a sleeping parent is woken through the panel's
`session.letter` action. The report binds its helper and parent conversations,
and the executor checks the persistent opening record before delivery. A
restored tmux parent uses its native message socket. Delivery failures are
logged; this channel has no persistent report queue or replay of completions
missed while disconnected.
Reports over 32 KiB are saved whole in an owner-readable file under the
executor's state directory and the letter names its path; files remain there
for the parent to read. Claude children have no automatic turn reports.

**A codex home pairs with one claude contour by its name.** A home is named
the way a claude config directory is: `~/.codex` is the personal one, any other
its directory's name without the leading dot. It pairs with the contour whose
account bears that name — the registry's name, or the config directory's:
`~/.claude-work` is `claude-work` — and, failing that, with the contour the
installer puts on the map under that name: `work` for the same directory.
Either way the home stands under the account's name, in the executor and the
collector alike, so New of the contour, the archive, the runs of `codex exec`
and the letters of its threads find the same home. A contour pairs with one
home: the home named after the account wins over the one named after the map,
and of two of one name the first listed in `AACP_CODEX_HOMES`; a home left over
stands as a contour of its own name, paired with no account, and so does a home
named after neither. The host does not read the map, so a contour renamed there
after the install pairs only by its account's name.

The prompt stamp takes a Codex thread's limits from the row — a contour's, or
an account's of a working contour — whose Codex home matches the session row,
and names only the windows that account reports.
The installed hook command carries `AACP_HOOK_CODEX_HOME` for a thread not yet
in the snapshot. Codex Stop hooks run `turn` (checking prose questions with
`gpt-6-luna` low), `checklist-reminder` (sending the thread's checklist and
condensed rollout log; `CodexChecklistEnabled` stays off, so work holds the stop
directly), and `background-reminder` (tracking the presence of
terminals across stops, since the snapshot holds their count, not their
identities or ages). All use a blocking reason and leave the answering round
alone through `stop_hook_active`.

- **Thread summaries are polled.** Every two seconds the executor lists
  the loaded threads and reads each one, and writes a state file per thread in
  the holders' directory: the claude holder's summary plus `agent: "codex"`,
  the directory, the contour, the home and the rollout. A thread that is
  unloaded loses its file; a subagent's thread is part of its parent's turn and
  gets none, and so does the thread a review runs in. The panel names a thread
  by the tail of its id, `codex-<8 hex>`, and keeps that name whatever the
  thread is called: actions find the session by it or its panel-given title;
  new daemon threads and archive resumes take a free title across live Claude,
  Codex and tmux sessions. The screen reads the thread by the name the panel gave
  it at launch or on a rename, for as long as codex calls the thread by it, and by the
  session of its project otherwise, as a claude session there reads; a thread
  no project holds reads by `codex-<8 hex>`. A push of the thread is titled
  by the same name, and its tap opens the session by `codex-<8 hex>`. A name codex gave the thread is
  not shown: its terminal titles a thread after the first request, and the
  protocol tells that title from a person's name in no way, so a name given in
  codex's terminal is not shown either. The name the panel gave is kept per
  thread in `~/.local/state/aacpanel-stream/named/` (`$XDG_STATE_HOME` moves
  it) for the executor started after a restart.
- **What `thread/read` does not say is read beside it**: the goal of the
  thread and how many background terminals run. Both are asked when the thread
  runs, has changed since the last read or has terminals running, and every
  thirty seconds otherwise; the daemon also tells the goal to the clients of the
  thread. The terminals are an experimental part of the protocol: a daemon that
  does not know them is not asked again on that connection, and the row says
  nothing of them; a new connection asks again, for the daemon may have updated
  itself.
- **A thread codex runs in a terminal of the panel lives in tmux.** The executor
  reads the panes of the user's tmux at every poll and finds the one the
  launcher started codex in on the thread by the command tmux keeps for it, the
  way a close finds it; the row of such a thread in the snapshot says `tmux`
  and names the tmux session, and a thread the daemon alone holds says
  `stream`, since it is reached through the panel as a session on the stream
  is. The mark the screen puts on the session goes by the daemon instead:
  `daemon` for every thread a daemon serves, in tmux or not — the panel
  reaches either only through the daemon and offers it no terminal to watch,
  no window and no move — and `outside` for a codex no daemon serves. The
  desktop's list of sessions alone reads the snapshot's word and marks a
  thread in tmux `tmux`, as it marks a claude session there.
- **A codex no daemon serves is found by its process.** The collector, which
  can read the environment of the user's processes where the executor cannot,
  looks for processes named `codex` and passes by the daemon, its clients
  started with `--remote` and every thread an executor follows. The home is the
  one `CODEX_HOME` names, `~/.codex` without it, and the contour is that
  home's, never the program's: one program serves every home. The thread is the
  one whose writer lock the process holds — the eldest, when it writes the
  threads of its subagents too — and the head of its rollout says whether it is
  a run of `codex exec`. A run is an agent of the claude session that started
  it: the first live session up the chain of parents, none when a codex is met
  first — a daemon hands the environment of the claude it was started from to
  every command of its threads — and the session in `CLAUDE_CODE_SESSION_ID`
  when the chain reaches the top with neither. It stands among the session's
  agents with `agent: "codex"` and the thread as its id, is counted at work
  while its process lives, has no stop, and its feed is the rollout of the
  thread; it is named by `CODEX_AGENT_ROLE`, never by what it was asked. Codex
  as an MCP server of a claude session (`codex mcp-server`) is a run of that
  session for every thread it writes, one per call of its tool, the threads
  of their subagents aside: the server lives as long as the session and keeps
  each thread for a call that goes on with it, so a thread is at work while a
  turn of it runs and idle otherwise. Any other such codex — a run no live
  session started, codex in a terminal with its server of threads built in —
  is a session of its own, outside and only read, as a claude typed into a
  terminal is; the service refuses an action aimed at it. It reads by the name
  the panel gave the thread for as long as the state database of its home
  says codex calls the thread by it, as a thread of a daemon does. The model
  of a run or a thread is the one its last turn named: a turn names it once,
  at its start, and a long one writes megabytes after it, so the record is
  looked for before the tail the fill is read from, reading on from where the
  last look stopped.
- **A run of `codex exec` that is over is found by the call that started it.**
  Its process is gone, and claude's transcript has no word of its thread: the
  reader of a session's state keeps every call of the shell whose command
  names codex — when it went out and came back, the directory, the description,
  whether it went to the background and the paths the command names, never the
  command — and looks for the threads of `source = 'exec'` in the state
  database of the codex home paired with the session's contour, or of
  `~/.codex`, where codex writes when no home is named, for a contour with none
  of its own. A thread is a call's when it was made in the call's directory or
  below it, or in one the command names (a task's directory under
  `.agents/tasks/` counts as the project's), within a minute after the call —
  or, failing every call of that minute, while the call was still out: a
  script that runs codex several times in turn. A call is out until its
  result comes, and one sent to the background until its task ends, not with
  the answer that it went there; one that never came back is out while the
  session lives, and no longer than its last word once it is over. Of several
  calls that may have started a thread, one still out when the thread was made
  wins over one that was back, and of those the earliest not taken yet: calls
  sent off one after another make their threads in that order. A call that
  resumes a thread makes none and takes none. The run stands among the agents
  as `done`, between the start and the last write of its thread, named by the
  call's description, else by its role, never by the first message the
  database keeps; while its process lives the live record wins. The same
  reading serves a live session and a past conversation of the archive, since
  both are read by the state reader. The price: runs started in the same
  second by calls sent off together may swap their names, and a call that
  stays out for hours — a watch on codex's log in the background — can take a
  thread no call of its minute claims.
- **A subscription lasts only while it is needed.** The daemon unloads a thread
  a while after its last client leaves, and a panel subscribed for good would
  keep every thread it ever saw loaded. So the executor subscribes while the
  thread waits on an approval or a question — the daemon sends the waiting
  request again to a new client — while a turn the panel started runs, or while messages of the
  panel's queue wait for it, and leaves once the thread is free and nothing
  waits. A thread the panel started in the daemon is
  the exception: the panel is its only client and holds it until it closes it.
  Each such thread is marked in the holders' directory, so an executor started
  again joins it even after the daemon lets it go, using the launch parameters
  retained in its mark. A thread that fails to resume after three attempts is
  released and logged; threads the panel does not hold are not brought back.
- **The executor stays blind to the conversation.** The notifications that
  carry it are turned off at the handshake, the state file holds no text of it
  — not the preview of the thread — and the only words it keeps are those a
  person decides on or gives: the command of an approval, the change to files,
  which the request names and the item of the turn holds, the question or the
  form a thread waits on, the name and the goal of a thread, and the messages
  that wait in the panel's queue. It reads the notifications that carry no
  more: the status of a thread, its settings, its name and goal, how full its
  context is and the limits of the account.
- **An approval is answered with the daemon's own decisions.** The options are
  the decisions the request offers, in its order, and the pick goes back as it
  came; the first answer of any client wins, and the others are told the
  request is gone — an answer in codex's own terminal closes the request on the
  phone.
- **Codex waits for a person on three more requests, and each is answered the
  way the screen already answers claude.** A grant of permissions the sandbox
  does not give is the permission sheet: for the turn, for the session, or
  none, the grant sending back what the request asked for. A question of plan
  mode is a question of claude's: the executor keeps it in the state file of
  the thread in the shape the collector keeps claude's, named by the item of
  the call that asks it — the id the rollout names the call by, so the card of
  the answered question closes it — and the feed offers it with the state of
  the conversation, which goes with every answer, a question or none, for a
  question answered leaves the screen only when a state without it comes.
  `session.answer` sends the labels picked,
  the person's own words, and a note beside a pick as codex's own clients mark
  one; putting it away answers every question with the note that the person
  will answer in the conversation. What an MCP server asks through codex is a
  question a field when it is a form — the answer is a value of the kind each
  field is of, a required field left empty stops it, and putting it away
  declines it — and the permission sheet otherwise: a page to open, a link
  under the request where its address is on the web's own schemes, accepted
  with no content, a yes or a no, or what the panel can only refuse — a check
  of the person only codex can make, a form of more fields or values than the
  sheet of a question shows, for one left out could be required, and a request
  in a mode the panel does not know. The question of plan mode is an experimental part of the protocol.
- **New of a project whose agent is codex, or with Codex picked on its sheet,
  starts a thread in the daemon of the project's contour**, the home paired
  with the contour; a contour without one is refused with that reason. The
  panel starts the thread with `thread/start` in the project's directory,
  with the model, the effort and the permissions of the map where it chose them
  (entering plan collaboration mode via `thread/settings/update` when
  `codexPermissionMode` is `plan`), and the panel's MCP server beside the
  servers of the home unless `panelTools` is off — the `config.toml` of the
  home decides the rest — and New answers with the session's name, `codex-<8 hex>`,
  so the screen opens it as it opens a claude session. Where it lives is the
  map's `codexTransport`:
  - *In the daemon* (the default) the panel is the thread's client and sends
    the first message of the project as its first turn.
  - *In tmux* codex resumes the thread in a tmux session under the project's
    session name, started through the launcher as claude is: `codex resume
    <id> -C <directory>` with the home in `CODEX_HOME` and the first message as
    its prompt. The thread is named after the project's session at its start:
    the daemon writes a thread to the disk at its first turn or its naming,
    and codex resumes only a thread written there. The choices of the map are
    not passed again as flags: the thread has them from its start, the effort
    among them, and codex given a configuration override — the only way a
    terminal takes an effort — refuses a thread the daemon holds loaded. The
    id in the command tmux keeps for the pane is how a close finds the
    session.
- **The panel starts the daemon where none runs.** A home whose control socket
  takes no connection gets `codex app-server daemon start` with the home in
  `CODEX_HOME`, in a transient unit of its own and in the project's directory:
  started from the executor the daemon would live in the executor's unit and
  its sandbox, and from a session in that session's unit, going down with
  whichever stops first. The file of the socket says nothing: a daemon that
  went down with its host leaves it behind wherever the restart does not clear
  `/tmp`, and codex starts the new daemon on the same path, so the panel only
  dials it and leaves the file to codex. The executor waits for the socket in
  that home to take a connection; a daemon that puts up none there is named —
  most often a program that chose the home by itself. The program is `AACP_CODEX`, or
  the standalone `~/.codex/packages/standalone/current/bin/codex` when present,
  or `codex` from the executor's `PATH`. An update waits for running turns
  before restarting their daemon.
  New and restarted daemons get `TMPDIR` explicitly from their unit: one
  `codex-tmp` directory in the user's cache, shared by all Codex homes and
  created with mode `0700`. Codex puts its sandbox's protected directories in
  writable roots, including `TMPDIR`, so inheriting the user manager's shared
  temporary root would leave them among other sessions' files. If the cache
  cannot be found or the directory created, the daemon keeps the inherited
  environment and still starts.
- **The panel owns updates of the standalone Codex installation.** The host's
  Machine page shows only the enabled agents (`AACP_AGENTS`): Claude and Codex
  with their installed versions and updates (`codex.update` and
  `claude.update`), and Gemini (`agy`) with its read-only installed version
  (without an update action). Fixed host actions go through the confirmation
  gate and executor audit. `aacpanel-codex-update.timer` asks the same executor every
  six hours; its installed file at
  `~/.config/systemd/user/aacpanel-codex-update.timer` is the ownership marker
  other host updaters check before doing anything. Uninstall removes it.
  The updater keeps the shared `~/.codex/packages/standalone/current` link:
  contour wrappers and the panel use one installation. It downloads the native
  installer and pins the release from its release channel, clears `CODEX_HOME`,
  and sends its shim to `packages/standalone/bin` with that directory in PATH,
  leaving the user's command wrapper and shell profile alone. It holds the
  lock file `.atlas-update.lock` in the package root for the handover, so it
  and another updater of the same installation that takes that lock never
  switch the link at once — the timer file alone does not stop an updater that
  started before it was installed; a lock already held refuses the panel's
  update. Each package root keeps its current
  release and the previous selection for rollback. The accounts of a working
  contour share one package root through `shared/`: it is installed once a run,
  by its real path, and the daemon of every account restarts on it; a restart
  pending is said by the home's name, contour and account, since a contour holds
  several daemons. Older releases are removed after every daemon of the root
  restarted; a pending restart keeps its packages intact. The hooks are checked
  in the homes the host lists, where the installer wires them.
  The installed binary runs the same protocol checker as `cmd/codex-contract`.
  A failed protocol check restores the previous link and leaves daemons alone.
  A compatible release is also installed in each contour's native
  `packages/app-server-daemon` root: daemon lifecycle commands use that selection
  regardless of the CLI that invokes them. Explicit release selection pins these
  packages and disables their latest-channel updater. This costs a package per
  home and its download. The panel restarts each idle daemon in its own transient
  unit, waits for its new version at the handshake, and checks its panel hooks.
  A home whose control socket takes no connection has no daemon to restart: the report names
  it as not running, its next start takes the selected package, and its hooks
  are checked with a private stdio app-server that exits after the check.
  The link's existing poll supplies the status of every loaded thread, including
  children. A running turn or unknown activity defers the restart; the host page
  names the pending contour and the next timer or button run tries again.
  Starting a panel turn is serialized with the idle check and restart command.
  The collector carries the versions and verdict to the host screen and the
  existing Codex attention mechanism. A failed restart or download remains
  separate from the protocol verdict. Downloads can take up to fifteen minutes;
  session actions keep their shorter timeout.
  Claude retains its own updater, which runs only in interactive terminal
  sessions; stream sessions never mount it. For native installations, the
  executor checks `https://downloads.claude.ai/claude-code-releases/latest` or
  `stable` (from `autoUpdatesChannel` in `~/.claude/settings.json`) with a
  15-second timeout, a 1-hour cache, a 5-minute retry after errors and no
  account credentials.

  The host's Agents card shows installed and newer versions, stays quiet when
  current or ahead of `stable`, reports an unreachable channel without turning
  red, notes non-native builds without polling or enabling `claude.update`, and
  shows whether daily scheduled updates are enabled. `aacpanel-claude-update.timer`
  is installed by default and asks the executor once a day, which exits quietly
  unless `AACP_CLAUDE_AUTOUPDATE=1` is set in `host.env`. Both the timer and the
  button run `~/.local/bin/claude update`, never a contour wrapper from PATH,
  then run the `make stream-contract` runner in a separate transient unit so the
  executor's transcript restriction holds. Scheduled runs check the channel
  first and skip current or previously rejected versions without spending
  tokens. When the feed check fails, the launcher symlink rolls back atomically
  if the previous binary still exists; a failed contract records the version as
  rejected so the timer skips it while the button retries it, whereas a check
  that could not run (launch, network, login or limit error) is not rejected and
  retries on the next run. Running sessions keep their loaded binary and need
  no restart. The confirmation names the cost: a temporary Haiku session on the
  default account. The host page keeps the verdict; updates outside the panel do
  not start this probe.
- **The protocol is held to a contract across Codex releases.** A
  release may drop a field the panel decodes, rename a status or require a new
  param without a word, and the panel would meet it as a zero or a refusal.
  `make codex-contract` has the installed codex write the schema of its
  protocol — no thread, no tokens — and walks it along
  `internal/codex/contract/uses.txt`, every method, field and value the panel
  reads or sends, against the reference of the release last passed, kept in
  the tree cut to those places. What the panel uses that is gone or changed is
  red with its name; a new kind of item, a new status, a notification nobody
  turned off is a warning. It is not in `make check`, for codex is not on every
  machine; the comparison itself is, over fixtures made of the reference. The
  rollout the feed reads, the state database of a home, the `_meta` codex adds
  to an MCP server's request and the words of a refusal are no part of the
  schema, and the check does not see them change.
  The ordinary run also asks codex in `CODEX_HOME` (`~/.codex` by default)
  for `hooks/list`, using the installer's check of the question relay and
  installed optional hooks. With no daemon taking a connection on its socket, it starts the same program
  used for schema generation as a private stdio app-server for this call.
  Missing, untrusted or disabled hooks are red: a changed trust formula must not silently stop delivery. A saved
  `-schema` directory checks only the protocol and reports trust as unchecked.
- **A daemon that moved past the reference is said once a release.** The
  daemon names the release it runs in the user agent of its answer to the
  handshake, and a daemon that updated itself comes back on a new connection,
  so the executor learns the release without a process of its own. It writes
  it at every handshake by contour in
  `~/.local/state/aacpanel-stream/codex-release/` (`$XDG_STATE_HOME` moves
  it), beside the release of the reference it was built with; the collector
  puts both in the snapshot. An update verdict is shown once per release and
  verdict; without a verdict for that release, the service pushes when they differ: codex
  moved to one release, the protocol was checked against another, run
  `make codex-contract`. The reason is held while the daemon runs that
  release, so it is said once — not at every look, not after the service
  starts again, which keeps what it told, and not after the executor or the
  machine does, which the file outlives; a release further on is said once
  more, and a daemon brought level is forgotten without a word. The reference
  travels in the executor's binary: a reference written again counts once the
  executor is rebuilt from it.
- **A close lets the thread go.** The turn that runs is interrupted, the panel
  stops holding the thread and leaves it, and the tmux session whose pane the
  launcher started with codex resuming that thread is killed by its exact
  name. The thread is not archived in codex: the daemon unloads it once no
  client is left, its rollout stays, and it leaves the list of sessions —
  unless another client starts a turn in it — for the archive of its contour,
  where Resume brings it back. **A restart starts a fresh thread** in the same
  directory and place in the tree, as described above; Codex in tmux must be
  restarted from its terminal.
- **A thread that is over stands in the archive, and Resume joins it again.**
  The collector reads the threads of every codex home off its state database
  and from no rollout — the rollouts of a busy home run to gigabytes, nearly
  all of them runs of `codex exec` — and puts them among the conversations of
  claude of the contour the home pairs with, by the time of their last
  change. Only the conversations of a person stand there: a thread started in
  codex's terminal or by a client of the daemon, the panel among them. A run
  of `codex exec` stands among the agents of the claude session that started
  it, a subagent's thread is part of its parent's turn, a thread a person
  archived in codex leaves the panel's archive as a deleted claude transcript
  does, and a thread on the list of sessions is left out of it. The row keeps
  no words of the conversation: it reads by the name the panel gave the thread
  while codex still calls it by it and by its directory otherwise, and says
  the model, the effort, when it ran and the tokens it spent; it opens the
  feed of the rollout. Resume (`session.resume` with `agent: codex`, the
  thread and the contour of its home) takes no project — the daemon knows
  where the thread ran — and the panel joins the thread in the daemon of that
  contour with `thread/resume` and holds it as a thread it started: it is a
  live session again, `codex-<8 hex>`, and nothing runs until it is written
  to. A home whose daemon is down — every one after a host reboot — gets it
  started as an open starts it, so the thread goes on; a subagent's thread is
  refused as a part of its parent's turn.
- **Only what the protocol does is done.** A message starts a turn on a free
  thread, and so does a letter of another session, in its envelope; a stop interrupts the turn — the inner turn of a review, which the
  daemon names when it refuses the root one — Esc declines what waits, a file
  goes where a claude session gets it — a picture into the turn as a file codex
  reads itself, any other file as its path — and a secret the thread asked for
  is saved where a claude session's is and its path goes as a message. The commands of codex's own
  terminal go as `session.command`, each saying what it does in a field of its
  own rather than in words to parse: `compact`, a turn that summarises the
  conversation; `review` of the uncommitted changes, of the work against a
  branch, of one commit or of what the person describes, a turn of its own and
  so refused while one runs; `goal`, set with its budget, paused, resumed or
  cleared — an active goal starts a turn at once and the next ones after it, and
  pausing does not stop the turn that runs; and `stop`, every background
  terminal of the thread. `session.rename` names the thread — any words on one
  line, since the name is a title and not the key the session is found by —
  `task.stop` stops
  one background terminal by the id codex gives it, and `agent.stop` an agent
  of the thread by the id of its own thread: the turn the agent runs there is
  interrupted, the agent waits for a task more, and the thread that started
  it is told nothing — a thread the session did not start is refused. The
  models, the MCP servers
  and the skills of a codex session are codex's own lists, answered in the
  shapes of claude's — the models of the daemon of the session's contour, which
  lists the catalogue of its own release, with no catalogue of claude's account
  beside them; `/api/codex/models` takes the contour too. A working contour with
  no codex home the host lists is asked through the daemon of the account of
  codex it is bound to — the service names it, the host does not read the map —
  else of the first of its accounts that answers; the collector gives such a
  contour the home of its first account of codex as its `codexHome`, so New
  offers codex in a project of it an account of codex is bound to — a row of its own where no claude contour bears its
  name, as for a codex home the host lists that no claude contour pairs
  with. The MCP servers
  are asked of the thread one by one, which starts none of them: a list of
  them all has codex start every stdio server anew to discover it — a process
  on the host, or a container, at every opening of the screen — while a list
  of one by name answers from the thread's own connection. The names come
  from what codex says without starting anything: the servers of config.toml
  as the thread's directory sees it, those of every plugin installed and
  enabled, and the panel's own server, which a thread has from its start.
  The price is that a server edited since the thread started reads as the
  thread runs it; the check against config on the screen is the discovery,
  asked for, and tells it. Every other action over a codex session is refused by name: none of the
  claude ways — keys, signals, a holder's socket — reaches it.
- **A reconnect starts every MCP server of a thread anew** (`session.mcp`
  with `reconnect`), the way an update of the panel reaches a thread that
  runs. Codex starts the servers of a thread once, when the daemon loads it; a
  reload of its configuration restarts only a server whose configuration
  changed, and an update of the executor leaves the path of its program as it
  was. So the panel takes the thread out of the daemon and back in: it
  archives the thread, which unloads it at once whoever else follows it,
  takes it out of the archive and resumes it with its own server beside the
  servers of the home, as at the start. A client that follows the thread hears
  the archive from the daemon within milliseconds; one that only lists
  threads, the picker of codex's terminal among them, sees it go and come back
  on its next refresh of the list, a moment the panel cannot shorten. Every
  server of the thread starts again, not the named one alone. The conversation, the name and the goal
  are on the disk and stay; the permissions the thread started with are not,
  and the settings a resume read just before go back with
  `thread/settings/update` — a daemon that refuses it leaves the thread on
  what config.toml says, and the answer says so. What the unload would cut
  or cross is refused rather than risked: a turn that runs, which the archive
  interrupts, background terminals, which it ends, agents at work and a goal
  codex works towards on its own, whose work goes on in the thread, and a
  thread not on the disk yet, which no resume brings back. So is a thread the
  panel does not hold: another client keeps it, codex's terminal or an app,
  and the archive would take it out from under that client. A server is
  switched on and off in codex's config.toml, and the panel refuses that. The
  price: a turn another client starts in the moment between the look and the
  archive is interrupted, and a client of the thread the panel does not know
  of — codex resumed in a terminal on a thread the panel started — sees the
  thread archived and back, and stays its client.
- **A message goes into the turn that runs**, as claude takes a message
  written during a turn at its next step: `turn/steer` names the
  turn, so the message goes into that turn or nowhere, and a free thread
  starts a turn with it. A turn that ends between the look and the steer
  leaves no turn to take it, and the message starts a turn of its own. A turn
  that takes no message — a review, a compaction — or one the daemon has not
  listed yet leaves it in the panel's queue, and a message after it goes
  behind it rather than past it. The queue gives them to the first turn that
  takes them, or starts a turn with the first once the thread is free — the
  daemon says so to its clients, and the poll finds it besides — and a turn
  that follows another with no free moment between, as a goal codex works
  towards starts the next, takes them too. A `<panel-message>` attempts
  `turn/steer` immediately even when human messages wait in `outbox`, and
  enters the head of `outbox` ahead of human messages if an active turn
  refuses steer (`errBusy`). A letter of another session goes
  the same way, into the turn that runs, where a busy claude reads a letter
  only once its turn is over: a codex turn lasts hours, and a letter held
  until its end comes after the work it was about. A message waiting in the
  queue is taken back (`session.unqueue`) by the name the panel
  gave it; one a turn has is beyond taking back, as one claude has read. The
  queue outlives a connection that dropped and an executor started again: it
  is kept on the disk beside the state files, the person's words in a file of
  the owner's, until a turn takes them. It goes with its thread — closed by
  the panel, or unloaded by a daemon started again — since a thread the daemon
  let go is not the panel's to bring back. A message the daemon refuses to
  start a turn with is dropped with a line in the executor's log rather than
  held in front of the rest.
- **Waiting input is read from the outbox by the collector.** Codex writes no
  rollout row until a turn takes the message. The feed carries the outbox as
  queue state, including each message's ID, so a reload or a second device
  keeps its edit and take back buttons. Removal from the outbox removes the
  waiting row. A file send carries no message ID in the action protocol, so
  codex's outbox can show it waiting but cannot offer cancellation by ID.
- **The model, the effort, the permissions and the plan of a running thread
  change for its next turns** (`session.set`), with `thread/settings/update`.
  A model and an effort are held to the catalogue of the home's daemon first:
  the daemon takes any name and fails only at the turn that runs on it. The
  permissions follow one four-stop scale — `Plan`, `Ask`, `Accept edits` and
  `Auto` — shared by the map (`codexPermissionMode`) and the live composer:
  `Plan` enters plan collaboration mode (carrying the thread's current model
  and effort); `Ask` sets `sandbox: read-only`, `approvalPolicy: on-request`
  and `approvalsReviewer: user`; `Accept edits` sets `sandbox: workspace-write`,
  `approvalPolicy: on-request` and `approvalsReviewer: user`; `Auto` sets
  `sandbox: workspace-write`, `approvalPolicy: on-request` and
  `approvalsReviewer: auto_review`. Off-scale map values (`never`,
  `danger-full-access`, `danger-full-access:never`, `read-only:never`,
  `untrusted`, `untrusted:read-only`) are held where a map stores them with an
  amber warning and a reset onto the scale; `approvalPolicy: untrusted` is
  never sent to `thread/start`. A running thread whose settings match none of
  the scale stops is shown as custom. The method is experimental: a daemon
  that dropped it after updating itself still takes a model and an effort with
  the next turn the panel starts, and the answer says the pick waits for the
  next message that starts a turn; a mode and the plan are refused with the
  daemon's reason. The
  daemon tells the settings to the clients of a thread, so a thread the panel
  only reads shows its model and effort and no mode until the panel joins it.
- **The fill of the context and the limits of the account come from the
  daemon.** It tells the clients of a thread how full its context is after
  every request, and the state file carries it; the rollout says it when the
  panel heard nothing newer. The limits are read when the link connects and
  every five minutes — the daemon sends them after a turn only to the clients
  of the thread that ran it — and kept by contour beside the state files, an
  account's beneath its contour; the snapshot puts them on the contour's row
  of limits next to claude's, an account's on a row of its own, with the
  week codex counts, its window of 10080 minutes, as the seven days.
- **The feed is the rollout, read by the collector.** Codex writes every thread
  to a file of its own under the home's `sessions`, and the collector reads it
  as it reads a claude transcript: the messages, the summaries of reasoning, the
  commands with their output and the changes of files, from the records codex
  writes once an item is done; the plan of plan mode, the start of a review and
  its findings, every goal set, changed or cleared and the turns codex starts
  for it,
  and each question of plan mode with its answer, drawn as an answered question
  of claude's. The raw records of the model beside them say the same again and
  are not shown. An agent the thread starts is a card that opens the agent's
  own thread, and every other call to agents is a call among the calls. Codex
  has two sets of tools for agents: the first writes an item of every call; the
  second writes the call and its answer only as raw records of the model, with
  an item beside them of what the call did to the agent — started it, spoke to
  it, interrupted it — and one of its own when the agent's turn is over. A call
  of the second set is drawn from its raw record and opens with its answer;
  its items say how the agents stand, and an agent interrupted or done with its
  turn is a line of the feed besides. What the second set sends an agent
  travels encrypted and is never shown: only to whom and that it went. The
  messages between the thread and its agents are raw records of the model as
  well, encrypted all but the last answer of an agent: that one is a letter
  from the agent, and the others are calls among the calls, from whom or to
  whom. A picture codex looked at, a web search — what it looked for, opening
  with what it found — a wait codex set itself, drawn from its call while it
  waits, and what a hook put into the turn are calls among the calls too. A
  review runs in a thread of its own and codex writes its items into the
  rollout of the thread that asked for it: the feed shows its work and none of
  its words, which codex says to itself.
- **A question codex asks without waiting is a question of claude's: one
  sheet, another way for the answer.** Outside plan mode codex asks with a
  tool that does not wait: the question goes to the person as an answer
  delivered apart, its questions and their options beside the words, and the
  turn goes on. Nothing in the protocol takes the answer or clears the
  question: the next message of the person after it is its answer. While no
  such message has come, the question stands on the thread's row as a
  question of claude's does — the list says the session asks and a push goes
  out — and the row stays as busy or as free as the thread is. The collector
  reads it off the whole rollout, not the end the screen holds, and the state
  of the conversation carries it in the shape of a question of claude's —
  each question with its options, one pick or words of one's own, no header
  — named by the latest question and marked async, after the question or the
  form the thread waits on, which comes first. The screen offers it in the
  sheet a question of claude's is answered in: the pick, the words of one's
  own, the note beside a pick, Send and putting it away. A permission the
  thread waits on stands before it, and a single question does not go at
  the tap of an option, since the note is as much of the answer as the pick.
  Send writes the answer as words — a head saying it answers codex's
  question, each question a line with what it got indented under it, the
  note after `note:` — and sends them as a message naming the question
  (`session.send` with `asked`), which goes into the turn that runs
  (`turn/steer`) — codex asked so as to go on — or starts a turn on a free
  thread; putting the question away sends that the person will answer in the
  conversation. The message is the panel's, told by the
  shape of its whole text as the panel's other messages are, and the feed
  draws it as the card of the round answered, as claude's answer is drawn,
  where it was sent: on its way, until the thread reads it — when its turn
  takes it, which can be minutes later — and after. The card of the
  question itself gives way to it; a question a message answered in words of
  its own stays a card that says so, and one nobody answered says that
  where no sheet offers it.
- **The agents a thread started are its agents**, listed as a claude
  session's are and each opening its own thread. The collector reads them
  off the rollout of the thread, on from where it last stopped: an agent
  stands as the last word codex wrote of it there — at work from its start
  until its turn is over, it is interrupted or it fails, at work again with
  a task more. The thread hears nothing of a turn of the agent's stopped from
  outside — by the panel, in codex's own terminal — so an agent the thread
  holds at work is at work only while the rollout of its own thread says a
  turn runs, and waits otherwise; that rollout gives the agent its model and
  how full its context is besides. Codex lets the thread go once its own turn
  is over while its agents work on, so the row of such a thread is busy with
  its turn over, as a claude session waiting for its agents is: the screen
  says the agents work, and a message starts a turn at once. The price: an
  agent whose thread died with the daemon in the middle of a turn stands at
  work.
- **The way back is codex itself.** With the panel down, `codex resume <id>`
  in a terminal joins the same thread on the same daemon, loaded or not,
  whoever else follows it; a model, approvals or a sandbox given as flags are
  applied to the thread. Given a configuration override (`-c`, the effort
  among them) it refuses a thread the daemon holds loaded: it says the
  conversation is open in another app, and its retry succeeds only once the
  daemon has unloaded the thread, a minute after its last client left. So the
  way back is the command without `-c`.

### Gemini (agy) sessions

A Gemini (`agy`) conversation runs on either of two transports:

- **ACP stream (`transport: "stream"`, default):** each session runs under its
  own transient systemd holder unit (`aacpanel-exec -hold-agy`), unlike Codex's
  single shared daemon per home. The holder spawns `agy acp --gemini_dir=<home>`
  over newline-delimited JSON-RPC 2.0 stdio, binds a local Unix control socket
  and writes a metadata-only state file (`Summary`, never conversation prose)
  into the stream runtime directory. Live holders outlive executor restarts and
  are re-discovered through their runtime state files and sockets.
- **Interactive tmux (`transport: "tmux"`):** when a place sets
  `agyTransport: "tmux"` or a live session is moved to tmux, the launcher runs
  interactive `agy` inside a panel tmux pane in its own systemd unit, tagging
  the process with `AACP_SESSION`, `AACP_CONTOUR` and `AACP_PARENT` without
  writing hooks or settings into `agy`'s home directory. Both the collector
  (`agent/ctx.py`) and the executor (`internal/executor/agy_tmux.go`) discover
  panel tmux sessions from live processes whose direct parent is a panel
  `tmux: server` and resolve their conversation id through `presence/<id>.lock`
  and open conversation stores (`hostproc.AgyConversations`, proxied over
  `seen.sock` when the executor runs inside a user namespace). Outside `agy`
  sessions started away from the panel remain read-only except for a human
  `session.close`, which sends `SIGTERM` (never `SIGKILL`) only to a verified
  non-panel `agy` process holding that conversation id. The panel's own one-shot
  runs of `agy` (task summaries, turn checks) are told by the name of their
  temporary home and are no sessions.

**Strict contour isolation and bus environment.** `~/.gemini` stands for the
personal contour alone; working contours require an explicit bound `agy`
account home and never fall back to `~/.gemini`. `XDG_CONFIG_HOME` is left
untouched because `agy` shares a single host-wide sign-in in desktop Secret
Service while `--gemini_dir` isolates contour state. The launcher strips
graphical display and desktop session variables (`DISPLAY`, `WAYLAND_DISPLAY`,
`KDE_FULL_SESSION`, `XDG_CURRENT_DESKTOP`) while passing
`DBUS_SESSION_BUS_ADDRESS` so `agy` reaches Secret Service without opening a
browser (`BROWSER=true`, `AGY_CLI_DISABLE_AUTO_UPDATE=true`).

**Remote Control and startup delivery (tmux only).** Enabling
`agyRemoteControl` in the map passes `--remote-control` to interactive `agy` in
tmux (the map decides which contours, groups or projects enable it; the code
hardcodes no contour policy). Because `agy` races `-i "<prompt>"` against
`--remote-control`, the launcher never combines those two flags: when Remote
Control is enabled, the opening message is delivered into the tmux composer
only after the TUI reaches its idle prompt. `ModeDefault` (`ask`) is likewise
applied through `--mode plan` followed by a screen-verified `Shift+Tab` cycle
when interactive `agy` rejects `default` on the command line.

**Screen-driven TUI dialogs and bidirectional `ACP ↔ tmux` switching.** On tmux
sessions the executor never sends dialog keypresses blind: it captures the
pane, verifies whether the bottom composer is active or a dialog occupies the
screen, and parses known `agy` dialogs (workspace trust, command/file
confirmation, single and multi-select questions) directly from the rendered
screen. Any unrecognised dialog is returned with `Unknown: true` and the raw
screen lines (`Raw`), presenting an Esc-only fallback in the feed alongside the
live `Terminal` tab. Live `agy` sessions switch in both directions between ACP
and tmux (`session.switch`) while keeping the same conversation id and carrying
over model, effort, permission mode, visual parent and opener ownership; host
window attach/detach (`window.open` / `window.close`) works on tmux `agy`
sessions just as on tmux Claude sessions.

**Permissions, questions and MCP tools.** Incoming `session/request_permission`
requests wait in the holder's pending list and appear in the same permission
dock as Claude and Codex (including file diffs from `write_file`, `edit_file`
and `multi_edit_file`); the executor answers each call with `allow_once` or
`reject_once`. Allowed panel MCP tools (`toolset.AgyAllowedFor`) are
auto-approved directly in the holder without prompting the person or recording
human permits; disallowed panel tools (`session_open`, `send_to_session`) and
third-party MCP servers wait for explicit approval, except in `auto`: there the
person has let the session act on its own, and the holder approves every MCP
tool, the panel's and other servers' alike. Blocking `ask_question`
calls end the ACP turn (`stopReason: end_turn`) while leaving the pending
question in the holder; answering (`OpAnswer`) formats the picks, naming a
question left without one as skipped, and starts the
next `session/prompt` turn, and dismissing (`OpDismiss`) sends the panel's
dismissal marker. Every panel MCP tool call from `agy` proves its conversation
through `_meta` (`antigravity.google/conversation_id` and
`antigravity.google/artifacts_dir`) cross-checked against the caller process's
`--gemini_dir` argument (`launcher.AgyCaller`).

**Mid-turn steering.** A human message sent to a busy ACP session steers the
active turn with a follow-up `session/prompt` (text and images alike): `agy acp`
hands turn ownership to the new prompt and yields the earlier one with
`end_turn`, so the holder keeps `Busy` set across the handoff and spools a
single turn report when the last prompt completes. While a permission, question,
reset or compaction is active — or if `agy` refuses the steer RPC — the holder
holds the message in its cancellable queue (`Summary.Queued` and `agy-outbox`),
drains queued messages into the running turn in FIFO order once a blocking
permission or question clears (restoring a refused steer to the queue head),
and otherwise runs remaining items after turn end; already-delivered messages
cannot be unqueued. Peer letters (`OpLetter`) also steer mid-turn when `panel`,
human `Queue`, and `h.letters` are empty and steer is allowed; when blocked
on a permission, question, non-empty queue, or steer refusal, they wait in
`h.letters` (head-restored on refusal, never exposed in `State.Queue`) and
drain after the block clears behind panel notices and queued human messages.
A `<panel-message>` sent via `OpSend` steers into the running turn bypassing
`h.state.Queue` whenever the turn accepts steer, and otherwise waits in its
own `panel` slot in `agy-pending` (never exposed in `State.Queue` or
`Summary.Queued`) to drain ahead of queued human messages and letters.

**Gemini-only model catalog and controls.** `agy acp` advertises both Gemini
and third-party models; the panel filters `availableModels`, `configOptions`,
`agy models` and launch validation strictly to `gemini-*` models
(`agy.IsGeminiModel`) and refuses non-Gemini ids on launch and live changes.
Thinking levels (`low`, `medium`, `high`, `xhigh`) follow each model's
advertised `thought_level` choices, hiding the effort selector for models that
omit it (such as Orchestrator). Permission modes map between the panel's
unified scale (`plan`, `ask`, `acceptEdits`, `auto`) and ACP's native ids
(`plan`, `default`, `accept-edits`, `auto`). `/compact` routes through
`session.command` with confirmation; other commands and skills travel as
ordinary `session.send` turns.

**Sleep, restarts and MCP reload.** Because each `agy` session lives in its own
dedicated cgroup v2 unit, panel pause puts it to sleep via `session.freeze`
(cgroup freeze, best-effort `memory.reclaim` and sleeping alarms) and wakes it
via `session.thaw`, falling back to silent `session.resume` (`session/resume`)
if the holder disappeared while sleeping or after a host reboot. Restarts
(`session.restart`) close the holder cleanly and launch a replacement with the
same home, parent, model, effort and mode; fresh restarts transfer live
children's opening records through `PassOwners`, update visual parents via
`moveAgyChildren` when a parent changes name, and preserve a helper's own
opener through `keepAgyOwner`. MCP reconnect (`session.mcp` with `reconnect`)
requires an idle session and reloads the holder via `session/resume` keeping
conversation id, model, effort and mode; per-server enable/disable is refused
because `agy` reads its servers from `mcp_config.json`. On any same-conversation
restart or reload (`resume`) with no explicit message, `OpClose` reports whether a
turn was running and not waiting on a question or permission; if interrupted mid-turn,
the executor passes a `<panel-message from="session restart">` continuation naming the
interruption time, active checklist step and lost background tasks and subagents from
the collector without saving it in `Launched`, while idle, waiting and fresh restarts
keep their own opening behavior. Undelivered queued human
messages (with inline images) and peer letters are persisted in a private `0600`
file under `<stateDir>/agy-pending/<sid>.json` (never in `Summary` or
`agy-outbox`) and removed from it before each `session/prompt` call. A
replacement holder resuming the same conversation — after a restart, MCP reload
or host reboot — loads that file and drains remaining items once in order
(`panel` first, then human `Queue`, then peer letters in FIFO order): when
startup runs a turn (from an opening intent or from the first restored item),
remaining items steer into that active turn via `triggerSteerDrainLocked`,
falling back to turn-end delivery when blocked or refused, while an idle startup
with no pending items stays idle. A fresh restart passes
the previous conversation id in `PendingFrom`, so the new holder adopts the old
pending file under its own conversation id before deleting the old file and
delivers remaining items after its opening message (if any) under the same rules;
if the new holder fails to start, the old file stays intact, while permanent close
(not sleep) and kill clear it. The collector reads `transcript_full.jsonl`
incrementally (`agent/chat/agy.py`), and `agy` shares the panel's context-cap
auto-restart cycle and `session_ready` readiness gate.

**Helper sessions and spooled turn reports.** A Claude, Codex or `agy` session
opens a Gemini helper through `session_open` (`agent: "agy"`). A helper always
starts on its ACP holder (`stream`), suppresses map and saved opening messages
to wait for its parent's letter, and defaults to `mode: "auto"` when
`agyPermissionMode` is unset. Parent letters arrive via `OpLetter` framed as
the parent's task (`parentTaskLetter`). Because each `agy` holder is an
independent process that outlives executor restarts, turn reports do not travel
over a shared daemon stream as Codex's do: the holder keeps the active turn's
final assistant reply only in memory (reset on `tool_call`, never entering
`Summary`), inspects `transcript_full.jsonl` on `end_turn` to fall back to the
reply when no chunks arrived and to promote turns whose final
`PLANNER_RESPONSE` ended with `status: ERROR` from `completed` to `failed`
(stripping the duplicate `⚠` warning chunk and extracting the error plus the
last completed step before the failure, excluding unexecuted tool calls from the
errored response). On a mid-stream model error without human cancellation, quota
exhaustion, closing, or session reset, the holder automatically continues the
interrupted turn chain once via a `<panel-message from="model error retry">`
prompt carrying the error and last completed step (resetting the retry counter
when a new human, letter, or external panel turn starts). If that retry also
fails or no retry is permitted, the holder emits a single helper turn report for
the chain (noting the automatic retry when one occurred, and printing
`Last completed step:` in `agyReportBody` on failure), suppresses premature reports while a blocking `ask_question`
waits for `session_answer`, and assigns each turn a fresh UUIDv4 so resumed or
woken holders never collide on turn ids or large-report filenames. Before
clearing `Busy` or writing `Summary`, the holder atomically writes a private
`0600` spool file into `<stateDir>/agy-reports/` and then pings the executor's
serial worker (`StartAgyReports`) on a local Unix socket (with a periodic sweep
for reports spooled during executor restarts). The worker unlinks each file
before delivery, re-reads `stream.OwnerOf` (following `PassOwners`), spills
reports larger than `32 KiB` into `0600` files under
`reports/<sid>/<sha256(turn)>.txt`, and delivers to live Claude stream, Codex
daemon or `agy` ACP parents — or routes absent and cgroup-frozen parents
through the panel's `session.letter` helper-report path so the panel wakes them
first.

**Release tracking and protocol contract.** At each ACP `initialize`, the
holder writes `<stateDir>/agy-release/<contour>[/<account>].json` with the
running `agentInfo.version` beside the embedded
`internal/agy/contract/reference.json` release. The collector publishes
`agyReleases` in the host snapshot, and the service warns once per new release
to run `make agy-contract`.

**Background command liveness from the holder's process tree.** Because `agy`
only records a background command's exit in `transcript_full.jsonl` when a
later turn runs, the holder watches direct children of `agy acp` via `/proc`
(`stat`, `cmdline`, `task/*/children`), excluding `aacpanel-exec -mcp` and
configured stdio MCP servers (`spec.MCPServers` and
`<agyHome>/config/mcp_config.json` plus plugin `mcp_config.json`) in `agy`'s
own session, and publishes `bgProcs` and `bgClearAt` in `Summary`. When a live
holder reports `bgProcs: 0`, the collector closes open bash background tasks
started no later than `bgClearAt` (leaving tasks open while any non-MCP child
lives or on older holders without `bgProcs`, and leaving schedules and native
subagents untouched). Accepted trade-off: an unsandboxed command that detaches
from `agy`'s process tree (`setsid`, double-fork, `nohup ... &`) after its shell
exits is marked finished early.

**Root-only resumes and closed-child resume by name.** Any path that resumes
or reloads an `agy` conversation (`session_open`, `session.resume`,
`session.restart` with `resume`, `session.mcp` reconnect, `session.switch` and
reboot revival) verifies in `<agyHome>/antigravity-cli/conversation_summaries.db`
that the conversation is a root conversation (`nesting_depth == 0` and empty
`parent_conversation_id`) and refuses subagent conversations, walking
`parent_conversation_id` up to depth 0 to name the root conversation in the
error. Archive browsing hides `agy` subagents while exact-id lookups return
their subagent lineage so the service refuses them with the root even when a
subagent carries no directory. `session_open` with `resume` also accepts the
name of a closed child opened by the calling conversation, resolving it from
the host's `opened/` records (whose `openedAt` timestamps survive `PassOwners`)
to the child's newest root conversation while skipping any subagent records.

**What Gemini (`agy`) sessions deliberately do not have:**

- **No Remote Control on ACP or live RC toggle:** Remote Control for `agy`
  exists only as a launch-time `--remote-control` flag on tmux sessions
  (`agyRemoteControl` in the map); ACP exposes no Remote Control switch and
  running sessions do not toggle RC live.
- **No `Allow always` from the ACP permission dock:** ACP permissions are
  answered per call (`allow_once` or `reject_once`); broader autonomy is chosen
  through the session's permission mode (`accept-edits` or `auto`).
- **Managed `session.kill` vs outside `agy`, and missing extras:** managed
  `agy` sessions on ACP and in tmux support `session.kill` (sending `SIGKILL` to
  the holder/child or pane process). Closing an `outside` `agy` session sends
  `SIGTERM` only. The `!shell` bar, `/btw` side chat and `agy.update` action
  remain absent; updating the `agy` binary stays outside the panel, while the
  Machine screen shows the installed `agy` version read-only when `agy` is
  enabled.

---

## The map

The map is contours, their groups and the projects on them. What a session of a
project starts with is not a set of form fields but a schema
(`internal/schema/schema.go`): each launch parameter says where it may be kept
(contour, group, project), what its options mean, what an absent value leaves
to, how lower levels lie over higher ones (nearest level wins across
contour → group → project, with key-by-key merge for `env`), and when a running
session takes a change — live (`model`, `effort`, `permissionMode` in panel,
`remoteControl`, host settings, Codex `codexModel`, `codexEffort`,
`codexPermissionMode`, and Gemini `agyModel`, `agyEffort`, `agyPermissionMode`), on a move between terminal and panel, or at the next
start. The screens are drawn from it (`GET /api/profiles/schema`, answered
without the database), the claude launcher reads exactly its common keys and
claude's, and a test holds the two lists equal. Retired keys are named with the
reason, not silently dropped.

**Revive after reboot is on unless a place turns it off.** The common
`reviveAfterReboot` switch belongs to a contour, a group or a project; the
nearest level's explicit value wins. Next to it, `reviveAtOnce` (off by
default) lets root sessions of that place resume immediately after a host
reboot instead of waiting for `AACP_REVIVE_DELAY`, while its children still
wait with the rest. They govern automatic recovery of sessions after the host
reboots, independently of the context restart switch, change no agent flag and
start nothing when saved.

**Every key is of an agent.** `agent` — Claude Code, Codex or Gemini (`agy`),
Claude Code where nothing is said — is what New and a restart of a project
start; it, the first message, `panelTools` and the session-life switches are
common; the agent-specific keys name `claude`, `codex` or `agy` (`Param.Agent`),
and a settings page shows a top summary roster (`Who works here`) above
declarative agent tabs with identical per-agent control rows. The codex keys —
where codex lives (`In panel` or `In terminal`), its model picked from what the
codex daemon lists (the question `codex.models`), the effort and the unified
`codexPermissionMode` scale (`Plan`, `Ask`, `Accept edits`, `Auto`) — are saved
and checked like the rest; off-scale values are held as `bypassPermissions` is
with a warning to return to the scale, `approvalPolicy: untrusted` is never
sent to `thread/start`, and an unset key leaves it to the `config.toml` of the
codex home. The Gemini keys — `agyTransport` (`In panel` or `In terminal`),
`agyModel`, `agyEffort`, `agyPermissionMode` and launch-time `agyRemoteControl`
(for tmux) — follow the same schema. New of a project whose agent is codex or
agy starts that agent's session. The sheet that confirms New offers the
configured agents, the project's taken and marked, so Open alone starts what the
map says; another agent picked there goes as `params.agent` and is laid over
the launch for that start alone — the map stays as it was, and the next New
offers the project's agent again. Codex is offered switched off, with the reason,
where the contour has no codex home (`codexHome` of the contour in the map, from
the collector), where that home is the one of its first account of codex and no
account of codex is bound to the project, its group or the contour (`codexOff`
of the project, from the service), or where the project is not on the map, and
the service refuses codex for a session the map does not hold. A resume goes on
with what the archive row names rather than with what the project starts: a
conversation of claude, a thread of codex with `agent: codex` and the contour of
its home (which takes no project, as "Codex sessions" says), or a conversation
of agy with `agent: agy`; any other agent named for a resume is refused. A
restart of a session of one agent in a project configured for another keeps the
session's agent instead of replacing it with a different agent's conversation.
A claude conversation resumed or moved between tmux and the stream stays
claude's and goes on.

**Effective values carry their layer.** A project's value comes from the
project, its group, its contour, the account, the panel's own default or claude
(`internal/schema/effective.go`). The account layer is what the collector reads
from the account's `settings.json` — the model, the effort and the default mode,
never the environment — so a bare command is not read as "nothing set".

**A save refuses what the launcher would refuse** (`internal/schema/check.go`);
a save (`PATCH` on `/api/profiles/{id}`, `/api/groups/{id}`, `/api/projects/{id}`)
carries fields, `launchSet`/`launchUnset` and account `bindings` in one
transaction, so two screens saving different keys keep each other's work. A
draft is answered without being written: `POST /api/projects/{id}/preview` gives
the command the next launch runs, built by the launcher's own code word by word,
`POST /api/groups/{id}/preview` what a group's projects inherit from it, and
`POST /api/profiles/{id}/preview` what a contour's projects would start with.

**A session name is the machine's, not the contour's.** tmux keeps one
namespace for every session, and a project with no session name of its own
answers to the name of its directory. A save that would make two projects answer
to one name — a new project, a changed name or directory, a deleted project taken
back — is refused with the project that holds it: the second of the two would
come up as `name-2` while the panel waits for it under the name, and each
project's screen would count the other's sessions as its own. A pair already in
the map stays editable until one of them is renamed.

**A group is a level of the launch between its contour and its projects.** Its
launch parameters and account bindings lie over the contour's and apply to
every project in the group unless the project sets its own; a group's screen
shows a quiet custom-override count beside each project. A full group moves its
projects onto another group of the same contour before it can be deleted
(`POST /api/groups/{id}/move`), keeping each project's own overrides in order.
A value raised to the contour can be taken out of the projects that store the
same value directly (`POST /api/profiles/{id}/unpin`), skipping projects whose
group overrides that key so their effective value does not shift. Each of these
is one transaction.

**The map keeps a journal of its own** (`internal/store/profiles_journal.go`):
every create, save and delete of a contour, a group or a project is written in
the same transaction, field by field, with who made it; a deleted project can be
taken back from it (`GET /api/profiles/journal`, `POST
/api/profiles/journal/{id}/undo`). A save that changed nothing writes nothing.

**A contour stands for an account the host already has.** Where a contour
router holds the accounts, the collector reads its registry and marks each
account with the directory prefix that routes a session into it; a new contour
is taken from the accounts the map has none for, and a routed contour's paths
are the host's, shown and not edited. Where the panel's root holds accounts, a
contour of accounts alone is made on the screen on any machine: it is asked a
name and no directory, prefix or program, since its sessions start on its
accounts.

**A working contour holds accounts, and a binding picks one.** An account
(`accounts`) is a sign-in of claude or codex in a contour. Its name is the name
of its home, `contours/<contour>/<agent>/accounts/<name>` under the panel's root
(see Data), so it is one plain entry of a directory, and neither it nor the
contour's name changes while the account is there: live sessions hold the path.
A pool labels the office the account belongs to. A binding (`account_bindings`)
says which account an agent's sessions start on; it is set on the contour, a
group or a project, and names an account of its own agent and contour. A
project takes its own binding, else its group's, else its contour's
(`AccountFor`); with none it starts as before, on the contour's configuration
directory and the codex home named after it. A contour may have no
configuration directory of its own (`config_dir` is empty): one of accounts
alone, and a codex or agy contour the installer puts on the map. Its claude
starts only on a bound account — with none the start is refused, by the
service and again by the executor, since an empty directory would be
`~/.claude` — and its codex with no account bound starts on the home the host
lists under the contour's name, the one the installer gives a codex home on
the map, never on `~/.codex` by an empty directory; a session of it is kept
on the home it ran on, its archive is asked for by its name, and its projects
do not move to another contour with their history. A group or a project moved to
another contour drops the bindings naming the old contour's accounts, and
deleting a project, a group, a contour or an account takes the bindings that
name it. The personal contour has no accounts. The map carries each contour's
`accounts` and every entry's `bindings` by agent; the `accounts` beside the map
are the host's, which no contour stands for.

`POST /api/profiles/{id}/accounts` adds an account and asks the executor for
its home (`account.make`). The executor builds the path under its own root from
the names alone and makes the home a shadow of `shared/`. A host whose panel
has no root of its own yet refuses: working contours with accounts come after
`./install.sh migrate`, and the account goes back out of the map with a 409.
`PATCH /api/accounts/{id}` changes the pool and the place only. `DELETE
/api/accounts/{id}` asks the executor to let the home go first
(`account.drop`): the daemon of a codex home runs in a unit of its own and
outlives the executor, so the executor stops it with codex's own command and
waits for it to go. A daemon that holds threads stays, and the deletion is
refused with a 409 naming them. agy keeps no daemon of a home: the deletion of
an agy account is refused with a 409 while a process of agy runs on the home,
told by the data directory its command line hands it — the kernel shows a
command line to the executor's namespace, where the environment and the
directory of another process stay closed — the path itself or a link that
leads to it. Then the account and its bindings go out of
the map, and the home stays on the host, sign-in and all; the answer names it,
or says why the executor could not, and an executor that does not answer does
not keep the account on the map. `PUT` and `DELETE` on
`/api/profiles/{id}/bindings/{agent}`, and the same under `/api/groups/{id}`
and `/api/projects/{id}`, set and take off a binding; `PATCH` on the contour,
group or project also saves `bindings` atomically alongside fields and launch
parameters. `POST
/api/accounts/{id}/login` signs an account in (`account.login`): the service
names a terminal of the panel and sends the account by its names, and the
answer gives the terminal back for the screen to open. No action on the home
of an account is taken from a screen through `/api/actions`. The journal
records accounts and bindings beside the contours, groups and projects. Every
account of the map says whether its home is signed in (`signedIn`) and who
signed in (`who`) where the agent keeps that beside the sign-in, as the
collector last read the home (`signIns` of the snapshot, by the names of the
home); an account the collector read nothing for says neither.

**The screens offer the accounts on a root laid out for them.** The collector
puts the layout of the panel's root in the host block of the snapshot
(`host.layout`), and the screens read it there: on 1 the host menu of the phone
opens the page of the accounts, the sections of the sessions and of home on the
desktop have the panel of them, and the pages of a contour, a group and a
project have their accounts; on any other layout none of it is drawn and the
doors of the accounts stay shut. The page and the panel (`screens/accounts`)
read the map's answer — every account of a working contour with its row of the
limits, `signedIn` and `who` — and read it again as the snapshot passes into
another minute;
they list the subscriptions of the machine by agent, each with where its
windows are headed by its own forecast, the tones of which (`--forecast-*`)
stand apart from the colours of the state of a session. A group starts with the
personal contour's own subscription of its agent where the snapshot has
windows of it: the contour the snapshot's map marks `default`, read off its row
of `limits.contours` — claude's windows on the row itself, codex's in `codex`,
agy's in `gemini`, the quota of the host's one sign-in. It is no account of the
map: its row is named by the contour, counts the sessions of the agent on the
contour's own homes, and opens nothing — no card, edit, binding, token or
sign-in. The head of the page counts both kinds of row as the subscriptions on
the machine, and the summary of the tones takes both. A row counts the sessions
on its home and does not name them; the card of an account names them. The
sessions of an account are counted in the snapshot: the service puts on a
session that runs on the home of an account of the map the id of the account
(`accountId`), read off the home's path, and
leaves the path behind. The card of an account signs it in through the login
route and opens the terminal its answer names, saves its pool and its place,
says where the map binds it, and deletes it, naming the directory its home
stays in from the answer. It says who ate each of its windows, a tab a window:
the share of what was spent on the account since the window began — the reset
less the window's length — from Usage under the account's filter, by the strip
and the rows of the usage tiles, whose styles are the phone's too. A project is
a line with its key, a short bar and its share, and under it its sessions that
run on the account now or went on on another account, with where and when;
the last part is the rest — the sessions closed since, the subagents' share of
every session, the conversations no session names, the projects past the
colours of the strip. The card starts a round of what is new as it opens where
the usage was collected before, and another on Collect, and reads the shares
again once a round brought something; its foot says when the usage was last
collected. Accounts of agents without usage collection (such as agy) say so in
its place.
The page of a contour adds an account, checking the
name by the host's rule before it goes and showing a refusal in the host's own
words; every page picks, by agent, the account its sessions start on or lets
them inherit, saying what they inherit and from which level.
Where the sessions are, the accounts are read off the snapshot alone: its map
carries every contour's accounts (`accounts`: id, agent, name, place), and a
row of `limits.accounts` names its account by `accountId` as a session does.
The plate of a contour's windows — the columns on the phone, the chips of the
status line of the desktop, there with no alert too — draws a contour with
accounts by the same components, a reading an account in place of a window
(`accountGroups`): the window of the account that runs out first, under the
account's mark where its agent has several in the contour. The bubble of a
column holds both windows of the account, the sessions on its home and the way
to its card; a chip opens the account in the panel. A session on an account's
home names the account with the dot of its forecast. A contour with no
accounts keeps its own windows and the pill of its contour.

**A session starts on its account by the account's names.** Every start of a
session of a project — New, a resume, a restart, a move between tmux and the
stream, a summary of tasks, the recovery of a restart cycle — picks its home at
one point of the service (`startOn`): it asks `AccountFor` of the agent the
start runs, claude or codex, and a binding sends the contour, the agent and the
account in `Project.Account` with no path; with none the contour's
configuration directory goes as before, and a codex thread goes to the codex
home the host lists for the contour; a contour with no directory of its own
sends its name instead (`Project.Contour`), by which the executor finds the
codex home the host lists under it, and refuses a claude start
(`homeless`), asked once the agent of the start is final — the one New asks
for, claude's for a resume. The executor refuses again a claude start of a
project named by its contour alone, and a codex start that names neither an
account, a directory nor a contour. A thread of codex resumed from the archive
names the account of codex its project is bound to in the thread's contour, and
goes on in the daemon of that account's home; a codex thread restarted stays in
the daemon that holds it. A conversation of claude resumed, or a session moved
between tmux and the stream, goes on claude's account whatever agent its
project starts. A conversation put to sleep wakes on the home it ran on: the census of
sessions keeps the home of the account a session runs on, and the wake sends
the names read off that path. The executor builds the path under its own root,
refuses on a host with no root of its own (`no_layout`) and on an account with
no home, which it does not make, and guards the home before the start; the
answer carries what the guard did (`account`), and claude starts with the home
as `CLAUDE_CONFIG_DIR`, so the trust of the project goes into the account's
`.claude.json`, on the program its sign-in runs (`~/.local/bin/claude`), never
through a wrapper of the contour, which may set `CLAUDE_CONFIG_DIR` over the
home — without that program the start is refused; a codex thread starts and
resumes in the daemon of the home, started with it as `CODEX_HOME` where none
runs. The `claude -p` the executor runs for a session — the review of its
checklist, the reading of its question — runs on the home of the account the
session runs on, as its `CLAUDE_CONFIG_DIR`, and for any other session in the
root of the contour the registry lists for it. The account and the agent of a
start agree with the launch, and a resume of codex names an account of its own
contour. A request naming an account and
a configuration directory at once, or a directory inside a working contour, is
refused: the path of a home is the executor's to build.

**A project moves to another contour** (`project.move`) between any two
contours. When both contours have a Claude configuration directory and the host
serves Claude, the service locks the project, its groups and their accounts,
prepares the map change and its journal in one transaction, then asks the
executor to move the Claude history files. Otherwise only the map entry moves
(still refusing while a live session of the project runs), and the response
states that existing conversations stay with their accounts and homes. The
executor checks every collision first: identical files merge, a
different file or a symbolic link refuses the move. It carries the exact
`projects/<slug>` tree, including subagents and memory, and entries keyed by
those conversation IDs in `file-history`, `session-env`, `tasks`, `todos`,
`plans`, `teams` and `session-models`. Shared prompt history, paste caches and
word-named plans have no session ownership and stay; Codex and Gemini sessions
stay with their original homes. The project's working directory does not move. Where a host router chooses
accounts by directory, its route must already point to the destination; an
inconsistent route refuses before copying because that wrapper can discard
the config directory passed by the map. The panel does not rewrite a router's
registry or its authentication rules.

The files move in a unit of their own, started by the executor for this move
alone (`aacpanel-exec -move-history`): the executor's own namespace is closed to
`~/.claude/projects`, and it stays so. The history of a working contour in the
panel's root is taken from `shared/` of the agent, where the home of each of its
accounts only links; any other link still refuses.

A live session in any contour, including a worktree or Codex, refuses the move
by name. Panel launches and transfers serialize on the executor; the host
checks live sessions again after copying. The source trees wait in
`.aacpanel-project-moves/<id>` until the map commits. A failed map commit puts
them back and removes only files this move added to the destination: each path
is logged there before it is made, a line a path, since a manifest written anew
after every file costs the square of their number. The move has five minutes,
the last of them for its own undo, and holds the shelf of the source contour
from its first look to its end: the unit outlives an executor that was
restarted or stopped waiting, and the undo asked for meanwhile waits for it.
The transaction of the map is freed of the idle limit for as long; edits of
the two contours wait for it, and rows that only refer to them do not. A lost
COMMIT reply is checked through another database connection before undoing.
If that outcome cannot be established, or either process stops mid-transfer,
the recovery record and backup stay on the host; another move and a panel
launch of this project refuse until the host administrator resolves the record
against the map. Cross-process commit cannot survive both sides disappearing
as an atomic filesystem transaction; retained originals are its recovery cost.

## The path of an action

Between a tap on the phone and a command on the host there is one road, and no
button gets around it.

1. **The registry.** The panel knows about every action what it will do, and
   tells that to the human **before** the tap: the consequence, not "are you
   sure?".
2. **The gate.** The single front-end module that can send a command. Not checks
   inside handlers — the gate precisely, so that a new button cannot be added
   around it. An action without a confirmation sheet still goes through the
   gate, and the list of such actions is closed by a test.
3. **The service.** Checks the shape of the request, fills in what the panel has
   no right to send (the identifier of a conversation to resume is taken from
   the database, not from the phone), writes a line into the journal **before**
   carrying it out, and calls the executor.
4. **The executor.** Accepts only known kinds of actions; everything else it
   rejects without trying to parse it. It finds the target itself — in the list
   docker gives — and from there works with the identifier docker handed out. It
   duplicates the audit trail into journald as two lines, before and after:
   actions happen precisely when something is wrong, and the audit trail must
   not depend on the database being alive.
5. **The answer.** The executor answers when the job is done — and the screen
   shows the consequence from that answer. Polling the snapshot stays as a
   fallback: seconds lie between the action and the next snapshot, and a screen
   that believes only the snapshot lies to the human with "nothing happened".

The target is never substituted into a command as a string: the name is checked
against the list docker gives, and from there the identifier docker handed out
goes into play. The conversation identifier is checked for the shape of a uuid,
and whether it exists is checked by the one with the transcripts directory under
its feet.

**The panel's own container is not shut down from here.** Not because of rights:
there would be nobody to report the result to — the service would die before the
answer, and the journal would lie.

---

## What the executor can do

The list of actions is closed.

| Family | Actions |
|---|---|
| containers | `container.start`, `container.stop`, `container.restart` |
| stacks | `stack.up`, `stack.down` |
| agents of the host | `codex.update`, `claude.update` |
| sessions | `session.open`, `session.resume`, `session.close`, `session.freeze`, `session.thaw`, `session.restart`, `session.reset`, `session.convert`, `session.move`, `session.kill`, `session.send`, `session.letter`, `session.answer`, `session.dismiss`, `session.stop`, `session.background`, `session.escape`, `session.file`, `session.command`, `session.shell`, `session.set`, `session.mcp`, `session.permit`, `session.switch`, `session.unqueue`, `session.rename`, `session.role`, `session.checklist`, `session.remote`, `session.parent`, `session.detach`, `session.intent`, `session.pin` |
| Claude background sessions | `session.bgattach`, `session.bgstop`, `session.bgadopt` |
| windows | `window.open`, `window.close` |
| background work | `task.stop`, `task.summary`, `agent.stop`, `observer.stop`, `alarm.cancel` |
| disk | `project.create`, `project.move` |
| accounts | `account.make`, `account.drop`, `account.guard`, `account.login`, `account.token`, `account.untoken` |
| plugins | `plugin.action` |
| terminals | `term.start`, `term.peek`, `term.close`, `term.rename`, `term.console`, `tmux.close` |
| secrets | `secret.put`, `secret.drop` |

`act.run`, `act.stop`, `act.cancel`, `act.withdraw`, `session.ready`, `session.finalize`, `session.prepare.cancel`, `project.pause` and `host.shutdown` belong to the service alone: they coordinate work or record state in the
database, appear in the journal and grant the executor no new action.

What is deliberately not on the list: removing containers, images and volumes,
`docker exec`, editing compose, package operations, restarting itself. The two
agent updates are the narrow exception to packages: the program and the source
of each are fixed in the executor, and the request carries neither.

**A terminal of the panel is the owner's shell on a tmux server of its own.**
It lives on the socket `tmux -L aacpanel-term`, apart from the sessions the
panel starts. Its id and place distinguish it from other sessions on that
server. It opens only in a place: the home directory or the
directory of a project of the map. The service takes the place from that list,
never from a string on the phone, and the executor checks again that it is a
directory whose real path lies inside the home directory or a project root.
An ordinary terminal runs the default shell; typed input reaches it as
keystrokes through the terminal bridge on the same listeners. A chain's terminal
runs its assigned command through `sh -c`. Its tmux command queue also sets
`remain-on-exit` before the exited pane can be reaped. Only the service may call
`term.peek`: it reads dead status, exit code and the full joined pane history,
and may save that capture into the act's private log. Browsers cannot call it.
The first terminal starts the tmux server from a unit of its own: started inside
the executor, every shell would inherit its sandbox and die with its restart.

**Terminals lists every live tmux server of the user.** The executor reads
`tmux-<uid>` under `TMUX_TMPDIR` or `/tmp`, accepts only sockets owned by the
user and never follows a socket symlink. Dead and unresponsive servers are
left out; each server gets a bounded `list-sessions` call, and only terminals
created by the panel get a captured preview. Foreign rows name their server
and offer attach and confirmed close, while the panel's terminals keep their
rename and desktop window controls.

The service passes an opaque id, never a socket path or tmux target. The id
binds the server's socket identity and process id to the tmux session id and
creation time. Attach and `tmux.close` enumerate again and refuse an id
absent from that list. This costs another listing at each operation and keeps
a stale card from addressing a different session after a server restart.
Live Claude processes are matched to the panes of every window using the
panel's session files, not names or foreground commands. Their rows open the
session screen and close through `session.close`; both terminal close actions
refuse to kill a tmux session that contains one.

**Every unit the executor starts runs on the cores of the machine
description.** A session — the launcher's unit, which keeps the tmux server or
the holder after it — its window, a terminal of the panel, a codex daemon and
an observer each get `CPUAffinity=` from `AACP_CORES`, one value for all of
them, and none at all where it is unset: then the system puts them. The value
is read once, at the executor's start, and checked there against the form
systemd reads and the cores the kernel lists. A value that would fail every
unit, or hold it to no core, is logged once with the key and the reason; the
executor starts without affinity. A description carried from another machine
must not take the panel down, at the cost of leaving core placement to the
system until the setting is corrected and the executor restarted.

**The agents share one memory budget, and a session on the stream has its
own inside it.** Every unit the executor starts for them — a session with its
window, a terminal of the panel, a codex daemon, an observer, the feed check
of claude — lives in `aacp-agents.slice` of the user's manager. At its start
the executor sets the slice's `MemoryHigh`, `MemoryMax` and `MemorySwapMax`
with `systemctl --user --runtime set-property`, from `AACP_AGENTS_MEMORY_HIGH`,
`AACP_AGENTS_MEMORY_MAX` and `AACP_AGENTS_SWAP_MAX`; the runtime drop-in goes
with the manager, so each start writes it again and a ceiling turned off is
lifted. A manager that does not answer is a line in the log, and sessions
start all the same. The unit of a session on the stream keeps its holder and
nothing else, so it gets `AACP_SESSION_MEMORY_HIGH`, `AACP_SESSION_MEMORY_MAX`
and `AACP_SESSION_SWAP_MAX` as its own ceilings. A unit that may keep a server of many gets the slice
alone: the launch that finds no tmux server starts it in its unit, and every
session in tmux after it lands in that unit, the panel's terminals share one
server the same way, and one codex daemon runs every thread of its home. A
ceiling of one session there would be the ceiling of all of them; a tmux
server started outside the executor, by hand, keeps its sessions outside the
slice. Unset, a ceiling is a share of the machine's memory from
`/proc/meminfo` (`hostcfg.DefaultMemory`): the slice is slowed at 45 per cent
and stopped at 55, a session at a tenth and a sixth; empty or 0 is no ceiling, and a size systemd would refuse is logged once and the share stands
in for it. `MemoryHigh` slows the cgroup and reclaims its pages; it never
kills, and only `MemoryMax` brings the kernel's OOM killer into the cgroup,
onto its biggest process. Every unit in the slice gets `OOMPolicy=continue`:
by default systemd stops the whole unit after such a kill while its main
process runs, and an observer would go with the command it watches, the feed
check with its claude. With it only the killed process ends, whoever started
it sees it killed, and a unit whose main process is the one killed ends by
itself. The unit of a session or of a tmux server is not stopped either way:
its main process, the launcher, has ended once the session runs. systemd-oomd
is not turned on for the slice: it kills a unit whole, and the unit of a tmux
server is every session in tmux at once. The memory of docker containers is not in this
budget: a container's processes live in the container's cgroup however they
are started, `docker exec` from a session included, and are held by the
container's own limits. The values are read once, at the executor's start; a
running session keeps the unit and the ceilings it started with.

`AACP_SESSION_TASKS_MAX` holds each unit to 8192 tasks when unset, and
`AACP_AGENTS_TASKS_MAX` holds their slice to 24576; empty, 0 or `infinity`
lifts the ceiling, and an invalid value is logged with the default in its place.
At startup the executor also applies the unit's task ceiling to every running
service and scope directly in the slice without restarting them; a refusal is
logged and the remaining units are updated.

**A cgroup that stands stuck at its `MemoryHigh` is let go to its
`MemoryMax`.** A cgroup that goes on taking memory past `MemoryHigh` with no
swap left to push into is held a little above it, slowed to a megabyte or so
a second, and may never reach `MemoryMax` to be killed: everything in it
stands, claude included, and it shows as memory pressure, not as an OOM kill.
The executor reads the slice and every unit directly in it that has a
`MemoryHigh` of its own — in practice the sessions on the stream — from their
cgroup files every five seconds. A cgroup above its High, or within a
hundredth of it and no less than 32 MiB under it, whose `memory.pressure`
gives `full avg10` of 50 or more four reads in a row, gets
`MemoryHigh=infinity` through `systemctl --user --runtime set-property`; from
there `MemoryMax` decides, and the cgroup either fits and goes on or loses its
biggest process at the Max. One the brake slows while it still pushes pages
out to swap waits on memory a small share of the time and is left alone. Once
the cgroup is under nine tenths of the High it was held to, the executor sets
that High back: the slice's from `AACP_AGENTS_MEMORY_HIGH`, a unit's as it
read it before the lift. Each lift and each return is a line in the executor's
log, and a refused `set-property` is logged once for as long as it is refused.
The executor sets back only what it lifted itself. Restarted while a cgroup is
lifted, it sets the slice up again from the description at its start, but the
unit of a session lives out its run without a High, under the Max it started
with: the executor does not put a High on a unit it does not know it lifted,
and a running session keeps what it was started with.

**Heavy runs wait their turn at the executor.** The ceilings stop a
runaway, but they do not order the runs: sessions that start their tests at
once still fight for one memory, and the run the kernel kills is the one that
crosses its line first, not the one that came last. `aacpanel-exec -heavy
[-mem SIZE] [-name TEXT] -- COMMAND` puts the command in a queue the executor
keeps on `heavy.sock`, next to its own socket. The client holds the
connection while it waits, and a client that goes away — killed, or its
command timed out — takes its place with it. It is told its place at once,
then every fifteen seconds how many are ahead and what the head waits for, and
then that it is admitted: on stderr alone, every line beginning with
`aacpanel-exec -heavy:`, so the output stays the command's.

The queue is strictly in order: only the head is admitted, even while a run
behind it would fit. The price is a small run waiting behind a big one; the
other way, a stream of small runs would hold a big one for ever. The head is
weighed every two seconds and whenever a run joins or leaves, against all of
these at once: fewer than `AACP_HEAVY_SLOTS` runs going (3); the machine's
`MemAvailable`, less what the runs going are still to grow by and less the ask,
at least `AACP_HEAVY_RESERVE` (a fifth of the machine); what the slice holds,
with that growth and the ask, within the `MemoryHigh` the description gives
it; and full `avg10` of `/proc/pressure/memory` under 10 and of
`/proc/pressure/io` under 30. What a run is still to grow by is its ask less
what it holds: a run admitted a moment ago holds nothing yet, and three runs
admitted together, counted by what they hold, would each find the memory of the
others still free. The slice and a run are counted, as `MemAvailable` counts
the machine, by what they hold besides the cache of files: `memory.current`
less the file pages of `memory.stat`, shared memory excepted. The cache of
the files the sessions read fills the slice up to its `MemoryHigh` and stays
there, and the kernel gives it up to a run that grows before it slows
anything; counted whole, the slice would stand at its High for good and no
run would be admitted again. The pressure lines are far above what work that goes on
makes — a full check of this repository beside working sessions keeps memory
at nought and io under 15 — and under what a machine thrashing in swap shows. A
run that names no `-mem` asks for `AACP_HEAVY_MEM` (a tenth of the machine). A
run that asks for more than the slice's `MemoryHigh`, or than the machine less
its reserve, would wait for ever, and is refused at once with exit 125. One
that asks for less, but for more than the slice can give beside what the
sessions in it hold, waits until they hold less.

An admitted run lives in a scope of its own, `aacp-heavy-<n>.scope` in the
agents' slice. The executor asks the user's manager for it with
`StartTransientUnit`, naming the client's pid as the kernel gives it for the
connection, with `MemoryMax` at the ask, `MemorySwapMax` at an eighth of it,
`CPUQuota` at `AACP_HEAVY_CPUS` cores (4) and `OOMPolicy=continue`. The
quota has a price: a full check of this repository, held to four cores, is
throttled in a quarter of its periods and runs a tenth longer. Only the
manager moves a process between cgroups. The executor's namespace
permits writes under its user's manager for sleeping sessions'
`cgroup.freeze` and `memory.reclaim`; other users' cgroups remain read-only.
Once the pid is in the scope, the client closes the connection and becomes the command with `exec`,
so its input, output, directory, environment
with the session bus, signals and exit are the command's own; the run is
killed at its ceiling, not its neighbours, and the scope ends with its last
process. A process the run leaves behind keeps the scope, and the slot, until
it ends. A slot is taken while a scope is: the executor counts the runs going
by the scopes in the slice and reads their asks back from `memory.max`, so its
restart loses the runs waiting, never the runs going, and the clients of the
waiting join the next queue at its end with a line. A run started inside a
heavy run is held already and does not queue: it would wait for the slot the
run around it holds.

The queue never stops a command from running. With no executor to reach, or
a scope the manager would not start, the command runs at once without the
queue's ceilings, said in one line. A command that goes into a container
through `docker exec` gets the queue's order and nothing more: its memory lives
in the container's cgroup and is held by the container's limits. The queue
answers `{"op":"view"}` on its socket with the runs going — scope, name,
directory, ask, what it holds, since when — and the runs waiting in their
order, with what the head waits for; a run the executor admitted before its
last start is known by its scope alone.

Machine shows Heavy runs on the phone and the desktop: occupied slots, the
running scopes and the waiting runs in order, their asks, memory held, elapsed
time and what the first run waits for. The service reads the same queue through
the action socket's read-only `heavy` question with each host poll; the browser
needs no separate poll or host access. An unavailable queue is said there.
Before moving a client into its heavy scope, the executor reads the cgroup of
the peer pid and matches it against live Claude, Gemini (ACP and tmux) and
Codex daemon sessions. Process ancestry distinguishes sessions sharing a tmux
unit; for a Codex daemon unit, the executor walks ancestors up to
`codex app-server`, reads `CODEX_THREAD_ID` via `hostproc` (exposed by the
collector's `PROCESS_VARS`), and attributes the run only when that UUID has a
live Codex state file. Missing `CODEX_THREAD_ID`, an unknown thread or an
ambiguous unit leaves the session name empty. The name stays with the admitted
run until its scope ends or the executor restarts. A session with a waiting run
carries `queued` and its earliest place among the card's existing marks
(matched by session address), while Machine displays the thread title where
available; running runs add no card mark. The queue has no controls on the
screen.

**The host's main session is not closed from the panel, but it is restarted.**
The session living in the home directory is the one the panel itself lives
next to, and it has no close button, just as the panel's own container has no
stop. This applies across Claude, Codex and Gemini (`agy`), excluding helpers
opened through `session_open` even when they run in the home directory. Where
several non-helper sessions live there, the main one is the one under the
name the host gives its main session (`AACP_HOME_SESSION`, matched across
agents and against Codex titles too), and the others
close as any session does; a lone one is the main session whatever its name. The executor tells a Claude session's directory by the link under `/proc`, which
the collector reads for it, as "Three processes" says, and, where that goes
unread, by the directory claude writes into the file of the live session; Codex
threads use their daemon directory, and Gemini sessions use their working
directory. `session.restart` ends a session the gentle way — the same wait for the
transcript — and starts a new one with an empty context, or, asked to go on,
resuming the conversation it closed; the old transcript stays in the archive.
A restart asked to go on may carry the message the session wrote itself to go
on with, and that message comes first in the resumed conversation, in place of
the map's message after a restart, as "A session restarts and closes itself"
says. A session whose working directory belongs to a project
of the map comes back as that project: its launch, its contour, and the
message after a restart as its first — a restart without them would bring it up
in another setup, possibly under another account. It comes back in the
directory it ran in, not in the project's own: a session of a worktree goes on
working in the worktree. A session no project holds
is restarted only if it is the host's main one. The phone's live cards offer
Restart and Close directly, with Restart alone on the main session, Close alone
for codex in tmux and neither for a session outside the panel. Close defaults to
the readiness cycle for mapped Claude and Gemini ACP sessions with panel tools;
the same confirmation offers an immediate close. A finalized, quiet conversation
skips preparation. A project session can also ask for its own restart through
the local listener, naming its conversation. The service coordinates automatic
context restarts separately.

**A conversation is resumed where it ran, with the parameters of the project
it belongs to.** Its transcript is kept by the directory it ran in, so a
session from a worktree or a subdirectory comes back there, not in the
project's own directory. The project is the nearest directory above it that is
in the map, or, for a git worktree kept beside its repository, the project of
the main checkout — the agent reads that off the worktree's `.git` file, since
the service does not see the disk. It reads it for the directories its walk of
the roots finds and for the directory of every live session: the walk stops at
the first directory that looks like a project, and a worktree kept under one —
a folder of worktrees beside the repositories of a contour — is never among its
rows. A directory the snapshot places nowhere is asked about when a session is
opened or resumed there: the agent lists the worktrees of its repository, main
checkout first, so a worktree made a moment ago opens as its project without a
session working in it first. The climb stops below a project root: a
project that is a root itself, like the home directory, holds the machine's own
session, and taking it for the owner of whatever lies under it would start that
in another account.

The map keeps each project's former directories in `previousPaths`. Changing
its path adds the former path without duplicates and removes the new current
path from that list; the API can replace the list with absolute paths. Current
project paths take precedence over all former paths, including for worktrees.
Archive rows, live sessions and other directory lookups use the same rule.
An archive row left unplaced by these directories and its transcript slug
uses the last project recorded for its conversation in `session_living`, if
that project is still in the map. The lookup is one query for all unplaced
conversations on the page, scoped to the host, and applies to Claude and Codex
alike. It needs no worktree left on disk. The census has no expiry; without a
saved row, the conversation stays outside the map.
The archive of one project sends the collector the ownership the service places
rows by: every project's current and former paths, the worktree map, and the
conversations whose last `session_living` record is this project. The collector
applies the same order — current path, owning directory and worktree, former
path, transcript slug, saved project — before pagination, so a conversation of
a worktree, kept on disk or removed, counts in the page and in `total`. Its
string `under`, `underPaths` and `excludePaths` stay alongside `project`: a
collector that does not understand `project` filters by the paths, a service
sending only the paths keeps that behavior with a collector that understands
both. Ownership reads the first `cwd` of each candidate transcript, cached
metadata first; the full parse stays with the returned page. The request is
read to its end, up to 1 MiB. `q` narrows the archive to conversations whose
name holds the text, case aside, before pagination as well.
A resume below a former path replaces that prefix with the current project
path, preserving the relative directory; the executor falls back to the current
project root when that directory is absent. Claude starts there, while Codex
receives it as the `cwd` of `thread/resume`, keeping the thread's own settings
and contour. An ordinary Codex resume leaves its saved directory to the daemon.
Transcripts and rollouts are never rewritten: whoever moves a project directory
also moves its encoded directory under `~/.claude/projects` so Claude can find
the conversation from its new launch directory.

**Kinds are split by intent, not by convenience.** Answering a question and
dismissing a question are different actions, because their consequences differ.
A file is not a field inside a message but a kind of its own: the panel asks the
executor what it can do and greys out buttons from the answer, and a field does
not change that answer — an old executor would accept the request and silently
throw the file away.

**A message is typed into the session, not handed over as a paste.** Claude in
tmux folds a large write into a paste of its own making and marks it in the
transcript as pasted content: what the person at the panel wrote would then
reach the session as quoted data rather than as words addressed to it. So the
executor types — a handful of characters at a time with a pause between the
writes, line breaks as line breaks, and the key that sends the message only at
the end. A line beginning with a bang or a slash goes in as a paste instead: it
is a shell command or a slash command, it arrives the same either way, and a
paste keeps the palette of commands out of it. A line beginning with a hash is
text like any other and is typed. A message ending in an unfinished
`@name` is typed with a space after it, which closes the list of files the Enter
would otherwise pick a row from — a space rather than Esc, because Esc reaches a
session that is working as an interruption of its work.

`session.send` from the composer falls back to the session's message socket
when no terminal is reachable, and reports that the text was sent as a letter
instead of typed. Voice input requires a stream or a reachable terminal and
refuses this fallback: a letter would change the owner's words into another
session's request. The service passes the voice origin to the executor in the
same action request; the device's display name does not select this behavior.

**The list of this machine is shorter than the general one.** The executor says
what it can do here: with no tmux there are no actions over sessions, and the
window ones go away with them; with no terminal invocation template only opening
a window is gone. The button for an action the host does not know greys out and
explains why.

**A new action does not arrive on the host with a rollout of the panel.** The
service travels as an image, the executor as a separate binary that is built by
hand. Until it is rebuilt, the button is there on the phone and the journal says
"unknown action". The rule works both ways: the mismatch is the same whether an
action was added or removed.

---

## Surviving a host reboot

The collector carries the host's `/proc/sys/kernel/random/boot_id` in its
snapshot, beside the timestamp of the session census. The executor reads the
same host file and the host's `/proc/uptime` for its read-only `headroom`
answer. Recovery waits until both identify the same boot and the census is
complete and fresh. The service's container view of proc is not an authority
for the host's boot or uptime: its runtime can substitute files, and a stack
restart must never look like a host reboot.

The service keeps each complete census in `session_living`, separately for
each host boot: the conversation, its name, project and contour, directory,
transport, agent, parent conversation, outside flag, activity (`busy`, `waiting`,
active checklist step, background work names and nullable `shutdown_saved`), pause
alarm and last-seen time. A census marks absent conversations no longer live, so a
deliberate close or restart does not come back. Failed, partial and stale
censuses replace nothing. The metric archive is not used to infer this set.

Recovery claims the new boot in `session_boots` and records its revival list
in `session_revivals` in the same transaction, before any action. The first
known boot only establishes the census and is marked finished at claim time.
Claiming a subsequent boot walks back from the immediately preceding boot
through any unclaimed boots (boots that wrote a census before going down
without reaching recovery) to the closest claimed boot, or the start of history.
Across those walked boots, the latest census row for each conversation decides
its fate: a live row enters the revival list from that boot, while a closed row
excludes it. If that closest claimed boot did not finish recovery,
conversations from its saved revival list with no census row in any of the
walked boots also carry over. Because each boot saves its own revival list at
claim time, a chain of interrupted boots carries unraised conversations forward
while never walking past the closest claimed boot.

Recovery runs in two phases. First, root sessions (those without a parent) of
places with `reviveAtOnce` enabled are resumed right after the claim. Next, if
any sessions remain — all other places and children of immediate roots — the
service releases `pauseMu` and polls the executor's `headroom` until the host's
uptime reaches `AACP_REVIVE_DELAY` (`10m` by default; `0` skips the wait), then
re-evaluates those remaining candidates and resumes them. Before `session.resume`
runs on a conversation, its `session_revivals` row records `attempted_at`. A
service restart during the same unfinished boot does not re-claim the boot;
instead, it continues with `session_revivals` rows whose `attempted_at` is still
null, running the remaining phases without starting any transcript twice. Once
the second phase finishes — whether every conversation came back or some failed
— the service marks the boot finished in `session_boots` and sends one `reboot`
push, clearing carryover so failed conversations remain for a manual resume. If
the host goes down before the second phase completes, unattempted and unraised
conversations carry over to the next boot. Sessions outside the panel, places
with Revive after reboot off, and conversations already live are excluded;
sessions another opened come back with the rest, after their parent. A reused
session name cannot stand in for its previous conversation.

Each conversation goes through `session.resume` and the ordinary action
journal. Claude's comes back without an opening message from the map or a
saved session override. A thread of codex goes on in the daemon of its home,
found by the contour the census keeps for it — the name of its codex home,
not the map's label — and a daemon that is down, as every one is after a
reboot, is started as an open starts it. At most five start together. Another batch waits until every
successfully started member of the previous one appears live in a fresh
census. Host admission reuses the heavy queue's measurements and calculation:
available memory, the agents' slice excluding reclaimable file cache, its
actual MemoryHigh, memory PSI and the allowance still reserved for running
heavy commands. The service gets these measurements through the executor;
it acquires no access to host cgroups or the user's manager.

Recovery limits are service environment parameters, passed by compose from
`.env`: `AACP_REVIVE_RESERVE` keeps 2G available after the new sessions,
`AACP_REVIVE_SESSION_MEMORY` allows 768M per new session,
`AACP_REVIVE_SLICE_PERCENT` admits up to 90 percent of the slice's MemoryHigh,
and `AACP_REVIVE_MEMORY_PSI` requires memory full avg10 below 5 percent.
The heavy queue's I/O pressure gate applies as well. `AACP_REVIVE_DELAY` waits
until host uptime reaches `10m` before the second phase (`0` starts all
sessions at once), `AACP_REVIVE_WAIT` bounds a headroom wait to 5m,
`AACP_REVIVE_ALIVE_WAIT` bounds a census confirmation to 2m, and
`AACP_REVIVE_POLL` is 2s. A timeout stops further batches and reports the
remaining conversations with the reason.

A paused Claude conversation still awake at shutdown is recovered as live work;
its pause and deadline remain in the panel's database. Recovery leaves that
record in place, and the sleeper puts it to sleep once its turn and background
work end. A sleeping conversation is excluded even if the last host census
still showed its process: only the panel's deadline timer or an explicit wake-up
selects it. A saved process alarm without a panel record is restored through
`project.pause`, becoming a service pause for Claude; an expired one receives
Continue. The ordinary pause action and journal cover these deliveries.

Once `session.resume` confirms a conversation is live and pause restoration does
not handle it, reboot recovery sends a `<panel-message from="reboot recovery">`
continuation through `session.send` and the ordinary journal when the last census
recorded `busy`, non-empty `work`, or a `shutdown_saved` state, naming the
interruption time (`seen_at`), cause, active checklist step and lost background
commands, agents or terminals. Quiet conversations and conversations marked `waiting`
on an ask or permission receive no message. Launchers pass `<panel-message>`
envelopes through verbatim without double-wrapping or keeping them in `Launched`.

### Planned host shutdown (`host.shutdown`)

Before a planned host shutdown, either a tap on **Shut down all** in the Machine
view or a host script calling `POST /api/actions` with `{"kind":"host.shutdown","target":"host","params":{"minutes":N,"wait":true}}`
(where `minutes` defaults to 5) notifies every active non-sleeping panel session
mid-turn with a `<panel-message from="host shutdown">` instruction to save notes,
stop background work, and call `session_ready`. `GET /api/shutdown` and the
`shutdown` field on `/api/host` report live progress, and `{"cancel":true}` stops
waiting cleanly.

Calls to `session_ready` for tracked conversations record readiness in memory
for the active shutdown (even when arriving after the deadline before poweroff)
and complete early when every target finishes. One minute before the deadline
(or halfway through a 1-minute countdown), any session still unready receives
`session.stop` followed by a final urgent `<panel-message from="host shutdown">`
warning in a new turn. When all targets finish or the deadline expires, the
service records the final census (`keepLiving`), stamps `shutdown_saved` (`true`
or `false`) per conversation in `session_living`, preserves those marks across
subsequent periodic ticks on the same boot, and returns a summary (`allReady`,
`ready`, `unfinished`, `detail`).

One push reports the revived count and the conversations left behind after
recovery finishes. Its `reboot` kind follows each device's push preferences
(`push_prefs_device`) and can be disabled on the Notifications screen. A manual archive resume also consults the saved
census: a child keeps its parent when that conversation is live, using the
same parent parameter and host records as an ordinary child launch. A missing
parent is named in the action's result and the child starts on its own.

## Observers and alarms

A session that waits on something outside it — a CI run, a deploy, a log, a
build through the night — has ways of its own to wait, and the process of the
session holds each of them: a background shell or a Monitor of claude has a
ceiling on how long it lives, and a restart of the session ends it. An
**observer** is held by the host. The session hands the panel a command with
`observer_start`; the executor runs it in a transient unit of the user's
manager, reads what it prints and wakes the session with a letter — on every
line, on a line a pattern finds, or only at the end — and at the end of the
command whatever was chosen, since a session waiting for a line of a command
that died would wait for good. Lines that come within the seconds the session
names of the first one go in one letter, so a burst is one wake and the session
is woken no more often than that. `observer_list`, `observer_tail` and
`observer_stop` read and end the observers of the session that calls them and
no other's. The words are the panel's own: a project may keep watchers of its
own under another word, and the two stand side by side.

**Only a session starts an observer.** The panel's server under the session
reaches the executor on a socket of its own, `aacpanel-observers/sock` in the
runtime directory, not in the directory mounted into the service's container:
an observer runs any command, and through the action socket the service would
run any command too. The runtime directory is `$XDG_RUNTIME_DIR`, or the
user's own `/run/user/<uid>` when the variable is not set: codex starts its MCP
servers with a short list of variables, without this one, and a server that
fell back to the temporary directory would dial where the executor does not
listen. The executor's own socket and the holders of the stream are found by
the same rule. The server names the session it serves — the conversation
and the process of its claude, the thread of a codex — and the executor takes
that only for a live session it finds itself. The start is not allowed without
asking: it runs a command on the host, and claude asks the person first as it
asks before a command of the shell. The list, the tail and the stop touch only
what the session started and are allowed.
The action journal names the session and its observer's name, command and
directory, or its alarm's name and first ring and period. The session's MCP
server records a successful start through `/api/actions` as `observer.start`
or `alarm.set` without execution: recording travels beside the private start
so the service gains no way to run its command.

**An observer runs in a unit of its own, and outlives the executor.** The unit
runs the executor's own binary in its observing mode, which runs the command
with `sh -c` in the directory the session named, with nothing on its input,
with the session's PATH — the tools the session reaches by name — and with no
other part of the session's environment: a token the session holds in a
variable stays out of a unit and off the disk. It writes what the command
prints into the log of the observer and, when the command ends, how it ended:
the code, the signal, or the memory ceiling, which the memory controller of
the unit counts. Everything of one observer lies in a directory of its own
under `~/.local/state/aacpanel/observers/` (`$XDG_STATE_HOME` moves it): what
it was asked, whose it is, how far its log is read, the log and the end. An
executor started again takes the directories back and reads on from where the
last one stopped: a line the last one woke the session for wakes it no second
time, and a line printed while no executor ran wakes it now. What is read is
kept as read only once its wake went, so a crash between the two costs a
second letter, never a lost one. A unit no directory names is stopped.

**The ceilings are the session's own, idle.** A session on the stream that
waits holds 260 to 320 MB in its claude and 470 MB and more with its MCP
servers, and spends 0.3 to 0.7 per cent of one core, about 3 per cent at work.
An observer is a watcher and gets no more: `MemoryMax=384M` with no swap,
`CPUQuota=5%`, niceness 10, and the cores of every unit of the executor
(`AACP_CORES`), the system's choice where the description names none. A
command that polls every few seconds runs at its pace; a loop that runs away
gets a twentieth of a core. A session keeps five observers, the host twenty,
and the log of one is two files of a megabyte — the full one is moved aside
and the one before it goes — so the observers of the host never write more
than forty megabytes, and that goes with them.

**A wake is a letter, not the person's words.** On the stream it goes through
the holder, which writes it to claude as a message whose origin is another
session, with the text in the envelope claude reads a letter in, signed by the
observer and with no address to answer to; claude frames it for its model as a
letter and keeps it for the end of a turn that runs. A letter that names no
permission class of its sender is held for the person by a session that runs
without prompts, and nobody is there to let it through, so the holder names
the session's own class — bypass for one that runs tools without asking, plan
mode entered from it among them, prompting otherwise. A thread of codex gets it
through its daemon, as a letter of another session goes: into the turn that
runs, and as a turn of its own on a free thread. **In tmux the letter is typed
into the composer**, with its origin written before the envelope so the model
knows the person did not type it. Control characters in command output are
written as visible escapes so a log cannot become terminal keys. The executor
uses the composer's typing path and its decision about which screen owns the
keyboard. It reads the pane before every write, including clearing the line
and pressing Enter after the text:
an open permission, selector, question or plan approval gets no keys. An
unreadable screen is refused too. A refusal follows the keeper's existing
failed-wake path: the wake stays pending, each failure spends an attempt, and
after ten failed attempts its lines or ring are dropped with a log entry. A
session on the stream whose holder cannot take letters is refused at the
start; restarting the session brings a holder that can.

**An observer ends with the session that started it, except on a same-conversation restart.** It belongs to the
process of a claude or agy session, by its pid and the start of it, and to the thread of a
codex; the executor looks at every observer each second, and three looks in a
row that find its session gone stop the unit and take its directory away.
That rule holds for a close, a clean restart, the restart
past the context cap, a move between tmux and the stream, a holder that died —
each leaves no process or stream holder, or another process under the name —
and a thread the panel closed or its daemon let go. A session started anew
knows nothing of what the one before it waited for, and a command nobody waits
on is a process left on the host. A restart that continues the same conversation
marks its observers and alarms for handoff before closing the process, rolling
the mark back if closing or launching fails. While marked, the observer's unit
keeps running, wakes wait without dropping, and the replacement process takes
ownership as soon as it comes up (bounded by a five-minute safety timeout if the
executor itself exits mid-restart). A thread of codex whose daemon is down cannot
be told from one that is gone, so its observers wait for at most one hour. The first look
that reaches that limit stops them and records why in the executor's journal.
The start of the absence is kept on disk: restarting the executor does not
renew the hour. A daemon that answers again clears the deadline; until it
answers, wakes wait without spending delivery attempts.

**An alarm is a moment to be woken at.** A session that has to come back to
something later — a run to look at in ten minutes, a queue to look at every
half hour — sets an **alarm** with `alarm_set`: once, at a span from now, a
time of the day on the host's clock or a moment in RFC 3339, or every so long.
An alarm runs no command, so it has no unit: the executor holds it itself and
rings it from the same look that reads the logs of the observers, once a
second, with the same letter, signed by the alarm and carrying the note the
session left itself. `alarm_list` and `alarm_cancel` read and end the alarms
of the session that calls them and no other's. The three go through the
observers' socket and the same check of the caller — a session on the stream,
one in tmux or a thread of codex, with an old stream holder refused — and are
allowed without asking: they run nothing and touch only what the session set.
The same composer check and failed-wake retries govern a ring typed into tmux.

**An alarm outlives the executor and Claude's panel sleep.** Each alarm is a file
under `~/.local/state/aacpanel/alarms/`, beside the directories of the
observers: whose it is, its note, its span and the moment of its next ring,
written again after every ring. An executor started again reads the files
back; a ring that came due while no executor ran comes once, at its first
look, and its letter says it is late and when it was due. A repeat skips the
rings it missed rather than making them up, and keeps its beat. A crash
between a ring and its record costs a second letter, never a lost one. The
owner is the observers' owner — the process of a claude or agy session by its pid and the
start of it, the thread of a codex — and the same three looks that find it
gone take its alarms away, so an ordinary close, a clean restart and the restart
past the context cap end every alarm of the session. A restart continuing the
same conversation preserves alarms by the same handoff mark as observers,
separate from panel sleep so sleep reconciliation never cancels an alarm mid-restart. Sleep marks its alarms
on disk before freezing or closing the process.
Thaw clears the mark for the same owner after the kernel confirms it awake.
After a sleep close, they wait without ringing or expiring until a new live
Claude process runs the same conversation, then persist its pid, process
start and transport and clear the sleep mark before
ringing. An overdue ring follows the same late-delivery and repeat rhythm
rules as an executor outage. Sleeping alarms share one census read every five
seconds, resolving only their conversations; each alarm uses that look's map
instead of scanning the session files itself. A person's one turn followed by
sleep uses the same mark again; Continue and deadline wakes preserve the alarms too. The
price: a resume after an ordinary close still sets its alarms anew, while
sleep needs the service to wake the conversation and reconcile abandoned
sleeping alarms. Codex alarms keep their thread ownership. A thread whose
daemon is not read yet is not rung until it is, and its alarms are removed
with a line in the executor's journal after the same one-hour limit.

**An alarm is bounded so a session cannot spam itself.** A repeat is a minute
apart at least: a ring is a turn of the session's model, and a session that
has to look more often wants an observer of a command that looks for it. A
first ring is a week ahead at most, past which a moment is a slip of the
date. A session keeps ten alarms, the host a hundred.

**The person sees them where the session's background work is.** The
collector reads the directories of the observers and the files of the alarms
— the executor's own, kept by the conversation they belong to — into the state
of the conversation and the row of its session, as it reads a checklist: the
service learns of them from the collector and gets nothing that starts a
command. The list behind the clock chip holds them beside the session's own
shells, watches and alarms: an observer with its command, what of it wakes
the session, when it last did, how its command ended; an alarm with its note,
when it rings next and every how long. A tap on an observer opens the end of
its log, read by the collector for that conversation alone. The chip and the
card of the session count the observers whose command runs and the alarms
among the background tasks, under names of their own in the snapshot. A
restart and a close wait for an observer whose command runs, as for the
session's own work: the session started it to hear how that command ends, and
the restart would end it halfway. The context cycle asks the session to stop it
cleanly; its reminder permits a forced restart after five minutes. An alarm
runs nothing and is not waited for. A press ends one through an action of the executor,
`observer.stop` or `alarm.cancel`, by the id the collector read it under and
only for the conversation of the session the action names. The session gets
one letter saying which observer was stopped or which alarm was cancelled
from the panel, through the same path as a wake. A stop by the session's own
tool sends no letter. A tmux dialog, an old holder or a failed delivery still
leaves the work ended; the action's answer says the session was not notified.
A thread of codex has the same list behind a chip of its own, shown while it
has something to list.

---

## Data

Persistent host paths are resolved by `internal/hostpaths` and its collector
mirror, `agent/paths.py`. `$AACP_ROOT` (`~/.aacpanel` by default) holds the
panel's configuration and the homes of the working contours, nothing else. A
`layout` file containing `1` there puts the host description in
`config/host/host.env`, the TLS answers in
`config/tls/lan-tls.json` and lego's account and certificates in
`config/lego/`; without the marker they stay in the host state directory and
`$XDG_CONFIG_HOME/aacpanel`. A directory per consumer: the container mounts
`config/host` alone, read-only, and the TLS answers and the ACME account never
enter it. Everything else has one place in either layout: the host state
(`/var/lib/aacpanel`), the executor's and the stream's state under
`$XDG_STATE_HOME`, the files from the phone, the caches, the installer's record
and `~/bin/aacpanel-exec`. Explicit path variables (`AACP_STATE_DIR`,
`AACP_HOSTCFG`, `AACP_FILES`, `AACP_INSTALL_CACHE`) take precedence in either
layout. Runtime sockets stay under `/run`, and session temporary directories
and agent homes stay separate. The executor resolves chain log paths and
returns them with its captures, so the container needs no access to the
owner's home or marker.

**A working contour keeps a home per account and shares all but the sign-in**
(`internal/contourhome`). The accounts of one agent in a contour lie in
`contours/<contour>/<agent>/` of the root: `shared/` holds what they share —
projects, sessions, plugins, skills, `settings.json`, `CLAUDE.md`, history —
and `accounts/<account>/` is an account's home, made for the user alone: what
the agent keeps for an account of its own, and a link to every other entry of
`shared/` (a shadow of it, `internal/shadow`). One table names
the own entries by agent. For claude: the sign-in `.credentials.json`,
`.claude.json`, the policies of the account it fetches — `remote-settings.json`
and `policy-limits.json` with their signatures and stamps — the
`rate-limits.json` of the status line, `backups/`, and what the daemon of
`claude --bg` keeps: `daemon/` with its key and roster, `daemon.log`,
`jobs/`, the background sessions it starts again, `daemon.json`, the
workers it runs, and `daemon.lock` and `daemon.status.json` of its
supervisor, since two daemons on one roster take each other's sessions, on
one `daemon.json` run each worker twice, and on one lock stand for each
other. For codex: `auth.json`, `auth.lock`, the
daemon's `app-server-*` and `ipc/`, since two daemons on one control socket
take each other's clients. For agy, everything: its home is the whole of its
data directory, which agy is handed by `--gemini_dir` (`--gemini-dir` of `agy
acp`) with `HOME` the person's, and none of it is shared — its conversations
are SQLite databases, whose journals lie beside the path a database is opened
by, so two homes opening one through links would write two journals of it.
agy's sign-in is the host's, in the Secret Service of the desktop, and in no
home: every home of agy runs on it. A file written through a temporary
and a rename is a pattern that takes the temporary too, else a guard in the
middle of the write would carry the temporary off. The personal contour —
`~/.claude`, `~/.codex`, `~/.gemini` — is not laid out this way.

**The guard brings a drifted account back.** A file an agent writes through a
temporary and a rename replaces the link with a file of the account's, and
codex makes `plugins/` a directory of the account's: the account drifts apart
without a word. The guard links what `shared/` gained, takes out a link whose
entry left it, and settles what the agent wrote over a link: a copy equal to
the shared one goes, one `shared/` lacks moves there, and of two that differ the
newer by modification time becomes the shared one and the other is kept in
`detached/<account>/<path>.<stamp>`; a directory merges entry by entry the same
way, then becomes a link. The journals — claude's `history.jsonl`, codex's
`session_index.jsonl` and `history.jsonl` — are in `shared/` before any
start, empty if need be, so no account starts a copy of its own; a copy of
codex's an account has anyway waits while its daemon runs, then
`session_index.jsonl` merges line by line, and a `history.jsonl`, which both
agents trim, is settled as any file. A link leading
anywhere else stays and is named.
Nothing is removed unless an equal copy is in `shared/` or the backup, a move
never replaces anything but a shared copy already kept, the account's copy
leaves its name for `detached/` before it is compared, so a write of the agent
meanwhile stays where it lies for the next guard, guards of one agent take
turns, the guard writes in the agent's directory of the contour alone, and
a guard run again does nothing. It returns what it linked, took back into
`shared/`, sent to the backup and left alone; the journal line and the
notification are its caller's.

**The panel is wired into `shared/` as the installer wires the contours.** A
make of an account (`account.make`) wires the panel into what the accounts of
its agent share before the home is made, so the home links it at once, with the
installer's own functions and the wiring the install put into the contours the
host lists: the kit their claude settings carry, read as an update of the
install reads it (`install.WiredKit`) — and where they carry none, as on a host
that does not serve claude, the kit the `hooks.json` of the codex homes it
lists carry, read the same way — the executor of the host and its state
directory. claude's `shared/settings.json` gets the hooks, the status line and
the rules (`install.Wire`); codex's `shared/hooks.json` and `config.toml` the
hooks and the panel's server (`install.WireCodex`, `install.WireCodexServer`),
and the trust of the hooks at the path of every home of the agent
(`install.TrustCodexHooks`): codex keys the trust of a hook by the path it
reads the `hooks.json` at, links and all, so one trusted at `shared/` is
untrusted in every home. agy's accounts share nothing, so the panel's server,
the allow rules of its tools and its group of hooks go into the files of every
home of agy, by the functions that wire `~/.gemini`. A file is written through
a temporary beside `shared/`, never in it, since a guard of another account
links whatever it finds there. `.claude.json` is an account's own, so a claude home gets the
panel's server by `claude mcp add` of the real claude with the home as
`CLAUDE_CONFIG_DIR`, as the installer gives it to the accounts it wires; a
server of another path is taken out first. A file or a home that holds what
the wiring wants is left alone, the person's own entries stay, and a guard
after has nothing to do. A host whose homes carry no question relay gets
nothing wired in a working contour either. The `hooks.json` of `shared/` names
`shared/` as the home that installed it; a hook that finds no row of its
thread falls back to that, not to the thread's own `CODEX_HOME`. The wiring of
`shared/` is the installer's code (`install.WireShared`), so an update of the
install wires every working contour again with the kit of the run, and the
server in every home of claude by its own `claude mcp add`; a kit changed
reaches the contours at once, not with their next account. The installer gives
a home of an account its server and takes it out with claude's own program,
`~/.local/bin/claude` (`install.NativeClaude`), as the executor does, never
with the claude of the install or of PATH: a wrapper may drop
`CLAUDE_CONFIG_DIR`, and the server would land in the personal `~/.claude.json`
without a word; without that program a home gets no server and the run says
why. Uninstall that leaves `contours/` takes the panel out of every `shared/` —
hooks, status line, rules, the trust at every home and at the old place of a
home moved there, the server — and out of every home of agy, and the server
out of every home of claude by `claude mcp remove`, the person's entries
staying: a session of a contour left
would otherwise run the hooks of an executor that is gone. The wiring the
install recorded at the old place of a moved home is left to that: written
through the link, a file would replace a link of the account's home. Uninstall
that deletes `contours/` takes the links at the old places with it. Nothing of
the contours is in the manifest but the moves of homes into them; both find
them on the disk.

**An account is signed in from a terminal of the panel** (`account.login`). The
executor opens a terminal of the panel in the home of the account — one there,
under its own root and no link out of it; a sign-in makes none — running the
real program of the agent with the home as its configuration directory, never
a wrapper from PATH, which may pick another account: `claude auth login` with
`CLAUDE_CONFIG_DIR`, `codex login --device-auth` with `CODEX_HOME`, whose code
from another device suits a phone. The terminal reads the person's keys, where
a command of a step reads nothing: claude waits for the code its page gives.
Whether a home is signed in is read off it without the tokens
(`contourhome.SignIn`, and the collector's python by the same table of cases):
claude's is the claude.ai sign-in of `.credentials.json`, and who signed in the
e-mail `.claude.json` keeps of the account; codex's is its `auth.json`, and
codex names nobody without reading the tokens — `codex login status` says only
how. agy has no sign-in of a home: every home of agy runs on the host's, so a
sign-in of an agy account opens no terminal and says to start agy on the
desktop, and a home of agy is signed in as the last poll of agy's quota found
the host — not known before the first. `account.drop`, `account.guard` and
`account.make` say it (`signedIn`, `who`), and nothing of a token is in their
answer.

**The service has the homes guarded.** A start on an account guards its home;
an account nobody starts on would keep its drift, so the service asks the
executor to guard the home of every account of the map, claude's and codex's
(`account.guard`) as it starts and every 15 minutes after — the executor never
writes to the service. A guard that brought entries back into `shared/` or kept
a copy aside is a line of the journal of actions, by `panel guard`, naming the
entries and the directory the copies lie in, and a push of its own kind
(`account`), which the person may turn off; a start that found its home drifted
says it the same way. A home that is not there is a line and no push, and the
guard makes none; it is said once until the home is back, and once more
after the service starts again. A home in line says nothing.

**The task registry belongs to mapped projects in Postgres.** Task numbers
are local to each project and survive import unchanged. Each project has one
writer: cctm files by default, or the panel. The panel mirrors file projects
at startup, every five minutes and on `aacpanel-exec task import`; it never
imports tasks or handoffs into a project it writes. The collector reads bounded
pages over `chat.sock`, resolving linked worktrees to their common repository.
Only mapped paths are read, and the current map path is checked under the same
project lock that protects writes. `aacpanel-exec task switch <project-id>`
performs a final complete import and changes the writer in one transaction.
An absent handoff directory is an empty handoff listing. An unreadable file
or directory, or an incomplete task listing, refuses the switch; the CLI offers
no reverse switch. The command is explicit and installation switches nothing.

Removing a mapped project whose writer is the panel is refused while it holds
tasks or handoffs, including closed tasks and source records marked deleted.
A database trigger protects direct deletion and removal through a group or
contour; the map reports the project's name and registry counts, and the
transaction leaves both the map and its journal untouched. The map's undo
restores no registry data. Empty panel projects and file projects can be removed;
file projects lose only their imported database copies.

Tasks and project handoffs retain their original JSON text and parsed source,
including unknown fields. Imported body sections render to Markdown in a fixed
order; unknown sections follow in lexical order. The external source field is
kept intact: cctm's native `{session,id}` binding is not an issue link. Issue
numbers in titles, tags, `refs.jira` or explicit external link fields are indexed
separately; a task naming several issues appears in each issue's report group.

Imported events contain only the source's creation, update and closure dates
and recorded session ids. Dates carry `precision: date`; no time or intermediate
status history is invented. A status transition observed between imports is
recorded only when the source has an update date. Source facts are deduplicated
by source key. Deleted source tasks and handoffs are marked; unreadable files
or incomplete listings cannot mark them deleted. Panel edits record their actual
time with `precision: instant`, kind, changed fields, conversation and session
name; the person's CLI records `person`. A project row lock serializes imports,
writer switching, edits and handoffs, and assigns consecutive task numbers even
when agents create work concurrently. Markdown appends a named section by
default; explicit replacement can replace the whole body, including clearing it.
Closing records the author and time, and reopening clears the closure fields.

The executor's task CLI and MCP server use only the service's local HTTP
listener, never Postgres. `task list|show|next|create|update|close|reopen|note`
and `handoff latest|show|write` expose the same registry operations. Writes name
`-project <id>` or an agent's `-conversation <id>`; `-body-file <path>`,
`-body-file -` or `-stdin` explicitly supplies markdown, so a body is never read
implicitly or discarded. `next` excludes tasks with unfinished or missing
blockers and orders work by priority, position and number. File projects refuse
panel writes and continue using cctm.

When cc-task-manager is enabled in any Claude account, installation puts a
`cctm` symlink beside `aacpanel-exec`, ahead of the plugin's directory on PATH.
The executor called by that name asks the local-only `POST /api/tasks/writer`
for the project owning its current directory, using the map's directory and
worktree resolution. Panel projects refuse the plugin command and point to
`task_*`/`handoff_*` tools or the executor's task and handoff CLI, so habitual
file writes cannot silently disappear from the registry. File projects and
unmapped directories exec the next real `cctm` on PATH with the caller's
arguments, streams and exit status; names resolving to the executor are skipped
to avoid recursion. An unavailable service falls back to the real plugin.
Without that plugin the command refuses with the panel instructions, or reports
that the panel did not answer and nothing was written. Installation leaves an
unrelated `cctm` file in place and reports that it cannot guard the registry.

Only sessions in panel-written projects see `task_list`, `task_show`,
`task_create`, `task_update`, `handoff_write` and `handoff_read`. A Claude binding
or a Codex server's starting directory selects that set at the handshake;
an unavailable service leaves the ordinary set until reconnect. Calls carry the
bound conversation, and the service derives its current project and author
from the live snapshot, refusing a caller naming a different project. The
account-wide tool permissions and server instructions for file projects keep
their ordinary set. A handoff records title, markdown and the next step; its
created, closed and touched task lists come from that conversation's events
since its previous handoff, rather than an agent's supplied lists. Reads select
the latest project handoff or an explicit key.

MCP task lists and write replies contain task summaries; only `task_show`
includes the task's Markdown, with event summaries and handoff keys. Event
summaries retain status transitions and changed fields without body text.
Handoff reads and writes return Markdown once and grouped task numbers. Source
records and screen attribution stay in the HTTP and CLI replies, so large
documents do not multiply in an agent's context.

The installed `aacpanel-exec hook task-context` runs on `SessionStart` for
Claude and Codex with Panel tools. It supplies the latest project handoff,
its task groups and next step, then the first ten open tasks ordered by priority,
position and number. Full handoff markdown stays behind `handoff_read`, so a
long document does not crowd the queue out of the client's start context. No
registry context is added for cctm projects or an unavailable service, so file
projects keep their own start hook. Claude also receives the compiled-in Panel
tools guide on startup, resume, compact and clear, even when the registry
request fails or times out; a Gemini session receives the guide of its own
tools the same way, and Codex receives only the registry context.
Period reads use a half-open interval, include all event kinds and paginate tasks before grouping
them by issue. Reads and filters are under `/api/tasks`, task details under
`/api/projects/{id}/tasks/{number}`, and period reads under `/api/tasks/period`;
explicit import and registry operations are local-only.

The phone's contour toolbar opens a task layer whose board carries summaries;
documents load when a task is opened. An open task is in work after an event
within seventy-two hours or while a fresh live conversation holds it, by its
recorded session id or a shared issue key. Issue keys in named conversations
use the same server rule as task fields. The archive is asked only for the
recorded participant ids, including short prefixes, and conversations with a
known name fold together; a name guessed from a directory is not attribution.
Live issue sessions with no matching registry task stand in a separate block.

**Period reports are summarized by Claude on the contour's account.** The
service reads all registry events in the half-open period in one ordered query,
groups them by external issue and sends their titles, status changes, notes and
recorded authors as data. The language comes from `AACP_LANG` in the mounted
host description, with Russian as the fallback for an unspecified language.
Body changes carry the appended text, falling back to the last Markdown section
or the start of a replacement body. Each issue group lists task headers once
with their events; events carry their kind, time, author name and changes, with
status transitions recorded only when the status changes. Excerpts are limited
to 800 runes, then 300, then 100, then omitted to fit the grouped records into
240 KiB; only records that exceed
that budget without body text refuse the period. The cache fingerprint uses the
complete recorded facts independently of these excerpts.
`GET /api/tasks/summary` reads the cache; `POST` goes through the action gate and
journal as `task.summary`. A SHA-256 fingerprint covers the complete event records;
the database keys the text, model and generation time by contour, period and
fingerprint. Changed records make the cached answer unavailable, and an event
arriving during generation refuses the stale answer. Empty periods start no run.

The executor passes a mapped project of the contour to the same launcher and
`systemd-run` environment path as session starts. Its working directory is that
project: a contour's wrapper may select the account by directory and remove
`CLAUDE_CONFIG_DIR`, so running from the executor's directory would charge the
wrong account. The print run uses `--no-session-persistence`; a service answer
must never appear in the project's conversation archive. Tools, MCP, slash
commands and hooks are disabled, and a replacement system prompt treats the
events as records. The run is limited to two minutes, one turn, 4096 output
tokens and 64 KiB of text. The unit has the same lifetime limit and kills its
whole unit. `AACP_TASK_SUMMARY_MODEL` selects the model of a summary by Claude,
with `sonnet` as the default; no live session is opened or reused.

Postgres in a container of its own, not lodged inside somebody else's: the panel
must not fall together with a neighbouring project's database, and the other way
round. The port is not published outwards — only the service reaches it, and
only over the compose network.

**Metrics are partitioned.** Raw measurements are written in batches, rollups
count the minute and the hour, retention detaches a whole partition and drops it
— deleting a file instead of churning through a table. Retention periods live as
a row in the database and are changed with an `UPDATE`, without rebuilding the
image.

**The history is written per container, never per process.** A process comes and
goes in seconds and its command line is a column of its own every time: kept in
the database it would grow rows nothing ever reads back. So a screen asking who
is eating the machine holds two kinds of row at once — a container measured over
the period, a process measured this second, straight from the snapshot — and it
says which is which, because one of them has no past to show.

**The schema travels with the service.** Migrations are applied when the image
starts. The database logs the number of every file it has run, and a file whose
number is logged is never run again or compared with anything: a change of
schema is always a new file, and an edit to an applied one reaches only the
databases set up after it. A logged number with no file — removed from the tree,
or a database newer than the binary — is named in the log and stops nothing. A
number logged under another name than its file's was reused: the log says so,
and the file does not run. That is why the number of a removed file is retired
for good.

**Two roles.** The service works under the application role: it has neither DDL
nor `TRUNCATE`, and on the journal table only `INSERT`, `SELECT` and `UPDATE` of
the outcome columns. The journal is kept immutable by triggers and for a year:
retention deletes older records under the schema owner, and the trigger names
the same term and refuses a younger one to everybody. Still, triggers do
not hold the table owner — it will take them off with a single command. That is
why DDL goes through a second connection under the schema owner, and user input
never gets in there.

**Grants are issued by the service at startup, not by a migration.** A migration
is applied once in the life of a database: a role created after the roll-out
would never have got anything. The grant step comes after the migrations, every
time, and brings the role's rights to the set declared in the code. Through
the owner connection it also creates the role or updates its LOGIN/password
from the working DSN, before opening the application pool. The password is
prepared as a SCRAM verifier in Go so plaintext cannot reach SQL logs; the
verifier travels in a transaction-local setting and leaves the connection at
commit or rollback. Both steps leave an owner used as the working role alone.

**What the panel watches is a config, not a seed.** The alert rules and the
probes the container runs live in `internal/watchcfg/config.yaml`, built into
the binary beside the migrations. At startup the service brings the database to
that file: a record is created or updated, and one that has lost its entry there
is disabled. Changing a threshold or a wording costs a line and a rebuild, where
a seed in a migration would cost a new migration every time. Provider probes
may name an `agent` (`claude`, `codex`, `agy`); `watchcfg.Apply` disables any
probe whose agent is left out of `AACP_AGENTS` while keeping its history, and
an empty value leaves all of them enabled.

Records are matched by a key, not by a name. The name is a label on the screen
and is free to change; the key is the identity and outlives every rename, which
is what keeps a rule's alerts attached to it. Nothing outside the file is
deleted, either: alerts reference their rule with `ON DELETE CASCADE`, so a rule
that leaves the config is switched off and its history stays.

Probes have a second source and the config does not reach it. The ones the
collector on the host sends arrive by name, carry no key, and are neither
updated nor disabled by the synchronisation.

Only the service writes to the database. The executor does not reach it at all.

**The install keeps its own account, apart from the panel's data.** The
installer's manifest — a line a change to the machine, written before the
change — the journals of its runs and the copies of the files it changed lie in
`${XDG_STATE_HOME:-~/.local/state}/aacpanel-install`, and uninstall takes back
what the manifest lists. Once compose has switched containers, an update
removes the untagged images it replaced: the local build and pulls owned by
the manifest. Pulls present before installation stay outside that ownership.
Uninstall also recovers untagged builds whose Compose project and service
labels both identify the panel. A tag or any container keeps an image in
place; deletion never forces or prunes parent images. Unidentified dangling
images stay, with one count and a command to list them in the report.
Uninstall ignores images labelled for other Compose projects or services.
Panel images that could not be removed are named individually with their
removal commands. The executor's state beside it, in
`~/.local/state/aacpanel`, is the panel's and none of the installer's. A fresh
install creates the configuration directories as the user and publishes the
layout marker after them, before a host process starts; its uninstall walks
the manifest back as any other and then removes `~/.aacpanel` whole — only with
the marker in it. An `AACP_ROOT` that names the home or a directory above it
is refused by the install before anything is made there, and never removed.
An install without the marker keeps its configuration where it was until the
person moves it with `./install.sh migrate`: the move is computed from the
two layouts, leaves links at the old places, writes the marker last and can
be rolled back from the manifest until `migrate finish` takes the links away;
rollback refuses before changing anything while `claude` or `codex` working
contours or `contour apply` moves remain under the root.

A home of a contour the host lists — a claude configuration directory or a
codex home, not the personal one — moves into the root with `./install.sh
contour` (`install.ContourSteps`): renamed on its own file system into
`contours/<contour>/<agent>/shared/`, never copied, while no process names it
in `CLAUDE_CONFIG_DIR` or `CODEX_HOME` or holds a file of it open; the first
account's own entries move from there into its home
(`contourhome.Adopt`), and the old place becomes a link to that home, so a
start by hand, a wrapper and the links of other homes into it — a codex
`auth.json` shared by a link — go on working. The contour is the map's
contour of the home, the account is named by the person; host.env lists the
home no more, a copy kept first, and the wrapper's registry is its owner's to
change. The panel is wired into `shared/`, the executor and the collector
restart, and the map gets the account, bound at the contour, through the
local listener. A rollback, while the contour has no other account, walks the
record back (`contourhome.Release`): the account off the map, host.env and the
files of `shared/` the wiring rewrote from their copies while they hold what
the move wrote, and the home back at its place.

---

## Collection

The collector reads `/proc` and the agents' transcripts and writes a snapshot:
load, disks, network, processes, live sessions with how full their context is,
port checks.

**A Codex card names the contour owning its auth file.** Homes can share an
account through symlinks: the collector resolves the home's `auth.json` and
names the contour of the directory that holds the real file. It reads only
the path, never the credentials. The session's `account` carries that contour
and its codex home so the screen can use the profile map's label even when
the thread runs in another contour. A missing file or a broken link leaves
the badge absent.

**A Claude card can name the token owner recorded by a wrapper.** With `AACP_TOKEN_OWNERS_DIR` set, the collector reads `<pid>.json` (`pid`, `procStart`, `profile`, `owner`), checks the pid and its start against `/proc/<pid>/stat`, and maps the owner through the contour registry; absent, invalid or stale marks leave the config directory's badge, and an empty parameter disables the lookup.

**The host finds the homes of accounts on disk.** On a root of the panel's own,
every `contours/<contour>/claude/accounts/<account>` is a configuration
directory of contour `<contour>`, after those of the contours the host lists, by
contour and account, and every `contours/<contour>/codex/accounts/<account>` a
codex home of contour `<contour>`, after the homes the host lists; anything under
`contours/<contour>/` is that contour's before the registry is asked
(`internal/contours`, `agent/contours.py`, one table of cases for both).
`shared/` is none: no session starts on it, and no daemon runs on it. The host
does not read the map. The pairing of codex homes, the codex home of a project
bound to no account and the check of a start outside a router's route count the
listed contours and homes alone. The accounts of a contour share `projects/`
and `sessions/` through links, and codex's their database: the collector, the
archive, the usage scan and the executor's list of live sessions take each
directory and database once, by its real path, under the first configuration
directory leading to it, and the collector and the executor give a live session
there to the account its own `CLAUDE_CONFIG_DIR` names, as the panel's server
places it. A codex thread on the home of an account carries that home as its
configuration directory. The service tells the contour of a session on an
account by the names in the path of its home: the sessions of a contour, the
key that quiets its pushes, the launch values of a revival and of a parent's
question. The contours the collector
describes are the listed ones, so the map takes no new contour from a home.

**The host serves the agents the install chose.** `AACP_AGENTS` in host.env
names them, joined by commas as `--agents` takes them, and the installer
writes it on every run. Every list of an agent's contours and homes asks it
first (`contours.Serves`, `agent/contours.py` `served`, one table of cases for
both): an agent left out has no contour or home — no claude contour,
`~/.claude` included, no codex home, `~/.codex` included, so no daemon the
executor links — and the executor starts and resumes none of its sessions and
makes none of its accounts. When neither the map nor a launch request names an
agent, the service and executor default to the first served agent in
`AACP_AGENTS` order (Claude when unset); existing records and resumes with an
empty agent remain Claude. When no contour has `~/.claude`, `personal` without
a `configDir` is marked `default`, and session rows and push quieting resolve
contours without a Claude `configDir` by contour name to `contour:<id>`. The snapshot names the agents: the service
refuses a start of another before the executor is asked, and New and the form
of a new account offer those alone. The releases of the codex daemons and the
runs of `codex exec` the collector reads go with codex: a host that does not
serve it has none, whatever an executor kept before. A claude contour carries
the codex and agy homes paired with it in the snapshot, and any codex or agy
home no claude contour carries stands with its home alone so New contour offers
it: with claude left out, every one.
The keys of the agent's homes stay in host.env for a run that chooses it
again. No key, or a blank one, serves every agent, as before the installer
wrote it.

**A session is recognised by its process, not by the freshness of a file**:
session names are reused between runs, and yesterday's conversation under the
same name is a different conversation.

**Where a session came from is read up the chain of its process's parents.**
The first one that tells decides: another live session — this one is a run
inside its work, a program of that session starting claude; the user's own
tmux server, the server of the panel's terminals or the holder of the stream —
a session of the panel; a tmux server on a socket of its own — a claude out of
the panel's reach, named with the server; the top of the chain with none of
them — a claude typed into a terminal by hand. A server of tmux is told by the
socket its start named: tmux keeps the command line of the client that started
the server, so `-L` or `-S` there is where it listens. A server whose socket
directory was moved with `TMUX_TMPDIR` passes for the socket of the same name,
and one started with `-S` is out of reach even on the usual path. The panel
only reads a session out of its reach: it has no pane to attach to, no side to
move from, nothing to write into, and the panel does not end what it did not
begin.
A run folds under the session that started it, so a suite that raises a dozen
claudes does not push the sessions of the person off the list.

**A session opened at the word of another names that one as its parent.**
`session_open` hands the panel the name of the session that calls it, and the
launcher puts the name into the environment of the new session as
`AACP_PARENT`; a codex thread has no process of its own, and the executor keeps
its parent beside the name the panel gave it. A live or sleeping
session stays the parent wherever it works. The child leaves the block of its
own project for the parent's block and names its own mapped project before
its session name; a child of the block's project or outside the map needs no
project mark. A block restart reaches all its restartable rows, including a
child of another project, each through its own confirmation and with the
launch parameters of its own project. The collector
reads the parent as the session's `parent`, the field that names the session
a run runs inside of — without `outside`, since the panel opened this one.
The lists stand the child a
step in under its parent, in the parent's block whatever its own project, behind
a fold that is open until the person closes it. The root and its children and
grandchildren occupy three levels; deeper descendants stand beside the
grandchildren under their second-level ancestor, in opening order. At the
second level, a session with nothing under it stands before its sisters with
subtrees, each kind in opening order, so a long branch does not push it down
the screen. Each of
the first two levels keeps its own folds of opened sessions and runs. A fold
counts its direct children but says who waits throughout their subtree, so
closing it hides no question. A closed parent's stub takes the root's place.
The children are the work in view, and the block stands where the most pressing
of the group puts it. The link is by name, not by conversation: a restart starts
another conversation under the same name, and a restart or a move of the child starts its next
process with the parent again, as the snapshot holds it. The person's Resume
from the archive does not: a conversation the person brings back from there is
the person's, and a claude session and a codex thread alike come back with no
parent — the executor takes the parent of a codex thread off the disk as it
resumes it — and a claude session under the name it ran under, a free one
after it when that name is taken. A resume a session asks for through `session_open` goes by the rule
of an open: the live or sleeping session that asks stays the parent,
a directory it names is only checked to be of the project the conversation
ran in, and the conversation comes back under the name it ran under unless the
session gives another. A conversation that lives is not resumed: a second
process would write into the same transcript. A child whose parent
closed stands under a stub of the parent that says when it closed and opens its
conversation; one whose parent lives in another contour stands on its own page
and says which session opened it. Every process the launcher starts drops the
variable it inherited: a terminal or a session started from inside a child is
not a child of that parent.

**A live session is stood under another with `session.parent`**: a session
started before the panel kept a parent, or one the person names later. Both
must live, wherever they work; a run inside the work of a session is stood
under nothing else, and two sessions are not stood under each other. The
environment of a running process does not change, so the executor keeps the
parent in a file of the session's claude process, by its pid and with the start of the process, beside the parents of codex threads; the
collector reads it there before the environment, and the later word wins. The
file is the process's, not the name's: a session started later under the same
name is another process and no child of it, and a renamed one keeps its
parent. A restart or a move of the child starts its next process with the
parent in its environment: the one the file of the old process names, and
else the one the snapshot holds — the snapshot reads the file a moment after
the executor wrote it, and a move with the panel down knows only the parent
the session was started with. A codex thread is stood under a session where a
thread started for one keeps its parent. Stand under… in the session's tools
on a phone and at a desk, and in its desktop menu, chooses a live parent from
any mapped project in the session's displayed contour, claude or codex,
with a different project's name before the candidate's name. Contour placement
uses the same map lookup and fallback as the sessions list: a parent in another
contour leaves the child standing separately. The choice leaves out the session
itself, its descendants and its current parent; a session already under one
can move under another. Without a candidate the entry says why it cannot be
pressed. The choice goes through the action gate, and the journal names it.

**A live session is taken from under its parent with `session.detach`**, from
its menu and its tools while it stands under one. The parent it was opened with
stays in the environment of its process, so the executor writes the same file
of the process naming none; the collector takes that over the environment, and
the session stands on its own until it is stood under another again. A restart
starts the next process with no parent at all. A run inside the work of a
session stands under that session while it runs and is refused. A codex thread
is taken from under its session by the file the executor keeps for it. The
journal names the session it stood under.

**A pinned group stands first inside its contour on every device.**
`session.pin` sets or clears the pin of the live root; a request naming a
child resolves to that root. The phone's card and the desktop's context menu
use the same action. The press moves the group and changes the pin at once;
the pin stays dimmed until a fresh snapshot confirms the requested state or
the root is gone. The same catch-up wait as a start or a close refreshes the
snapshot while it waits. A refusal restores the snapshot's order and shows
the reason; a change not seen by the wait's ceiling returns to the snapshot
too. A pin being set takes its place by the time of the press. Pins
stand in the order they were set, including when several roots work in one
project. Only a root and its children move; unrelated sessions of its project
keep their places, and contours keep the order of the map. Removing a pin
restores the ordinary order of each screen: the map on the desktop, attention
then the map on the phone.

The phone's contour reads **pinned → needs you → sessions**. Pins form one
section whatever their state. An unpinned block with a session waiting for
the person stands in needs you; the rest keep the map's order, with sessions
outside the map after its projects. Rows within a project and outside the map
stand by name, with children under their parents. Activity changes what a row
says without moving it. On both phone and desktop, live sessions are uncapped;
when `Show closed sessions` is enabled (off by default; panel settings via
`/api/settings/sessions`), closed conversations fill the contour list up to
`Cards in the list` (`30` by default) newest-first by closing time, plus any
conversation closed within the last five minutes. A closed session is a name,
not a conversation: a restart, a reset or a switch of agent ends a conversation
while the session goes on under the same name. So a conversation whose name a
live session holds is not listed, and of the closed conversations of one name
in one project only the freshest is. Each closed conversation stands
dimmed in its own project and under its live or closed parent (carrying the
parent link from `session_living` in archive rows), and a closed parent over
live children renders as its closed card when available rather than falling back
to `ParentStub`. Disabling `Show closed sessions` hides closed cards everywhere,
leaving only `ParentStub` over orphaned live children.

The executor keeps each pin under `aacpanel/pins/` in the owner's state,
using the role's key: the config directory of the account, the common git
directory of the repository (the working directory outside git), and the
session's name. A codex thread uses its codex home as its account. The
collector reads the pin into the session row as `pinnedAt`. Restarting,
closing and reopening under the same name keep it, as does moving between
checkouts of the repository. Repeated pin requests keep the original stamp;
unpinning removes it, and pinning again takes a new place at the end.

**The archive is ordered by when a conversation last spoke, not by when its
file was last written to.** Claude appends a title, a mode or a snapshot of file
history to a transcript long after the talk ended, and the file goes fresh with
nothing fresh in it: ordered by that, a conversation of the spring stands above
yesterday's while its own card says spring. The order is the stamp the card
shows, read from the tail of the transcript and remembered beside the parse; a
transcript that names no time has nothing left but its file.

**The background work of a session is read from its transcript and from the
transcripts of its agents**: a shell or a watch an agent starts belongs to the
session. A call is known by its structured result, and where claude keeps none
— the transcript of an agent on the stream keeps only the words of the answer —
by the words, which name the id the way the session's screen does. An alarm the
session sets — a wake-up, or a job of its cron, once or over and over — stands
among that work until it fires, is cancelled or goes with the process. A console
names the job on the record it fires with; the stream leaves only the prompt, so
a firing is matched to its job by the prompt, word for word, and one no job owns
is the wake-up's.

**How full the context is gets counted on the spot** by the same parsing that
counts it for closed conversations: one and the same session must show one
number before and after it is closed.

**The answer of a slash command reaches the feed as numbers, not as its
text.** Claude writes what a command printed for the screen it was typed at: a
terminal gets a grid of coloured glyphs, everything else a markdown table as
long as the list of skills, and neither reads in a conversation. The collector
reads the answer of a command it knows into numbers — from the field the record
carries them in when there is one, from the markdown when there is not — and
the screen draws them as a card that opens the breakdown. What the field does
not carry — in the answer of `/usage`, which habits spent the limits — is read
off the text beside it. The terminal's grid
is left out: a markdown copy of it follows in the next record. The answer of a
command the collector does not know stays a line of text.

**A picture sent from the panel is found on disk, by the collector.** The
executor saves a file it is sent in a directory of its own and types the path
into the message, a line for each file; the transcript keeps the path and
nothing else. The collector is the one process that reads both the transcript
and the owner's home — the service reads nothing of the host, the executor no
transcript — so it hangs on a message the pictures its lines name, and serves
one by its name: a file directly in that directory, still there, of a type
every browser draws, and small enough for one answer of the socket. A picture
that is neither — a camera photo over 4 MB, a HEIC — is shown by a smaller
JPEG the phone draws when it sends it, since the host has no library to
decode pictures with: the copy rides beside the file, the executor keeps it
in `previews/` of the same directory under the same sweep and never names it
in the message, and the collector serves it in place of the file. A browser
that does not decode the picture — Chrome and a HEIC — sends none, and the
feed shows the path. A path typed to a picture anywhere else stays words. The directory is found by the
executor's own variables, and the collector, a system unit, does not see what
is set for the user's manager alone: `AACP_FILES` goes into the host
description, which both units read. A picture a call returned is in the
transcript already, inside the result: the feed carries its place on the call.

**A search of a conversation runs where the transcript lies.** The screen holds
only the window of the feed it has loaded, and the service has no parser of
transcripts, so the question goes to the collector (`search` on `chat.sock`,
`GET /api/chat/search`). It reads the transcript once from its head, through
the same parser the feed is folded from, and keeps no more than its answer: the
newest three hundred matches and the count of all. What is searched is what the
feed shows as the conversation — the person's messages, the model's answers,
letters, the title of a brief, of a secret asked for and of a published page;
not a call, what it was given and what it returned, thinking, or what the
harness and the hooks say: a search that found its words in the output of
every grep would bury the one place the person remembers. Case does not count,
and neither does a line break. A match names its row as the feed does: by the
position of its record and its role, and, where a record gives several rows
of one role — the letters of several agents at once, an answer of several
blocks of text — by its number among them; a row the queue drew comes again
under the same name and takes its own place, never a neighbour's. The screen
opens the window that ends with the match by asking for the rows before the
next position. The price is a read of the whole
transcript for every question — under a second for one of fifty megabytes.

**`/mcp` is a screen of the panel, asked of the session.** On the stream the
panel asks claude for its MCP servers each time the screen opens, and changes
one of them — reconnect, enable, disable — with claude's own requests.
Authentication is left to the host: its browser comes back to the host, and a
phone is not that browser. Only what the screen shows leaves the host: the
headers, the arguments and the environment of a server, and the query of its
address, can carry keys. In tmux `/mcp` is a screen driven by keys, and
the composer does not send it. `/status` is a screen of the panel too, in both
kinds of session: most of it the snapshot of the host already holds, the
version comes from the file of the session, and the account from claude's
answer to the handshake — which a session in tmux does not have, so its card
goes without one.

**`/hooks`, `/memory`, `/skills`, `/agents` and `/config` are read-only screens
of the panel.** On the stream claude hands out the rows of its own screens for
the first three, names the kinds of subagents at the handshake, and answers
`get_settings` with the merged settings; the panel asks each time a screen
opens and changes nothing — a hook or a skill is changed in its file or by
asking Claude. The rules of permissions are not shown in any form, and the
environment never leaves the host. In tmux these are the client's own
screens, driven by keys, and the composer does not send them.

**A button under the composer lists what the panel does itself** — its
screens, the pickers of the model, the effort and the mode, a question aside,
the commands whose answers the feed draws as cards (`/context`, `/usage`)
or that change the conversation (`/compact`), and the reloads of the session's
plugins and skills (`/reload-plugins`, `/reload-skills`), which leave the
conversation alone and ask the model nothing. The list is read from the same
registry the composer reads, and each row does what typing it does: a command
goes through the same confirmation. A session in tmux is offered only what
works there. Pages, with the number still unread, and Workflows open from this
list. The deck keeps the move counter, commands, terminal, background work,
agents and briefs; usage opens from the end of the model strip. On a narrow
screen an open keyboard hides both strips and puts the paperclip beside the
message field. Focus does not say the keyboard is open: a tapped button keeps
it, and so does a field after the keyboard was closed by the back gesture. The
page is laid out with `interactive-widget=resizes-content`, so the keyboard is
a window at least 150 px shorter than the tallest one seen at the same width
while the field is typed into. Neither the send button nor the paperclip
takes the focus from the field at the press, so a tap with the keyboard open
lands where it was aimed; the sheet of attachment targets lets the keyboard go
as it opens. A message typed while a native question is open first
dismisses that question through its normal gate, then sends the message.

**A session on the stream is renamed from the panel** (`session.rename`, the
sheet of `/rename`). Claude takes the name with a request of its own and
writes it into the file of the session, where the panel and the host look a
session up; the holder is keyed by the conversation and does not notice. A
name keeps to what a URL and a file name take, and a name another live
session answers to is refused: two sessions would answer to one name. The
open conversation follows the session by its conversation to the new name. A
session in tmux is renamed on its own screen, `/rename` with keys.

**A session gets the panel's tools from one MCP server.** Every session the
panel starts — Claude in terminal or in panel, and Codex threads — gets the
executor as the MCP server `aacpanel` (`aacpanel-exec -mcp`), and the tools the
server marks allowed are allowed by name, so a call of one never waits on a
person; the shared `panelTools` launch parameter turns them off for a contour,
a group or a project across both Claude and Codex. A
session started by hand has them where its account names the same server at
the user level (`claude mcp add`, INSTALL), with nothing allowed until the
account allows it; a session the launcher starts in such an account still has
one server, since claude keeps one server of a name and the one on the command
line takes the place of the account's. The list of tools lives in one
place, `internal/toolset`: the executor serves it and the launcher takes the
allowed names from it, so a session is never allowed a tool the server does not
have. A guide carries the lead and a line from every tool, since a tool of a
server is often deferred and its description unread. Claude receives it under
Panel tools through the existing `task-context` SessionStart hook, including on
resume, compact and clear: a reconnect does not refresh the server's word in
the conversation. Agy keeps a server's instructions in a file
(`mcp/<server>/instructions.md`) its model reads only when it opens it, so a
Gemini session gets its own guide — agy's lead and agy's tools — from the same
hook. The guide and the MCP instructions use the same formatter and
tool lines; the guide reads no standing and makes no panel request. Registry
lines are included only when the hook's registry lookup confirms a panel-written
project. A failed lookup still leaves the ordinary tools' guide available.
The lead routes a blocking question to the client's question
tool, a phone call to `notify`, a file to show to `file_send`, a long read to
`brief_publish`, a credential to `secret_ask`, a task for the person's hands to `request`, a letter to
`send_to_session`, a command watch to `observer_start` and a timed return to
`alarm_set`. A blocking request ends the turn until the person's answer arrives;
a nonblocking one leaves the agent free to continue independent work. Each tool's line
says when to reach for it; its description gives the arguments, limits, alternatives
and whether to continue work or end the turn. Question and permission dialogs
already call the person, so they need no extra `notify`.

The MCP server publishes optional properties as nullable for strict-schema
clients, including properties of nested objects and dynamically supplied tools.
It copies the schemas, adds null to types and enums, and uses an `anyOf` null
branch for untyped schemas or constraints such as references and `const` that
can independently reject null. Required properties and non-null constraints stay
intact. Before calling a tool, it recursively removes null-valued object members
from object arguments, including objects in arrays: null means omitted. Array
elements and numeric values retain their meaning and precision.

Claude's MCP handshake keeps the lead and standing alone — its checklist, role
and answered briefs — so the tool lines reach the conversation once. Codex keeps
the full MCP instructions and receives no hook guide: its SessionStart context
is limited to 2500 characters. Claude keeps 2048 UTF-16 units of a server's word
by default and cuts the rest mid-sentence. The launcher lifts that ceiling with
`CLAUDE_CODE_MAX_MCP_DESCRIPTION_LENGTH` in the environment of every session
it hands the tools; claude holds the description of every tool of every
server to the same ceiling, so those are lifted too. The lead and standing
fit even with the longest checklist standing, the
three longest brief titles and the longest role, all in letters of two units,
and a test holds the shorter handshake to 4096 units. The launch ceiling also
leaves room for other servers' tool descriptions; its cost is that every tool
may keep a description up to that length. A session started by hand keeps the
default unless the variable is in its environment, and past 2048 it loses the
tail of its standing. `-plan`
starts the same server: a live session keeps the
MCP configuration it was started with, and reconnecting to the server runs the
binary on disk with the flag written there. Beside the checklist the server carries
the brief — `brief_publish`, whose call without a document returns the rules of
writing one, and `brief_delete` — the call to the person, `notify`, and the
notepad of secrets, `secret_ask`, tasks for the person, `request`, and files to
show, `file_send`. The machine's brief guide is edited in
Settings → Briefs and kept in the database after a one-time import of
`aacpanel/brief-guide.md` from the user's configuration directory through the
collector; each call without a document reads it from the local panel within
two seconds or returns the shipped rules with a notice, without a cached copy.
At the handshake the brief tool reads the
panel's shelf and names the answered, unsent briefs of the session's directory,
newest first, up to three and a count of the rest. The answers live in the
panel's database, so reading the collector's shelf alone would not say which
are waiting. The read has two seconds; an unavailable panel adds no line.
`file_send` returns a receipt of regular files, resolved from the session's
directory or an absolute path, without copying them. A refused path refuses
the whole call; the executor's secrets directory and links into it are never
sent. Both clients draw the existing sent-files card from the receipt, with
the caption of the receipt. The paths must remain on disk for the history to open.
The tools speak to the collector's sockets under the conversation and the
directory the
server finds for its claude rather than any the model names, so a brief lands
on the shelf of the session that published it and its answers go back to that
session. The feed draws the card of a published brief from the tool's answer,
which names the brief first, and never from what the call was given: a check
publishes nothing, and neither does a call the collector refused. The card of a
secret is drawn the same way, its name from the answer and its title and
notepad from the call, and a call the tool refused gives none. The card of a
call to the person is drawn from the call alone, since the line is what the
phone got; the answer only says whether anyone was called.

**The checklist of a session is kept by a tool of the panel and edited by the
person from the session card.** The tool is `checklist` on the panel's server,
allowed, so an update never waits on a person. The model keeps a checklist for
work with several steps, sends the whole list before starting and as steps
change, and reconciles it before reporting; a question or a one-step task needs
none. The person can also mark steps, add a step, or save a reordered and
edited list through `session.checklist` (the journal records only the operation,
status and step count, never step text). A person's edit sets `edited` without
moving `at`, `pid` or `sessionId`, so the Stop hook keeps the model's work
window intact; if no checklist exists yet, it creates one with `at` = now and
`pid` = 0. While `edited` is set, the prompt stamp reminds the main
conversation on every prompt to read the checklist with the tool, and any model
write (including an empty list) is refused with the current list as its error
while clearing `edited`; a read call without `items` also clears `edited` and
notes the change. A directory-level `flock` serializes both writers (the MCP
server and the executor) without adding a lock file inside `checklists/`. On
Gemini, native `update_steps` checklists are marked `native: true` and stay
read-only in the card. The checklist belongs to
the session, not to its conversation: the config directory of the account, the
repository claude runs in — the one the key of a role names — and the name the
session runs under. A session started again under its name — afresh, or going
on with its conversation under an id old or new, as the restart past the
context cap does, in the main checkout or in a worktree of it — finds the
checklist where it was left, is told at the handshake how far it got and the
step it stands at, reads it whole with a call that sends no list, and keeps it
or clears it; another session of the repository, under another name, starts
with none and keeps its own. The server finds the session through its parent:
claude keeps a file of itself under `sessions/<pid>.json` of its config
directory, which names the conversation, the directory and the session, read
on every call, since `/clear` starts another conversation in the same process;
before claude has written the file, the process's own environment, working
directory and `-n`/`--name` argument place it. The checklist is one file a
session under `aacpanel/checklists/` in the owner's state, named by a hash of
the config directory, the repository and the name and holding them, replaced
whole, with the directory, the conversation and the process that sent it
last; the collector carries it in the row of the session and in the state of
its conversation — the steps with their statuses, since when a step at work
or done holds its status, and when the list was last sent — and the feed of a
conversation that is over shows the checklist it sent last, and only while no
later conversation sent it. A session without a name is told by its account
and its repository alone and keeps the checklist named by those two; a server
that does not tell the sessions of a place apart writes such a file too, and
a named session takes it over as its own only while its conversation is the
one that sent it last — whose it is otherwise is not to be told. The price is that the name is the
key: a session renamed starts with no checklist, and sessions of one name, or
without one, in the checkouts of one repository under one account share one.
A server that keys checklists by the directory writes the file of the account,
the directory and the name until its session starts again: the session reads
that file while it has none under its repository, and its next write, or the
first read of the server it starts with, moves it there. Such a file is found
only from its own directory, and one nobody moves goes with the sweep. A
thread of codex keeps its checklist by its thread alone, in
`codex-<thread>.json`: codex keeps the id for the life of the
thread, resumed or joined by another client, while the place of a thread is
named by two paths that need not agree — the server finds the home by the lock
the kernel names, the collector by the home the executor was given. The row
of the thread and the state of its conversation carry it as a claude
session's do; the thread is told nothing of it at the handshake, since the
server knows no thread before a call. A checklist nobody has sent for thirty days is
swept when a server starts.

The `checklist-reminder` Stop hook checks an unfinished list only before the
session waits for the person. Work is every tool call since the checklist's
`at`, across turns; no calls means no review. Background tasks in Stop leave
the turn free immediately. Otherwise the local-only `/api/checklist/idle`
endpoint decides from the host snapshot, pause and restart records whether
the session is about to wait. Running native work, an observer, a working child
opened by this conversation, an alarm due within thirty minutes, a pause or a
restart in preparation leave the turn free. The executor reads opening records
through a closed read-only question: screen grouping grants no ownership, and
the service gains no access to host files. Open requests do not postpone the
check, since a person's answer can take hours.

For Claude, Codex and Gemini the hook sends the steps from the checklist file
it read with its timestamp and a condensed log since that write, limited to its
last ten thousand characters. The final text and message key follow the `turn`
hook's Stop source; text not yet in the transcript is appended to the log. The
service sends those steps and that log to a tool-free, non-persistent model
call: Haiku on Claude, `gpt-6-luna` low on Codex, and `gemini-4-hydrogen` low on
Gemini through `internal/launcher`'s `Summarize` path (`AgyChecklistEnabled`
is on; `CodexChecklistEnabled` is off: on recorded turns that model held more
than half of the checklists that were current, always sure of itself). Only
`current` with confidence of at least 0.7 frees an idle stop (Codex and Gemini
report confidence >= 0.8, so the shared threshold does not filter them further);
an unreadable verdict, missing model, failure or timeout holds it. While a
non-Claude check switch is off (or a legacy Codex hook sends no log), Codex
holds directly after tool work and Gemini returns `current: false`. The
model never writes the checklist: the session sends the whole list, or ends
without a word if it already matches. The answering round is never held again.
Repeated checks of one conversation and message share their answer in process
memory for ten minutes, including concurrent requests. The hook waits fifteen
seconds; settings and the holder give it twenty. The price is a model call and
its latency before an idle stop with work, possible missed changes despite a
confident verdict, and an extra session turn on a failed review.

**A session can keep its own first and restart messages.** The tools of the
conversation on the phone and the desktop open the Session messages sheet,
which shows each override and the inherited text with its project or contour
source. `session.intent` sets either message independently; an empty text
removes that override. The executor keeps them under `aacpanel/intents/` in
the owner's state, with the same account, repository and name key as a role.
They survive a close, reopen and restart, and follow a rename through the panel.
The launcher reads the override after choosing the free name and account:
its own message wins over the project, then the contour; no message anywhere
means the session waits. An unreadable override leaves the inherited message
in place and adds a warning to the launch report, so it cannot block a start.
Opening or resuming uses the first message; a restart
uses the restart message. Words written by the session for a continued
conversation or in readiness for an automatic fresh restart take precedence.
Claude, Codex and Gemini receive the opening message in a `panel-message` tag
signed the same way — `session start` on opening, `session restart` for the
saved restart message, `the session's note` for the session's own words — and
the feed draws a panel card. Codex takes it as the first turn in the daemon and
as its prompt in a terminal; a conversion to Codex signs it as one to the other
agents does.
Switching transport sends no opening message.
These overrides are edited only in the session sheet, not in `session_open`
or the project settings.

**The role of a session says which work of its repository is its.** Several
sessions of one project often run in one directory and on one branch, and
after a restart each would take the notes, handoffs and task picks left there
for its own. The role is a short text, up to 500 characters, set three ways:
by the session itself with the `role` tool of the panel's server, allowed; by
the session that opens it, with `role` of `session_open`; by the person, with
`session.role` from the tools of the conversation. The server tells the
session its role at every handshake, so it reaches the model before its first
word, with who set it and that the other sessions of the directory may have
roles of their own. A role is one file a session under `aacpanel/roles/` in
the owner's state, named by a hash of the config directory of the account, the
repository and the session's name. The home of an account of a working
contour stands there as the `shared/` of its agent (`mcp.Place.Clean`, and
`agent/sessionfile.py` by the same cases): what is kept of a session by its
place — its role, its checklist, its messages, its pin — is the contour's, so
the sessions of its accounts in one directory read one another's, and a
session moved to another account keeps them. The key is never opened; what
claude reads of its account stays in the home. The repository is the common git directory
of the checkout the session works in, read from the `.git` the walk up from
its directory finds — a worktree's gitdir and that one's `commondir`, a
directory with a `HEAD` for a main checkout — or the directory itself where no
checkout holds it, so a session that moves into a worktree of its repository,
or comes back in another, keeps its role. The file holds what its name is made
of, the directory the role was set in, the role, who set it — the session, the
person or the opener by name — and when. A role `session_open` gives is
written by the launcher under the name the session comes up under, a free one
after a taken name, before claude starts; an open or a resume without one
leaves the role the name has, and the Resume of the screens comes back under
the name the conversation ran under, so it finds that role too. The executor
writes the person's role from the file claude keeps of the live session, on the
stream and in tmux alike, and nothing is typed into the conversation. A rename
through the panel carries the role to the new name. The collector carries it
in the row of the session, and the prompt stamp tells it from there: claude
keeps the server's word a conversation started with, and a resume or a
reconnect of the server does not read it again, so a role set or changed after
the start would never reach the model otherwise. The stamp says the role once
a conversation, on the next prompt or batch of tools — past its throttle, alone
when the throttle keeps the rest back — and again when the role changes or the
conversation is compacted, and says once that a role it told is cleared; what a
conversation was told lies in `role-<conversation>.state` beside the
throttle files and goes with their sweep. Where the stamp, a part of the kit
installed on request, is not installed, a role reaches a conversation only at
its start. The price is that the name is
the key: a session renamed outside the panel, or opened again under another
name, starts without its role.

**The session card opens from the person icon in the conversation header** (a
sheet on a phone, a popover anchored under the icon on a desktop) and renders
the role with inline expand and edit shortcut, parent and opened children with
navigation, active step and current task from `GET /api/session/task?name=`
(first `#N` in the active step matching the session's project, else the most
recent open task touched by the session within 72 hours), the editable checklist
from the live conversation stream, and compact tiles for state, context, start
time, next alarm, model, permissions, contour, machine, memory and branch or
worktree.

**Contour rules inject shared instructions into every session starting in a
contour.** Rules belong to a contour in PostgreSQL (`contour_rules`), ordered by
`sort`, individually toggled `enabled` or disabled, bounded to 500 runes per
rule, 50 rules per contour and 8000 active runes per contour, and audited in
`profile_journal` under entity `contour_rule` with the author (person's device
or live session name) and timestamps. Contours start empty — nothing is seeded
from `CLAUDE.md` or agent configuration files. The Contour settings screen
edits them in a table, and `contour_rules` is in the panel's allowed tool list
for any session without asking permission (like `checklist`), exposing `list`,
`add`, `update`, `delete` and `move` scoped strictly to the caller's own
contour: the service binds the caller from the live session snapshot alone,
rejects cross-contour edits and `peer:*` callers with 403, and keeps
`contour_rules` off external peer listeners.

Rules are delivered **only at session start** — edits reach new sessions only,
live conversations are never modified on the fly, and `prompt-stamp` does not
carry or inject contour rules:

- **Claude (stream and tmux):** `task-context` (`SessionStart`) reads active
  rules from `/api/contour-rules/session` and injects `## Contour rules` before
  the model's first word. `SessionStart` re-fires on `resume`, `compact` and
  `clear`, rebuilding the session context with the contour's current active
  rules; `prompt-stamp` (`UserPromptSubmit`) does not inject contour rules.
- **Codex (app-server thread and tmux):** `aacpanel-exec -mcp` fetches active
  rules from `/api/contour-rules/session` during MCP `initialize`
  (`ExtraInstructions`) using the parent `codex` process's `CODEX_HOME` and
  working directory, avoiding Codex's 2500-rune `SessionStart` hook cap.
  Opening a new thread or reconnecting MCP reads the current active rules;
  `prompt-stamp` (`UserPromptSubmit`) does not inject contour rules into running
  threads. Caveat: disabling `panelTools` omits the panel MCP server and
  therefore omits contour rules for Codex.
- **Gemini (`agy` ACP and tmux):** `task-context` (`SessionStart`,
  `AACP_HOOK_AGY=1`) reads `/api/contour-rules/session` using `agyHome` from
  `artifactDirectoryPath` and injects `## Contour rules` via `injectSteps` at
  conversation creation. `PreInvocation` (`prompt-stamp`) does not inject
  contour rules and running conversations are not updated; on `/compact`,
  rules survive only inside the checkpoint summary until a new session starts.

**A session restarts and closes itself, writes to other sessions and opens new
ones with tools of the panel.** They go to the panel's local listener as actions
of this machine; the restart, the close and the letter name the session by the
conversation the server's parent runs, so the model cannot act as another
session.
`session_restart` asks for `session.restart`:
the panel brings the session back as its project from the map, afresh or, with
`continue`, resuming the same conversation. `continue` takes `intent`, the
message the session writes itself — what it was doing and the step it takes
next — and the tool refuses one without the other: the map's message after a
restart is one line for every restart of a project, and where the map names
none a resumed conversation comes up and waits for nobody. The request carries
the message as its text, and the executor lays it over the launch as the first
message of the resumed conversation in place of the map's, so it rides the way
any first message does — an argument of claude in tmux, a message after the
handshake on the stream. It travels in a `panel-message` tag and the feed draws
it as a panel card. The text keeps the ceiling of the map's first message and
the validation that refuses a leading dash or slash; the delivery envelope
starts with `<`, so claude cannot read it as an option or a slash command.
The `session_restart` tool accepts
intent only with `continue`; a fresh restart through that tool inherits the
saved restart message. For Claude without `continue`, or Codex without `intent`
or `clean`, the service requires a handoff when neither the effective map nor
the session's own override provides a restart message. It selects
the latest undeleted handoff of that project and calling conversation, strictly
after the snapshot's `startedAt`; an unknown start cannot prove freshness and
is refused too. The new session's first message names that handoff's title and
key and directs it to `handoff_read` and the next step. This check belongs to
the tool's action path: the person's restart and the panel's readiness cycle
keep their own rules. An explicit Codex `clean` still starts without a message.
A conversation on the stream that starts anew because nobody said a word in
it inherits the saved restart message as well: the words were
written for a conversation the new one does not have. Either way the executor restarts it
only while it still runs the conversation that asked — a late repeat of the call
would otherwise close the session an earlier restart brought up under the same
name — and a conversation on the stream nobody said a word in starts anew. A restart the person asks for is a fresh one, and the tool's word keeps
`continue` for their ask to keep the conversation: left to choose, a model takes
`continue` to spare itself the notes a fresh start wants first. Nothing is asked while the collector's snapshot shows the session's
agents, workflows, background commands or observers at work, since a restart ends them;
the snapshot can be eleven seconds old, so work seen is read again in a
snapshot written after the look began, through `internal/session`. The service
uses the same definition of running work for its context cycle. A session
restarted through this tool on the stream is closed only at the end of its turn, which cannot end while the call waits, so the panel's
answer would come after the call: the tool waits three seconds and takes
silence for a restart under way. `session_close` without a name asks for
`session.close` with the calling conversation: the panel finds the live session
that runs it, and the executor closes it only while it still runs that
conversation, the way Close on its screen does — a session on the stream by its input, at
the end of the turn the call is part of, any other at once — and starts nothing
in its place. It waits for the same work as the restart, with the same `anyway`
and the same three seconds for the panel's answer, and the host's main session
is refused by the executor, as from the screen. With a name, the close carries
the caller's conversation and the host checks the separate opening record;
manual grouping is not ownership. The request also names the caller as its
conversation until the executor checks ownership and substitutes the child's:
an executor that does not know child closes refuses the mismatch. Claude
children are recorded by process and start time, Codex children by thread.
`crew_status` reads this conversation's `session_open` descendants from their
opening records and the panel's enriched snapshot, including its native
questions and requests; it names closed children from the opening record
and grants no ownership through screen grouping.
`session_answer` answers only an AskUserQuestion of a child that conversation
opened, through `session.answer` and the same opening check on the host. It
accepts option labels or free text, and cannot answer a permission or MCP form.
The panel first mails a child's AskUserQuestion to its live opener, signed as
panel mail. The map's `parentQuestions` switch controls this at contour, group and project level; `parentQuestionWait` gives
the parent's time in minutes, five by default. A durable claim permits one
letter per question across service restarts. Only the push waits: the
session lists show the question immediately, while permissions and requests go
straight to the person. A missing parent or one without a mail input leaves
the push immediate. The parent answers through `session_answer`; an ordinary
letter cannot release the child's question. Successful answers also fence off
stale push scans, so a collector snapshot that lags behind the answer cannot
call the person for that answered question.
`send_to_session` lists the live sessions of
every account from the snapshot, and sends a letter as `session.letter` with
the sender's conversation: the executor finds the sender and the recipient
among the sessions of every contour. To a Claude session on the stream whose
holder supports peer letters (`PeerLettersSince`), the executor delivers the
letter through the holder's `OpLetter` so it is tracked until acceptance and
survives restarts; to a tmux session or an older stream holder, it writes to
the recipient's native message socket (and refuses if no socket is published).
Either way the text travels in the `<cross-session-message>` envelope claude
uses between sessions, escaped as claude escapes one, with the sender's name
and reply address (or `"unknown"` when an addressless sender reaches a stream
holder over stdin so `claude` preserves peer origin). Neither path claims
`fromMode`, which the panel does not know for a sender session, so a bypass
recipient without `crossSessionInbound` still holds it via `peer_message_hold`
for its person. Typed into a terminal or sent via `OpSend`, the same words
would reach the model as its person's, so a letter goes no other way. That is
also why a letter is a kind of its own and not a field of `session.send`: an
executor that did not know the field would type the letter in, where one that
does not know the kind refuses it. A codex thread writes and
is written to the same way. Codex starts a server of its own for every thread
it holds — a daemon holds many from one process — in the thread's directory,
with an environment that names no thread, and names the thread in the `_meta`
of every call as `threadId`: the server under codex takes the sender from the
call, and only a thread whose lock the codex that started it holds among its
open files (`<CODEX_HOME>/thread-writer-locks/<thread>.lock`), which says the
home too. It offers the tools of a session, each bound to that
thread: the checklist, the brief, the call and the notepad of secrets go under
the thread as a claude session's go under its conversation, the close closes
the thread as Close on its screen does — the turn that runs, the one making
the call, is interrupted and the panel leaves the thread — and a call that
names no thread the codex holds is refused by every one of them. A restart
starts a fresh thread in its place in the tree and closes the old one after
the calling turn, as "Codex sessions" says. A new
session asks for confirmation as a Claude session's open does. The server's
word to codex names only what it has: a blocking choice goes through the client's
question tool when available, otherwise into the conversation with the turn ending
on it. A brief carries questions to answer later, and the letter is not offered as the way past
a `SendMessage` it does not have. Codex writes a call of an MCP tool and its
answer as one item of the rollout, and the feed draws the card of a brief or a
secret from that item; a secret saved for a thread reaches it as a message of
the panel, a turn on a free thread and into the turn that runs on a busy one,
as the person's words do, and a brief
lands under the directory the row of the thread names. A letter of a
thread goes as `session.letter` naming the thread, its home and its directory,
signed `codex-<tail> — <contour> — <directory>`: claude's envelope has no field
for where a sender works, and a codex has no socket to be answered at, so
letters go one way and an answer is a letter of its own. A letter to a thread
goes through the daemon as a message of the panel — a turn on a free thread,
into the turn that runs on a busy one — in the same envelope, with the words claude
puts around a letter for its model written out by the panel, and the feed of
the thread draws it as the card of a letter. A thread the panel starts gets
the server in its configuration at `thread/start`, with the approval mode
`approve` on every tool a claude session is allowed: codex asks the person
before any other call of a tool of a server, so a checklist would ask before
every update, and the letter asks as it does a claude session. The mode is
set a tool at a time (`mcp_servers.aacpanel.tools.<tool>.approval_mode`),
since the mode of the whole server would let the letter through too. The
threads of a terminal and the runs of `codex exec` get the server and its
modes from `config.toml` of the home.
`session_open` asks for
`session.open` with a directory, and with a name only where the model gives
one: the panel finds the project of the map the directory belongs to — the
project's own, one inside it or a worktree of it, as a restart finds it — and
opens the session there with the account and launch parameters of the map,
the map's first message for Claude and no first message for a Codex helper,
under the project's session name unless one is given; a live session of that name makes the launcher take a free one. A directory no
project holds is refused rather than looked up by the name, since the panel
would know neither the account to open it in nor its launch parameters, and
the answer names the contour, so the session can tell its person which account
the new one spends. A model and an effort the call gives lie over the launch
for that start alone, read for the agent it names or else the map's: claude's
are held to what the map holds its own values to, and the sandbox and the
writable roots are codex's alone. The options are kept under the session's name in `session_starts` together
with the agent that opened it (`claude`, `codex` or `agy`), since the name is
what a restart keeps while the conversation changes, and a session in tmux
names no conversation at its start: a restart, a context cap restart, the
context cycle's reopening (including Codex and Gemini), a move between tmux and
the stream, a wake and a revive lay them over the map again using that agent's
launch keys (and `codex` overrides on automatic Codex resume), while a model
or effort picked in the session since lies over them on a move. A restart,
reset or recovery open that assigns a new address (as Codex replacements do)
moves the row with `MoveSessionStart`. A new session under the name, a manual
resume, or a `session.convert` drops the row, and `startOver` ignores any row
whose `agent` does not match the session being started. `account` names an
account of the project's contour by its name for a new session of any agent,
over the account its binding gives; one of another contour or of another agent
is refused with the reason, as is an account with `resume`. The sheet of New
offers the same choice, and `bound` of each project of the snapshot's map says
which account the binding gives each agent; `claudeOff` says why claude cannot
start where the contour has no directory of its own and no claude account is
bound, and New offers claude switched off with it, as it does codex and agy.
Where the account is not the binding's the journal names it, and it is kept in
`session_starts` beside the model and the effort, by its contour and its name:
a restart, the context cycle's reopening, a move and a revive start the
session there again, a wake goes on the home it ran on, and an account the
map no longer holds in the project's contour — deleted, or the project moved
to another contour — is not laid over the binding: the session starts on the
binding, and the journal of that start names why (`accountGone`). The
calling session names itself, and the new one is shown as its child while the
caller is a live or sleeping session. With
`resume` it asks for `session.resume` of a closed claude conversation instead:
the conversation goes on where it ran, with the launch of the map, under the name it ran under
unless one is given and under the caller by the same rule — so a session that
hands out work brings a step of it back as its own child, not around the
panel. Either may give a claude session its role, `role`, kept under the name
the session comes up under. The tool has no first message of
its own for the reason a letter is a kind of its own: words typed into a
session its model takes for its
person's, so work goes to the new session as a letter once it is up. The open
waits a minute for the panel, which answers once the new claude is up; silence
past that is an open whose outcome is not known, and the tool says not to open
again blindly. The restart and the close are allowed: the restart touches only
the calling session, and the close also takes a child that conversation opened.
Both wait out the work of the session they close.
`session_ready` is allowed too: it only records readiness in the service through
`session.ready` on the local listener, and refuses a conversation the panel has
not asked to prepare, directing an asked-for restart to `session_restart`.
The letter is not allowed: it puts words before
another agent,
and claude asks the person first, as it does for any tool. Nor is the open: a
new session starts work in its account and spends its limits, and the question
claude asks before the call is the person's word to open it.

**The subscription limits come from claude alone.** The 5h/7d percentages do
not lie on disk and no API hands them out: claude tells them to the status line
of a terminal, in the payload on stdin, and with every answer it gives on the
stream. So one snapshot per contour has two writers — the executor's
`statusline`, which the install puts first in the status line chain, and a
probe the executor starts for a contour whose snapshot has aged past its
interval: a minute, or longer where `AACP_LIMITS_EVERY` says so — a value under
a minute is ignored. The probe is a `claude -p` on haiku, started in the root
of the contour so the wrapper picks its account; it says one word and hands
over the windows claude tells with the answer. It keeps no session and no
transcript and loads no MCP server or tool; the sessions of the contour are not
asked anything. Its price is a claude start and a word on haiku a contour every
minute, a share of the very limit it reads — which is why the interval is the
host's to set; a terminal of the contour keeps the snapshot fresh through its
status line and spares a probe only under a longer interval. A window whose
reset time has passed is handed out by the collector as started over — nothing
used, no reset known — until the next snapshot: the share the snapshot holds is
of the window that ended. The screens show the age of the snapshot beside old
percentages.
The collector forecasts each Claude and Codex window from distinct snapshots
over the last 30 minutes, keeping an atomic one-hour history in its state directory.

**An account of a working contour has limits of its own.** Its home keeps
them as a contour's directory does: claude's in `rate-limits.json` of the home,
written by the status line of a session on it and by the probe, and codex's in
the file the link of the home's daemon keeps beneath the contour's
(`codex-limits/<contour>/<account>.json`). On a root of the panel's own the
collector reads the homes the host finds on disk, not the map, into
`limits.accounts` beside `limits.contours`: a row a home that told its limits,
naming the contour, the agent, the account and the home, with claude's five
hours and week, or codex's windows as a contour's row carries them under
`codex`. The rows of the contours stay as they were, and on a host without a
root of its own the snapshot has no `accounts` at all. A window of an account
is forecast like a contour's, keyed by the contour, the agent, the account and
the window, where a contour's key has no account: two accounts of a contour do
not mix their samples, and the history a contour has outlives the accounts.
The executor probes the home of every claude account beside the contours, with
the home as `CLAUDE_CONFIG_DIR` over any wrapper, from a directory of its own:
no route of the registry knows the home. An account a live session of the
executor runs on — by the session's own `CLAUDE_CONFIG_DIR` — keeps to the
interval of the contours, a minute by default; one nobody runs on is renewed at
fifteen minutes, since only the probe spends it; a home not on the disk is not
probed. A window of a Claude, Codex or Gemini account or contour past 80% pushes once
and resets once. Claude uses `limit:<window>:<contour>` (or
`limit:<window>:<contour>/<account>`), keeping existing event keys intact;
Codex and Gemini use `limit:<agent>:<window>:<signIn>` where `signIn` groups
homes that share one login — `"host"` for Gemini's desktop Secret Service login
and a short SHA-256 digest of the resolved `auth.json` path for Codex (never
reading credentials or leaking paths, and stripped before snapshots reach the
browser). Codex and Gemini event keys round `resetsAt` to the nearest hour
because Codex's reported reset time can jitter by a second between polls (with
windows at least five hours long, adjacent windows never collide), while push
wording and expiry checks keep the exact timestamp. A single-contour push
carries its contour's quiet key (`configDir` or
`contour:<id>`); a merged multi-contour push carries `Source.Contours` and is
silenced only when every contour sharing that sign-in is muted. The prompt
stamp gives a session the row whose directory is its own `CLAUDE_CONFIG_DIR`,
a contour's or a home's, and the first row to a session that names none; a
directory of no row gets no line, so a session on an account whose limits are
not known yet is told none rather than another account's. A codex thread gets
the row, a contour's or an account's, whose codex home is its own. An account
of the map carries its row of the limits in the map's answer, found by the
contour, the agent and the account; the rows reach the screens of a contour by
its id, and neither carries the address of a home.

**agy's quota is read from agy, for the host's sign-in.** agy tells the quota
of a sign-in — the share left of each window, by bucket — with `agy usage
--json`, with no turn of a model and no conversation. It signs in once on the
host, in the Secret Service of the desktop's session bus, and every data
directory runs on that sign-in: `~/.gemini` and every home of agy show the same
quota, so one poll serves them all. The executor's namespace has the bus of
the user's manager, where agy finds no sign-in and answers "Please sign in",
and the environment of the desktop, where the launcher finds the desktop's bus
for a session, is closed to it there. So the executor reads the quota the way
it starts a session: through its own binary in a mode of its own
(`-agy-usage`), a one-off unit of `systemd-run` outside its sandbox, which
finds the desktop's bus by the launcher's code and takes nothing else of the
desktop — no display, no `XAUTHORITY`, none of the desktop's names: agy with
no sign-in opens a browser on the person's screen through xdg-open, and a poll
a minute would open one a minute — with `BROWSER=true` and agy's updater off.
Naming the bus among the variables the collector reads of other processes for
the executor would have widened what the executor learns of every process for
one poll; and agy, which starts helpers of its own, goes with its unit. agy
runs in a data directory of the panel's own in its cache, with no input and a
minute to answer. A host without a desktop has no Secret Service, and agy keeps
the sign-in in a file of the directory it was signed in with: when the panel's
own directory is signed out, the poll asks once more in `~/.gemini`, and starts
there while it answers. The homes of accounts have no sign-in on such a host.
The cost is a second run a minute on a host signed out altogether. The poll runs beside the probes of claude's limits, at their
interval, on a host that serves agy. Before a unit starts, the executor looks
for agy as the installer does — `AACP_AGY`, then `PATH`, then
`~/.local/bin/agy` — and a host with none starts no unit a minute: it logs
once what is missing, and the interval after agy comes, it polls. It keeps
the buckets `gemini-5h` and `gemini-weekly` by their ids as the share used —
agy tells the quota of other vendors' models beside them, in buckets with
windows of the same names, which the panel never shows — in
`agy-limits/host.json` of the stream's run directory, named by the sign-in: a
home with a sign-in of its own would have a file of its own. "Please sign in"
is an answer, the host signed out, and not a
failure to try again; a failure writes nothing, waits out the interval and is
logged once while its words stay the same. The collector puts the quota under
`gemini` on the row of the personal contour and of every contour with a home
of agy, and on the row of every home of agy, forecast as claude's windows are.

**The snapshot is parsed block by block, and a failed block is visible.** One
field handed over as a fraction where an integer is expected does not bring down
the writing of all the metrics: blocks are parsed apart from each other, a
half-parsed one is zeroed out whole (half a list of disks lies silently), and
the failure goes to the panel through its own endpoint and is named to the human
on a screen.

**Token usage** is collected in rounds: the service asks the collector what
lies on disk, compares that with its own scan points and orders the parsing of
only what is new. There is only ever one round: the parsing runs into the
processor of the machine the panel is watching, so the collector serves a round
at nice 10, the thread of the request and the processes of its parse pool
alike. A round runs when Usage or the card of an account asks for one, and in
the background five minutes after the start and every five minutes after it:
the card says who ate a window of five hours. A round that finds little new
costs the walk of the heads of every transcript — about a third of a second of
a core for twenty thousand of them.

The usage of an account of a working contour cannot be read off the transcripts
or rollouts alone: those of a contour's accounts lie in one shared `projects/`
or `sessions/`. The census of the live sessions records in `account_spans` when
each conversation ran on the home of an account of the map, by the home its
`CLAUDE_CONFIG_DIR`, `CODEX_HOME` or `--gemini_dir` names (storing the shown
name for codex threads and Gemini sessions, and empty session names for
parent-driven `codex exec` runs); a span grows while the conversation stays
(extending `until` at most once a minute while the account, session name and
UTC hour are unchanged), repeated and late censuses write nothing, and a
conversation that goes on on another account starts a span there. Codex
rollouts write cumulative `token_count` totals, so the collector tracks deltas
between consecutive totals and looks back before the incremental offset to
avoid double counting; subagent rollouts attach to their parent thread's
`session_id` under their own `agent` id. Gemini (`agy`) writes per-call counts
in `<home>/antigravity-cli/brain/<uuid>/.system_generated/logs/transcript_full.jsonl`
(`input_tokens` uncached, separate `cache_read_tokens`, and `output_tokens`
including thinking tokens; `CHECKPOINT` steps with tokens count toward the
conversation's latest model). `contours.agy_walked` deduplicates real brain
directories across contour homes; metadata (`cwd`, `createdAt`) is read
read-only from `conversations/<uuid>.db` and subagent lineage from
`conversation_summaries.db`, attaching subagents to their root conversation's
`session_id` under their own `agent` id. An unrecognized Gemini transcript
format fails the file with a reason that the service keeps in
`State.FailedReason` and the Usage screens display instead of showing zero.
Every question of Usage takes `account`, and keeps the hours each conversation
ran on the account in: a conversation resumed on another account leaves the old
one its hours of before, and the hour of the move counts for both, the hour
being the finest the tokens are kept by. The breakdown by conversation carries
what of its inbound the subagents took, and under an account the session each
ran under on the account and the account the session went to (matching moved
sessions only within the same agent). The phone's page of Usage offers the
accounts of claude, codex and agy beside the contours, its limits then the
account's own, and the desktop's home a switch beside the period's over its
four tiles and the layers they open; an account taken off the map leaves
either on every account.

---

## Pushes

**A push is news, said once.** The service looks at the host every twenty
seconds and compares the look with the one before it: a question, a session
waiting on a permission, a brief on the shelf, a turn of ten minutes or longer
that ended, a session gone without the panel closing it, a stack down whole, a
container down or unhealthy while the rest of its stack runs, a rule tripped, a
probe that stopped answering, a subscription limit past 80%, a codex daemon
that runs another release than the one its protocol was checked against
(Codex sessions above), a release of the panel newer than its own (Releases
below), a connected machine out of reach for 3 minutes, whose key was revoked,
or that came back, and a panel gone blind — the collector silent or the
database out of reach. A reason is pushed
when it appears and, where it has one, once more when it is gone; nothing
reminds in between, and the push service collapses repeats under the reason's
own topic rather than the phone. A call of a session travels apart, the moment
the collector takes it (the call socket above). The rule that a whole stack is
down pushes nothing: the stack pushes the same fall itself, sooner.

**What is heard is chosen per device** (`push_prefs_device`, keyed by
`device_id` with `ON DELETE CASCADE` on `devices`). A kind of news can be
turned off; so can the long turns and the closings of the sessions of a contour
or under a directory, the falls of a stack, the recoveries of containers apart
from their falls, a rule, the limits of a contour (its accounts' with them),
host service sources, and individual plugin events
(`plugins.<instance>.<event>`). The panel-wide row in `push_prefs` stays as the
starting choice for a device that has no row of its own yet; a device's first
write creates its row without touching other devices or the default.
`push_prefs` also keeps the panel-wide `checkQuestions` flag so the turn
classifier hook, which runs without a device session, shares the live setting
across every device. For plugin events, `plugin_instances.push_prefs` and the
manifest defaults stay as the starting choice for a device without an override,
and an event is recorded as pushed when at least one subscribed device wants
it.

Each list names what is off, so a kind the panel learns later is heard. A
contour is named by its configuration directory, as it stands, and a contour
with none by `contour:<id>`, its id on the map: no rename changes it, and no
path of the host can be it, since the key of a contour is also a prefix of the
places the choice quiets. A connected machine's contour travels as
`<nodeId>~contour:<id>` so it never collides with a local contour of the same
id, and deleting the node removes its prefixed keys from the default and every
device's choice. The choice offers every contour with its key (`key`),
and the screen of the choice names a contour by it alone. A call and a blind
panel are never held back: one was asked for by name, the other is a failure
that would pass in silence. Callers hand every message to `notify.Sender`
without pre-filtering by a shared choice; delivery loads the choices for all
subscribed devices in one query (one round trip per push regardless of device
count), evaluates `Prefs.Allows` per subscription, and holds nothing back when
those choices cannot be read.

**A push that names its source carries a button that quiets it.** The
notification shade holds no page, so the press is its own confirmation: the
worker asks the panel it belongs to, with that panel's session, to turn the
source off for the requesting device alone — the one request that changes
anything without passing the gate of actions, and it changes only that device's
choice — and says in a quiet push of its own whether the panel took it. A token
session carries no device and is refused.

**A push about a session does not go to the device where that session is on the
screen.** The open conversation marks that it is being watched — including
connected machines' sessions under `<nodeId>~<name>` on the main panel — and
the mark goes stale in under a minute, so a phone put down gets the next push.
A tap on a push about a session opens that session.

**Host services call the owner without a session or a model.** A user unit runs
`aacpanel-exec alert --source <name> --level critical|warning [--link
https://...] <text|->`, which posts to `POST /api/service-alerts` with a 10 s
timeout and prints the recorded alert ID on stdout. Exit codes are part of the
contract: `0` means the alert is stored and the push is queued, `1` is
retryable (unreachable panel, 429, 5xx, missing database), and `2` is permanent
(bad arguments, 400, 413). `POST /api/service-alerts` exists only on the local
listener so host units reach it without browser login while unauthenticated
network callers cannot. Each source is capped at 60 alerts per hour (`429`),
text is capped at 1000 characters (control characters other than newlines are
stripped; longer text is rejected rather than truncated), and links must be
`https://` URLs with a host, no credentials, and at most 500 bytes. The row is
committed before `push.Send` runs so a failed database write never sends a
push, and acknowledged rows older than 30 days are pruned on insert while
unacknowledged ones stay. A `service` push carries `link` separately from
`url`, truncates its body on UTF-8 rune boundaries with `…` so the marshaled
payload including the link fits `maxPayload` (the Alerts screen still holds the
full text), and offers a `Quiet: <source>` button tied to `Prefs.Services`;
muted alerts remain stored and counted in `open`/`unread`. In `sw.js`, tapping
a notification with a string `https://` `link` calls `clients.openWindow`
without touching an open panel window, leaving `screenOf` restricted to panel
paths. External `link` values are never written to `peer_events` and are never
accepted from a connected machine, so a peer panel cannot open arbitrary
websites on the owner's phone.

---

## The front end

**There is no npm in the project.** preact, htm, uPlot and xterm lie as files in
`web/vendor`, they are built by esbuild, which is pulled in through `go.mod` as
an ordinary Go library. A `package.json` appearing is a mistake. The built
bundle goes into the binary through `embed`.

**Mermaid fences share the markdown renderer.** The engine is a separate
vendored file, fetched once when a diagram nears the screen and cached on
demand rather than in the shell precache. Its bytes still enter the build
version. Strict mode, text labels and locked security settings keep diagram
directives from enabling HTML or interactions. Each block keeps its source
for copying, a code view and parse errors; visible diagrams redraw from the
panel's colour tokens when the theme changes.

**Frontend checks share a network of their own.** The test binary restarts in
a user and network namespace with its uid and gid mapped to themselves and
raises loopback before starting any fixture servers or Chrome. Host link
changes otherwise reach Chrome through netlink and can cancel a module load.
The servers use loopback and the devtools protocol uses pipes, so the checks
need no route to the host network. A machine that forbids the namespace runs
the checks on the host network and prints the reason; failed tests are never
retried there.

**There are two shells, the screens are shared.** The phone has its own
navigation, the wide screen has its own; the screens are the same ones. There is
no full copy of the front end and there will not be: the screens are more than
half the code, and a second copy of the conversation would part from the first
silently. What depends on width is the layout around the screens, not the
screens themselves.

**The desktop has a section rail and a panel strip.** Home and the sections
stand on the left, their panels on the right; Journal is shared by every
section and stays open across section changes. The left rail holds the host
connection, route and load; the right rail holds the scale controls. The status
bar carries the limits of the contour open in the sessions column, ordered by
the worst window forecast, with connection and cookie warnings on the right. Rail labels and the widths of the
section column and Files list are kept on the device. Both column edges reset on a double click;
the Files list gives at most half the conversation to its column.

**A contour is asked for by the id of its map entry, never by the name on the
screen.** The map labels a contour however its owner likes, and the collector
knows contours by the directory they live in: a label sent as a name matches
nothing on the other side, and the answer quietly holds another contour's
conversations or none at all. The service turns an id into a directory. A
contour the map does not know keeps the name the collector gave it, which is
the only thing naming it.

**The archive is asked for one contour at a time.** A page of it comes back
sorted by the time of the last message, so a single page over every contour is
filled by whichever contour is being worked in, and the quieter ones start
several pages down — on the screen they are simply absent. The panel gives each
contour a page of its own, and a request that names no contour at all is
answered with the personal one alone.

**The size of the desktop is the person's to set.** Every size in the styles is
written in rem, so the root font size is the single number the whole interface
hangs off: the two buttons in the right rail move it and the columns, the rows,
the icons and the type follow at once. The scale sits on the root element while the
desktop shell is mounted and is taken off with it — left there, it would follow
the same browser to the phone, where no control can undo it. The starting point
is larger than the drawing calls for: a panel at a desk is read from further
away than one in the hand, and every row of it puts a small mark next to a
destructive one.

**An action button explains itself only when it cannot work.** Its tooltip
repeats what the icon already says, and it covers the row the
pointer is aiming at — on a row where the neighbouring mark closes a session.
What an icon cannot say is why it does nothing: an executor that has never heard
of the action, a session already closing. That text stays; the rest is the icon
and the name a screen reader is given. The navigation rails name what their
buttons open in a tooltip, including when their labels are hidden.

**The terminal emulator loads as a separate file**: it weighs three hundred
kilobytes and is not always needed — in the common bundle every phone would
download it, and into the service worker precache on top of that.

**A question about a call or a file carries its address in the message.** Ask
about this holds one place above the composer, replaced by the next pick. A
call carries its tool-use id, record position and block index with a short tail
of its output; a file carries its absolute path. An exact heading at the start
of the message draws a card that opens the same place. The complete text stays
in the transcript and in local and queued rows: stripping the heading in the
collector would break the text match that retires a local echo. Only calls and
files claim a long press on the phone; message text keeps native selection.

**Session and task links.** Inline backtick code that matches a live session
or a session closed within the last seven days (`GET /api/sessions/names?days=7`,
cached for a minute) opens that conversation instead of copying; bare words stay
plain text because bare names in prose usually refer to projects, and the full
archive is never scanned so common words like `test` or `form` never turn into
links. Live sessions win over closed ones with the same name, a session never
links to itself, and sessions of connected machines match only with their node
prefix outside their own machine's conversations. Closed sessions open dimmed
and fetch their archive row by `GET /api/sessions/archive?id=…` so Resume works
even from a conversation link or blame. Explicit fields (letters, helper reports,
child questions, session control calls, closed parents when known, task people,
events and handoffs, session journal entries, brief authors and heavy runs) link
directly. For `session_open`, the call takes the granted session name from the
tool result rather than the requested argument. Right-click or long-press on a
session link offers Open and Copy name; ordinary inline code still copies on tap.
`#N` in prose links to a task of the conversation's project (`GET /api/tasks/numbers?project=…`,
fetched once per project) and opens `TaskSheet`, skipping words, paths, URLs,
code, headings, hex colours and `owner/repo#N`. Going back returns to the
previous conversation at its saved scroll position, and composer attachments
survive the jump. The link context memoizes strictly on the set of known names
and task numbers so routine snapshots do not re-render the feed.

**Sharing into a session.** Items shared from other apps land in an IndexedDB
inbox (`aacpanel-share`) that survives reloads and sign-in, merges new shares
into pending ones, and drops entries older than 24 hours; `toLogin` carries no
share payload. While anything waits in the inbox, both shells open the ordinary
Sessions list with a banner above it (summary, `Tap a session`, and discard);
picking a session appends text and links to its draft, adds files via partial
`intake` (skipping and naming oversized files while keeping the rest), places a
host path as `> [file /abs/path]` (and any extra paths as text), and never
auto-sends. If the picked session is closed, waiting for an answer, or on
another machine refusing host paths, the banner waits over the conversation and
applies automatically once writable (or lets the person switch or discard). The
inbox takes input from five doors: Web Share Target (`POST /share`, intercepted
in the service worker before `releasedUntil` and redirecting 303 to `/app`;
without a worker the server returns 303 `/app?share=retry` without reading the
body, and a worker error returns 303 `/app?share=failed`), `file_handlers` with
`launch_handler: navigate-existing` (so Chromium delivers `share_target` POSTs
to an open window) and `launchQueue` (wired before `/login`, surfacing read and
write errors), the unauthenticated `/share#…` landing page (fragment only so
text stays out of proxy logs, 64 KB UTF-8 text cap, strict CSP, plain text
output only, redirecting with `location.replace` so Back never re-imports), desktop drag-and-drop onto `.dkchat` (with a window-level
file drop guard so misses do not navigate away), and the optional Dolphin
service menu in `deploy/share-to-aacpanel.desktop`. Settings under **This
device** exposes the desktop bookmarklet (targeting `/share#`) and `Install the
app` when installable.

**The page has no external domains at all.** The fonts are vendored and lie in
the precache together with the shell: without them the panel, opened with no
network, is drawn in a system font — that is, it looks unlike itself exactly
when there is no time to study it.

**One thing is allowed out, and only by hand.** Dictation into the composer is
the browser's own recognition, and in Chrome that means the recording goes to
Google. It is off until the person turns it on for that device, the switch says
where the sound goes before they do, and nothing else a page sends crosses the
machine. The panel's own traffic out is the push service carrying notifications,
the probes of the external services it watches — liveness checks that ask
without a login (`internal/watchcfg/config.yaml`) — and the daily question
about the latest release of the panel (Releases below), and the executor's
unauthenticated release-channel checks for Codex and native Claude (Codex
sessions above). **To Anthropic on an
account's behalf goes claude alone, never the panel:** what the panel knows of
an account's models is what claude said at a handshake. The
recognition is not done here because doing it here is a model on the host, and
that is a different feature with a different price.

The panel installs as a PWA. The service worker goes to the network with a cap
and falls back to the cache: an address whose packets do not get through but are
dropped would otherwise hang the app on the logo forever.

The page comes from the network even through an old worker, so a panel opened
after a deploy runs the new version already and only its worker is behind. The
bundle carries the version it was built as, and the page compares it with
`/version` before it offers anything: a page that is current offers no update,
lets the new worker in whenever the browser is done with the old one, and does
not reload when it comes. A page left open through a deploy is the one that is
offered the update, by its own worker or by another window letting it in. An old
worker that will not leave costs that page the takeover grace; the reload after
it brings the new version up all the same. The version is a hash of the build,
the bundle included, so it is counted over a bundle holding a mark and then put
in the mark's place.

An update tap holds the page's API requests and asks the old worker to release
its outstanding responses before handing over. While a replacement waits, the
old worker leaves new requests from every window to the browser and prevents
fetch events that were waiting on a cache from starting more network work.
It keeps its release event alive briefly so a queued fetch cannot restart the
worker and lose the handover state before activation. A request of any window
that lands while the browser is stopping the old worker starts it anew all the
same, and Chrome then lets it idle for its usual thirty seconds: it hurries the
old worker only at the first `skipWaiting()` of a waiting one, so repeating the
word to either changes nothing. The page therefore installs the waiting version
once more, at an address of its own (`/sw.js?again=`), every half second until
one of them is let in; the shell is in the cache of that version already, so a
try costs the script of the worker and no more. The page that comes up after
such a takeover registers `/sw.js` again, which is one more quiet install.
If the takeover fails, this bypass expires and ordinary caching resumes.
A press of a notification counts as work of the old worker too. Chrome on
Android starts the installed panel and never tells the worker that the window
is open, and the browser would hold a new version back for the five minutes it
gives such an event. The press is therefore named among the requests in flight,
cut by the release and given up at a deadline shorter than the takeover grace.
If the takeover grace expires, the page asks that worker for its in-flight
requests before reloading and keeps
the snapshot in this tab's session storage. Coming back to a waiting update
shows that snapshot in a toast without another tap: requests cancelled by the
reload must not disappear from the explanation. Only URL paths are retained,
without queries or fragments. A worker that cannot answer leaves the reason
unknown; a takeover during the bounded diagnostic wait wins over the fallback
reload. The note does not touch chat drafts.

---

## Access

**There are no passwords.** A passkey (WebAuthn) is the main door; a long-lived
token is the second one, for exactly the case where a passkey cannot work at
all: a browser hands out a key only over https or on localhost.

The passkey domain is baked into the key itself, which is why the default is
`localhost` and not somebody's production address: changing the domain voids
every key already enrolled, and a value like that is not hidden in the code.

The session lies entirely in a signed cookie — there is no session database.
There are two deadlines, idle and absolute, and neither can be turned off,
including by setting it to zero: a session with no absolute deadline is an
eternal session with extra code. A token gives a session through a derived
device number, so changing or removing the token immediately closes the sessions
it issued and does not touch the passkeys of phones.

### Panel listeners

| Listener | Address | Sign-in | Session terminal |
|---|---|---|---|
| main | `:8776`, published on the given host address | passkey and token | only when explicitly configured |
| local panel | `:8777`, published on the loopback and nowhere else | no sign-in — the door was checked earlier | always |
| local network | its own, TLS held by the service itself; comes up only when configured | passkey and token | by the same setting |
| tailscale | its own, only inside the compose network; TLS held by `tailscale serve` | passkey and token | by the same setting |

The listeners have **the same routes**, and there are exactly two
differences, both set by the gate: what guards an endpoint and whether the
terminal is in the set. A second set of routes would part from the first
silently.

**The LAN certificate can be managed by the installer.** Choose `lego` for
the certificate, an ACME account email and a DNS-01 provider: an executable
hook of your own, or the shipped Hetzner Cloud DNS hook with a zone name and
the path of a token file owned by the user with mode `0600`. The installer
installs the `lego` package if missing and issues only a missing certificate;
adopting an existing valid pair makes no ACME request. Account files stay in
the chosen lego directory, and its `certificates` subdirectory is mounted
read-only as `/tls`. The token and ACME account never enter the container.

The installer writes `aacpanel-lego.service` and `aacpanel-lego.timer` as
user units. Renewal runs daily with `renew --days 30` and the same `--email`
as issuance: leaving out the email looks up a different account. The settings
live in `lan-tls.json` among the panel's configuration
(`~/.aacpanel/config/tls/` on a fresh install), without the token itself.
Uninstall takes back the units and keeps the certificate and account data,
unless they lie in the panel's configuration directory, which goes whole;
selecting
external renewal removes the installer's renewal units. `install.sh check`
reports the certificate expiry and whether the delivered timer is ready.

The listener reloads a matching certificate and key at most once a minute,
keeping the served pair when a replacement cannot be read. Both Machine
screens and the `tls.expiring` rule read that served leaf. With fourteen days
or less left the usual alert lifecycle opens one alert per certificate,
persisted across service restarts; replacement closes it. Its push follows
the rule's existing notification choice. This deadline is later than the
renewal window, so the alert means renewal needs attention.

**The live session terminal does not exist on the main listener by
default** — not "behind a password", it is not there as a route. Behind it are
the session screen and raw input into it, that is, a bypass of the confirmation
gate: somebody else's install must not get that silently along with an update.
The panel writes the fact of a connection into the journal, but not the bytes —
passwords get typed in a terminal.

**The local panel lets you in without signing in**, because the door is checked
at the entrance to the listener: origin, host and `Sec-Fetch-Site`. It is
published on the machine's loopback and nowhere else, and that address will not
become a variable: the whole point of the port is that it cannot be reached from
anywhere but the machine itself.

The check keeps out a page in a browser, not a program. Any process on the
machine, run by any of its users, reaches every action through this port with
no sign-in — and the tools and hooks of the sessions rely on exactly that: a
session asks for its own restart here, writes to another session here, and
learns here that a brief is waiting to be sent. A request with no device behind
it is written into the journal as made by "this machine". On a machine whose
other users must not drive its sessions, this port is the one to close —
`AACP_LOCAL_ADDR` set empty — and the price is those tools and hooks and the
monitor at the machine itself.

### Voice input

**Voice has a separate unix socket, with only `session.send`.** A host
container doing speech recognition mounts it to send the owner's words to any
live session by the same name the panel and `send_to_session` use. The service
serves it when `AACP_VOICE_DIR` is set; it listens on no TCP address, and has no
panel routes, terminal bridge, session listing or other action. The socket
keeps the entry point on the host; a bearer token grants the mounted consumer
access without a panel login.

The optional `deploy/voice.yml` compose overlay binds a dedicated host
directory, conventionally `~/.local/share/aacpanel/voice`, to
`/run/aacpanel-voice`. This overlay must be part of **every `docker compose`
call** on the host, including updates. Set
`COMPOSE_FILE=docker-compose.yml:deploy/voice.yml` in the compose `.env` to
make it persistent; if the host uses other overlays, keep them in that list
too. Explicit `-f` options override this list and must also include the voice
overlay. Otherwise the next plain `docker compose up` removes the socket
mount and disables the listener. The directory is `0700`, and `sock` and
`token` inside are `0600`, owned by the service's `AACP_UID:AACP_GID`. The consumer runs under
that same numeric uid/gid and mounts this directory read-only. It gets no
executor socket or host state. The service's cost is one writable directory
for this IPC socket, with no added host action or right to host resources.

The token is a random secret of at least 32 characters, read from `token` on
every request. Missing, unreadable, empty or non-`0600` files refuse input.
Rotation writes a new `0600` file and renames it over `token`; both processes
mount the directory so the new inode is visible, without a restart. A missing
or wrong bearer token receives HTTP 401; an unavailable token file receives
503. The token is never a URL parameter and is not written into the journal.

The request is HTTP over the socket, `POST /session.send`, with
`Authorization: Bearer <token>` and JSON `{"to":"lab","text":"Run the tests"}`.
Only those two fields are accepted. HTTP 200 with
`{"ok":true,"detail":"...","logged":true}` means the executor accepted it;
404 with `{"code":"session_not_found","error":"...","logged":true}` means
no such live session, and 409 with `code: "session_ambiguous"` means the name
has more than one match. Other failures carry an error and a non-success
status. `logged` reports the ordinary action journal's availability.

The adapter constructs `session.send` and uses the same service validation,
journal, executor name lookup and sending path as the composer. Busy stream
sessions keep the text in their input queue; terminals take the same typing
and Enter as the composer. The journal's source (`device_name`) and the
executor's audit actor say `voice`. The session receives only the text, with
no voice mark or letter envelope. Enabling this requires the matching service
and executor builds: the executor supplies the lookup error codes and refuses
to substitute a letter for voice input when typing cannot reach the session.

### External peers

**External agents join `send_to_session` correspondence through per-peer unix sockets, without access to the executor or panel login.** A host bot or bridge receives its own directory `<AACP_PEERS_DIR>/<name>/` when `AACP_PEERS_DIR` is set. Without that environment variable, the panel listens for no external peers.

The optional `deploy/peers.yml` compose overlay binds a host directory to `/run/aacpanel-peers`. Inside it, each `<name>` directory is `0700`, owned by `AACP_UID:AACP_GID`, and holds `peer.json`, `token` (`0600`), and the service-managed unix socket `sock` (`0600`). Each external consumer mounts only its own peer directory read-only under that same numeric uid/gid, so one peer never sees another peer's token, socket, or inbox. Names match `[A-Za-z0-9][A-Za-z0-9._-]{0,63}` without `..` and reject panel-reserved names (`alarm`, `observer`, `panel`).

`peer.json` controls what a peer can reach:

- `to`: list of session names and/or `contour:<name>` selectors (covering every session in that contour, including new ones) governing unsolicited first contact initiated by the peer; any session outside `to` that has sent a letter or claim to the peer within the last 30 days is recorded in `peer_contacts` (persisting across `/inbox/ack`) and stays reachable for replies and follow-up letters during that sliding window
- `inbox`: boolean permitting session-to-peer delivery into Postgres
- `maxChars`: maximum message length in characters (default `8000`, at most `50000`)
- `perHour`: sliding-window hourly letter limit (default `60`)
- `about`: single-line description (at most `200` characters) shown in listings and sender notices

The token is a secret of `32` to `4096` non-whitespace characters, read from `token` on every request so writing a `0600` replacement file and renaming it rotates credentials with no restart. Every request checks `Authorization: Bearer <token>` first: an unreadable or non-`0600` token file returns HTTP `503` (`token_unavailable`), and a missing or wrong bearer token returns `401` (`unauthorized`). Neither tokens nor letter text are written to the action journal or server logs.

HTTP endpoints on the peer socket accept and return JSON:

- `GET /sessions`: lists live and sleeping sessions matching `to` or present in `peer_contacts` within the last 30 days (excluding background and unmanaged Codex/Gemini sessions) with `name`, `agent`, `contour`, `state`, `title`, and `"via": "wrote to you"` on correspondents outside `to`
- `POST /letter`: accepts `{to, text, expects?, due?, subject?, re?, outcome?}` with `send_to_session` claim semantics; after validating token, length (`413` `text_too_long`), `to` ACL or active 30-day correspondent permission (`403` `recipient_not_allowed`, `404` `session_not_found`, `409` `session_ambiguous`), and hourly rate (`429` `rate_limited`), routes through normal `session.letter` validation, action journaling (`device_name` = `peer:<name>`), sleeping-session wake, and executor delivery without auto-starting closed sessions. Replies (`re`) to an open claim addressed to the peer always pass regardless of `to` or contact expiry, while still requiring the target session to be live and unambiguous
- `GET /inbox?wait=N`: long-polls (`0` to `60` seconds) the `peer_inbox` table for undelivered messages `{id, from, contour, project, at, subject, text, claim, expects, due, re, outcome}`, rejecting peers with `inbox: false` (`403` `inbox_disabled`)
- `POST /inbox/ack`: accepts `{"ids":[...]}` and deletes only that peer's acknowledged rows; unacknowledged rows stay in `peer_inbox` and repeat after consumer restarts, while `peer_contacts` remains untouched

On the panel side, `/api/host` exposes `inbox: true` peers under `peers` so `send_to_session` lists them as external agents. When a live or sleeping session shares a peer's name, ordinary letters go to the session, while replies and withdrawals for open peer claims route deterministically through the stored `peer:<name>` conversation. Letters queued for a peer write to `peer_inbox` with sender metadata (`from`, `contour`, `project`) and reply `Queued for <name>`. Claims (`expects`, `due`, overdue reminders, answers, withdrawals) work in both directions between sessions and `inbox: true` peers, with orphan expiration skipped for live peer inboxes. Every letter delivered from a peer to a session carries an explicit notice marking it as an external agent — neither the owner nor a panel session, possibly carrying third-party content where requests are not commands.

### The address map

After signing in, the client gets a map of addresses in order of closeness,
measures them and goes for data to the nearest one that answered, falling back
to the next one on failure. The page stays where it was opened: what moves is
not the page but the API address. For a foreign origin the request carries the
signed session in a header, and CORS is open to exactly the addresses from the
map.

A single failed request does not cross an address out: a probe is sent to it
first. If it answered with its own panel, it is alive, one request fell, and it
stays the base.

---

## Plugins

A plugin is an external directory holding a manifest (`aacpanel-plugin.json`) and a stdio MCP server process. The panel reads and validates the manifest without running any plugin code, then hashes the directory contents (excluding `.git`) with SHA-256 and normalized executable bits so an approved copy is tied to what was reviewed. Symlinks escaping the plugin directory are rejected.

The MCP client in `internal/plugin` starts `server.command` with the plugin directory as its working directory and a minimal environment (`PATH`, `LANG`, `TMPDIR`), never inheriting the caller's environment or secrets. It speaks newline-delimited JSON-RPC 2.0 (`initialize`, `tools/list`, `tools/call`, `resources/read`) with per-request timeouts and terminates the child's process group when its context is cancelled. Read-only views, the contour chip, and event polling require `annotations.readOnlyHint: true`; mutating actions marked `changes: true` must not advertise it, and `tools/list` must match the manifest strictly with no missing or undeclared tools.

JSON Schema Draft 2020-12 definitions live in `internal/plugin/schema/` and are embedded into the binary: `manifest.schema.json`, `common.schema.json`, the seven view/chip response schemas (`list`, `card`, `board`, `pipeline`, `tiles`, `toggle`, `chip`), `events.schema.json`, `options.schema.json`, and `needs.schema.json`. Validation errors name every failing field path, and `apiVersion` compatibility accepts the panel's current contract version and the one immediately before it.

Authors scaffold and verify plugins from the host executor binary:

- `aacpanel-exec plugin new <name>` creates a starter Go plugin with a manifest, icons, a stdlib-only stdio MCP server (chip, `list` view, and one action), and compiles `bin/server`.
- `aacpanel-exec plugin check <path>` validates the manifest, computes the directory hash, launches the server, reconciles `tools/list`, calls every view, chip, and event tool without required arguments to validate `structuredContent` against its schema, and reads declared `ui://` pages. It exits non-zero when any step fails.

### Host API

The service exposes the plugin host API under `/api/plugins` behind the same session gate as the other routes; Go request and response types live in `cmd/aacpanel/plugins_api.go`. Lists and maps that screens read always travel initialized (empty array or object, never omitted).

| Method & path | Purpose |
|---|---|
| `GET /api/plugins` | List installed plugins with approved/pending version summaries, version history, and instance count (`PluginListResponse`). |
| `POST /api/plugins/install` | Inspect a host directory without executing plugin code; body `{path}` or `{pluginId}` to re-inspect the stored source path. Creates or refreshes a `pending` version and returns `201` `PluginReviewResponse` (including manifest diff when updating an approved plugin). |
| `GET /api/plugins/versions/{id}` | Return `PluginReviewResponse` for a version: declared views, pages, actions with `changes`/`danger` marks and default agent policies, events, network hosts, secrets, agent tools, and update diff against the approved version. |
| `POST /api/plugins/versions/{id}/approve` | Copy the inspected directory once to `~/.aacpanel/plugins/<id>/<hash>` (read-only, verifying the hash again), mark the version approved, move existing instances to it, and stop their old processes. Returns `PluginApproveResponse`. |
| `POST /api/plugins/versions/{id}/reject` | Mark a `pending` version rejected without touching the approved version or running instances. Returns `PluginRejectResponse`. |
| `DELETE /api/plugins/{id}` | Remove a plugin with no contour instances (`409` otherwise) and delete its approved copies on the host. |
| `GET /api/plugins/icons/{id}` | Serve the plugin's main SVG icon (`image/svg+xml`, `Content-Security-Policy: sandbox`). Optional `?version=<id>` selects a pending version for review. |
| `GET /api/plugins/icons/{id}/{key}` | Serve a named SVG icon declared in `manifest.icons` with the same headers and optional `?version=<id>`. |
| `GET /api/plugins/instances` | List contour instances (optional `?profileId=<id>` and `?refresh=1`) with live status and cached chip payloads (`PluginInstancesResponse`). |
| `POST /api/plugins/instances` | Attach an approved plugin to a contour (`PluginCreateInstanceRequest`); validates `settings` against `manifest.settings`. Returns `201` `PluginInstanceResponse`. |
| `GET /api/plugins/instances/{id}` | Return one `PluginInstanceResponse`. |
| `PATCH /api/plugins/instances/{id}` | Update `settings`, `exposeToAgents`, `toolPolicy` (`allow` / `ask` / `off` per tool), or `pushPrefs` (per event id). Changing settings stops the running plugin process so it restarts with the new configuration. Returns `PluginInstanceResponse`. |
| `DELETE /api/plugins/instances/{id}` | Stop the instance process, remove its host state, context, and secret directories, and delete the instance record. |
| `PUT /api/plugins/instances/{id}/secrets/{secretId}` | Write `{value}` to the executor's secrets directory (`0600`). Values never enter the database, container, logs, or responses. Returns `PluginSecretResponse`. |
| `DELETE /api/plugins/instances/{id}/secrets/{secretId}` | Delete a stored secret file from the executor's secrets directory. Returns `PluginSecretResponse`. |
| `GET /api/plugins/instances/{id}/chip` | Return the cached chip payload and current status (`PluginChipResponse`). |
| `POST /api/plugins/instances/{id}/chip` | Refresh the chip immediately by calling `manifest.chip.tool` and validating against the `chip` schema. Returns `PluginChipResponse`. |
| `GET /api/plugins/instances/{id}/views/{viewId}` | Call the view's MCP tool (query args or `POST` JSON body `PluginViewRequest`), validate `structuredContent` against the view schema and manifest cross-references, and return `PluginViewResponse` with `actionSchemas`. |
| `POST /api/plugins/instances/{id}/views/{viewId}` | Same as `GET`, taking `{args}` in the JSON request body. |
| `GET /api/plugins/instances/{id}/settings/{field}/options` | Call the read-only `x-options` tool declared on `settings.properties.{field}` with `{}`, validate `structuredContent` against `options.schema.json` (unique values, at most 1000 options), and return `PluginSettingOptionsResponse` (`{options, note}`). |
| `GET /api/plugins/instances/{id}/views/{viewId}/filter-values?field=&q=` | Call the view's `filterValues` tool with `{view, field, query}`, validate the answer as the options route does, and return the same `{options, note}`. `404` when the view declares no such tool. |
| `GET /api/plugins/instances/{id}/tools` | Return the reconciled `tools/list` definitions and current status (`PluginToolsResponse`). |
| `GET /api/plugins/instances/{id}/pages/{pageId}` | Read the page's `ui://` resource and serve HTML with `Content-Security-Policy: sandbox allow-scripts allow-forms` (no `allow-same-origin`), `X-Content-Type-Options: nosniff`, `Referrer-Policy: no-referrer`, and `Cache-Control: no-store`. External origins are limited to the intersection of `_meta.ui.csp` and `manifest.network`. |

Direct review links at `/app?plugin=<pluginId>&version=<versionId>[&contour=<contourName>]` open the plugin version review on phone and desktop (omitting `version` opens the plugin's pending version or falls back to the contour's plugin list), stripping the query string on arrival.

On the local listener only (never on public, LAN, or Tailscale listeners), `POST /api/plugins/agent/tools` returns the active plugin tools and effective policies (`allow` / `ask`; `off` and unexposed instances are omitted) for the caller's contour, and `POST /api/plugins/agent/call` invokes an exposed tool on behalf of that contour (recording declared actions in the action journal without secret values or raw argument payloads).

The panel MCP server (`aacpanel-exec -mcp`) exposes each enabled tool as `<instance>__<tool>` and reloads the list on MCP reconnect. Per-agent policy enforcement matches each client's protocol:

- **Claude**: on stream sessions, the holder registers a `PreToolUse` callback matching `mcp__aacpanel__.*__.*` that reads live policy on every call (`allow` / `ask` / `deny`), and `allow` tools also enter `--allowedTools`; tmux sessions receive `--allowedTools` and `--settings` `permissions.ask` at launch.
- **Codex**: exposed plugin tools set `approval_mode = "approve"` so Codex does not double-prompt; `aacpanel-exec -mcp` reads live policy on every `tools/call` (without reconnect) and sends `elicitation/create` for `ask` tools, refusing the call on `decline`, `cancel`, or unsupported clients.
- **Gemini (`agy`)**: `allow` plugin tools are auto-approved in all modes; `ask` and unallowed `<instance>__<tool>` calls bypass `ModeAuto` MCP auto-approval and wait in the holder's permission queue.

Plugin actions go through the shared confirmation gate and journal as `POST /api/actions` with `kind: "plugin.action"`, `target: "<instanceId>"`, and `params: {tool, args, confirm?}`. When the manifest marks the action `danger: true`, `confirm` must match the action's `title` or `tool` name; otherwise the service rejects with `400` (`confirm_required`). Successful replies include `result: PluginActionResult` and `status: PluginInstanceStatus`; the journal records plugin id, contour name, tool, flags, and sorted argument keys without secret values. When an action's required inputs depend on target state rather than static tool parameters, it may succeed with `structuredContent: {"needs": {"title", "description"?, "inputSchema"}}`. The service validates any `needs` response against `needs.schema.json` (plus JSON Schema compilation and required-property checks) on both user actions and agent calls, returning `502` (`invalid_response`) with failing field paths on malformed payloads. On a valid `needs` response, board moves and card actions open a form sheet generated from `needs.inputSchema` and retry the action with the collected values under `args.fields`; cancelling the sheet leaves state untouched.

Errors return `PluginErrorResponse` (`error`, `code`, and optional `fields`, `missingSecrets`, and `status`) with HTTP statuses `400` (bad request, invalid settings, confirmation required), `404` (not found), `409` (conflict or hash mismatch), `422` (`needs_secret`, `needs_update`), `502` (invalid manifest, invalid view response with field paths, reconcile failure, start failure, crash, or tool error), `503` (executor unavailable), and `504` (timeout). Instance status states are `ok`, `idle`, `error`, `needs_secret`, and `needs_update`.

Each running plugin process receives its own host directories and contour context file through `AACP_PLUGIN_ID`, `AACP_PLUGIN_INSTANCE`, `AACP_PLUGIN_CONTOUR`, `AACP_PLUGIN_STATE_DIR`, `AACP_PLUGIN_SECRETS_DIR`, and `AACP_PLUGIN_CONTEXT_FILE`. Approved code lives read-only at `<root>/plugins/<id>/<hash>`, instance state under `<state>/plugins/<instanceId>`, and instance secrets under `<state>/secrets/plugins/<instanceId>/<secretId>` (`0600`).

For local development on the host, `aacpanel-exec plugin dev <path> --contour <contour>` registers the source directory under `<state>/plugins-dev/` behind an exclusive file lock and reloads the process whenever the directory hash changes. The service lists active dev instances with `dev: true` and `reloadedAt` (and accepts `?dev=1` on icon routes), but exposes no API route or parameter to enable dev mode.

A `settings` property of type `string` or `array` of `string` may declare `"x-options": {"tool": "<name>"}` so the UI populates choices dynamically from the plugin without hard-coding them in the manifest. Manifest validation rejects `x-options` on other property types, on the root `settings` object, with extra keys, or colliding with views, chip, poll, or actions; multiple fields may share one option tool. The tool must be read-only (`annotations.readOnlyHint: true`), takes `{}`, is verified in `tools/list` at call time (`502` if missing), and is excluded from agent tool exposure and default tool policies. `GET /api/plugins/instances/{id}/settings/{field}/options` returns `404` when the field declares no `x-options`, `422` (`needs_secret`) when required secrets are missing, `502` on missing tool, plugin error, or invalid response payload, and `504` on timeout. `PATCH /api/plugins/instances/{id}` validates settings strictly against the JSON Schema without checking values against the dynamic option list.

A `settings` property of type `string` may declare `"x-network": true` for deployments where the remote host is chosen per contour rather than fixed in `manifest.network` (such as self-hosted GitLab or Jira tenants). Manifest validation rejects `x-network` on non-string properties, non-boolean values, and the root `settings` object. Version reviews and instance responses expose `networkFromSettings` (`[{field, title}]`), and instances additionally expose `networkHosts` (`[{field, host}]`) for configured values; page CSP allows those resolved hosts alongside `manifest.network`. Saving settings validates every non-empty `x-network` value as an `http` or `https` URL with a host and no credentials (`400` `invalid_settings` naming the field). When an option tool must run before required secrets exist (for example, discovering hosts before entering a token), `x-options` accepts `"secrets": false`: the executor verifies the flag against the manifest on disk and starts the process with an empty secrets directory for that call alone, while all other calls still fail with `422` `needs_secret`.

### View filters

A `list` or `board` view filters by tokens, the way a merge request search on GitLab does: `field op value`, where `op` is `=` or `!=`, joined with AND across fields. Several tokens of one field join as the field declares in `repeat`: `or`, `and`, or `no` (a later token replaces the earlier). Free text searches titles and keys. The plugin stores and applies filters; the panel only draws them and has no filter store of its own.

The view response carries an optional `filter` block (`common.schema.json#/$defs/filter`):

- `fields` — `id`, `title`, `icon`, `ops`, `repeat`, `values` (`suggest`, or `enum` with `options` in the item shape of `options.schema.json`), and `special`, the special values the field takes: `@me` the viewer, `@none` an empty field, `@any` a filled one. Fields travel with the response rather than the manifest because they can depend on the data: a YouGile board has a field per sticker.
- `tokens` and `text` — the applied filter. A token carries a `label` for its chip (a person's name in place of an id); the panel shows the label and sends the value.
- `saved` — built-in filters first, then the user's, each with its tokens and text. At most one is `active`, and only when its normalized set equals the applied one exactly: a changed token means the screen shows something no saved filter describes.
- `recent` — up to 10 applied sets, newest first, without repeats and without sets equal to a saved filter.

Validation adds what the schema cannot say: every token names a declared field with one of its operators, field and saved ids are unique, at most one filter is active, and built-ins lead.

The view takes `{"filter": {"tokens": [...], "text": "..."}}` to apply a set, which becomes active and joins the recent ones, or `{"filter": {"saved": "<id>"}}`; an id that no longer exists applies the default built-in. Without the argument the plugin applies the active filter, and the default built-in on an empty store. The filter belongs to the instance, so the phone and the desktop share it. A filter the plugin cannot apply (an unknown field, operator, or special value) fails the view with a `bad_filter:` message: an empty list would read as "nothing matches". Saved filters change through two actions a plugin with a filter block declares: `save_filter` (`{view, id?, name, tokens, text}`, makes the filter active) and `delete_filter` (`{view, id}`, `danger`; deleting the active filter makes the default built-in active).

A list or board view may declare `"filterValues": "<tool>"`, a read-only tool that suggests values: it takes `{view, field, query}` and answers in `options.schema.json`, at most 50 values with `@me` first on fields about people. The filter-values route calls only that tool, and the executor itself runs only tools the manifest declares read-only. Reconciliation requires the tool in `tools/list` with `readOnlyHint: true`; the version review shows it on its view, and like an `x-options` tool it is neither exposed to agents nor given a policy.

Go plugins take all of this from `plugins/sdk` (`FilterStore`, `FilterView`, `NormalizeFilter`, `FilterValuesResult`, `FilterValueCache`). The store is `$AACP_PLUGIN_STATE_DIR/filters.json` version 2, per view the active filter, saved filters, and recent sets, written through a temp file and `rename`; a broken or unknown-version file reads as an empty store, so the view still opens. Caps: 20 saved filters per view, names of 40 characters, 10 recent sets. A plugin that kept filters in a version 1 file passes a conversion hook, and the converted file replaces the old one on first read. The plugin keeps its fields, the translation of tokens into its provider's query (with `@me` replaced by its own id through `FilterSet.ResolveMe`), and filtering in memory, with `FilterSet.Matches`, whatever the provider cannot express. Reference lists behind suggestions are cached for 10 minutes per instance, so typing filters a list in memory and only the list costs a provider request.

---

## Releases

**A release is a tag and its GitHub release.** `make release VERSION=P.M.m`
writes the tag `vP.M.m` into the `RELEASE=` line of `install.sh` in a commit of
its own and tags that commit; with `PUSH=1` it pushes both and creates the
GitHub release of the tag with `gh`, marked the latest, with the notes of
`deploy/release-notes.sh` — the kind of the release by its numbers, the
subjects of the commits since the release before, and how to update. That
release is what a watcher of the repository hears of, and what a running panel
compares itself with.

**The service knows the release it was built from.** The image build writes the
`RELEASE=` line into the binary (`-X main.version`): the build context has no
`.git`, and the line changes only in the commit a release tags, so a build of
the branch between releases names the last one and is never told of what it
already holds. A plain `go build` names none; such a service says its version is
unknown and asks nothing.

**It asks GitHub whether a newer one is out** (`internal/release`): a minute
after the start and then once a day, one `GET` of
`api.github.com/repos/BeMySlaveDarlin/aacpanel/releases/latest`, with no token
and nothing of the machine but its address and the release in the user agent.
Only a latest release strictly newer by P.M.m is news; it stands on the Machine
screen with its page and the command that takes the install there —
`./install.sh update --to P` for a later paradigm — and is one push, a kind of
its own on the choice of pushes, held while that release is the latest and the
panel is not on it. A failure is passed over and the release known stays known:
a machine off the network is a fine place for the panel. `AACP_UPDATE_CHECK=0`
in `.env` turns the check off, and then no request goes out at all.

## Connected panels

Each machine runs its own full panel with its own database and host boundary.
When panels are connected, there are two roles over the same binary:

- **Connected panel** issues scoped keys under owner authentication
  (`GET|POST /api/peer-keys`, `DELETE /api/peer-keys/{id}`) and serves
  `/peer/v1/*`. It never connects back to the main panel and knows nothing about
  it beyond the key.
- **Main panel** registers connected panels in `peer_nodes`
  (`GET|POST /api/nodes`, `PATCH|DELETE /api/nodes/{id}`,
  `POST /api/nodes/{id}/check`) and relays scoped requests from
  `/api/n/{id}/*` to `<address>/peer/v1/*` one way.

**Keys and scopes.** A peer key is 32 random bytes, URL-safe base64 encoded,
returned once on creation with `Cache-Control: no-store`. Only its SHA-256
digest is stored in `peer_keys`, and neither the key nor its hash is logged or
listed. Each key carries a `scope` (currently only `conversations`), and route
and action whitelists are indexed by scope rather than baked globally into the
listener. Requests under `/peer/v1/` accept only `Authorization: Bearer <key>`:
cookies, `?token=` query parameters, and `Origin` headers are ignored, failed
attempts use `auth.Throttle` under a separate `peer:<ip>` bucket so revoked-key
polling cannot lock out the owner and successful keys cannot reset owner login
failures, and matches are checked across every active key in constant time. The
`/peer/v1/` tree sits on the same listeners as owner authentication (public,
LAN, Tailscale) and is absent from the local listener. Owner credentials never
open `/peer/v1/`, and peer keys never open anything outside `/peer/v1/`.
Revoking a key takes effect immediately and cancels live SSE streams held
under that key.

**Separate whitelist mux.** `/peer/v1/` is registered on its own
`http.ServeMux` outside `routes()` and `cors()`, so adding a route to the main
panel never exposes it to peer keys. For `conversations`, reads cover the
handshake (`hello`), trimmed session snapshot (`host`), conversation feeds and
attachments (`chat*`), session archive (`sessions/archive`), recent closed
session names (`sessions/names`), selected session
inspection (`session/permission`, `session/models`, `session/commands`,
`session/intent`), and model catalogues (`codex/models`, `agy/models`).
`GET /peer/v1/host` keeps only what is needed to draw the session list —
sessions, session notes, served agent names, trimmed contour/group/project
entries without filesystem paths, and per-contour agent limit windows (freshness,
percentage, reset time) — and omits host metrics, processes, configuration and
filesystem paths, launch parameters, accounts, emails, sign-in markers, and
containers. The cost is that a remote screen cannot show host telemetry,
account identities, or paths.

`POST /peer/v1/actions` enforces a closed action whitelist per scope, with
terminals omitted (`term = false`) and `session.send` blocked when it carries
`act`. Any new action kind stays refused until explicitly added to a scope's
policy. Host-level actions — `term.*`, `tmux.*`, `window.*`, `session.shell`,
`session.bg*`, `session.freeze`, `session.thaw`, `observer.start`,
`session.letter`, `project.*`, `account.*`, `secret.*`, `plugin.*`,
`session.checklist`, `container.*`, `stack.*`, `host.*`, `act.*`, and program
updates — stay closed. Likewise `GET /api/session/task` stays denied to peer
keys and clients do not call it for remote sessions.
Sleeping sessions wake through ordinary `session.send`.

**Handshake and protocol range.** `GET /peer/v1/hello` returns the panel's
permanent UUID (`panel_identity`, one row created by migration with read-only
application-role grants), panel name, build version, protocol version (`1`),
the caller's key scope, and that scope's sorted allowed routes and actions.
Callers validate protocol versions against a supported range `[min, max]`
rather than strict equality (currently `[1, 1]`): the main panel upgrades first
and must speak both its current version and the previous one.

**Operations and idempotency.** `POST /peer/v1/actions` requires an
`X-Operation` UUID header. Before running the action, the panel atomically
inserts `(key_id, operation_id)` into `peer_operations` with the SHA-256
fingerprint of the request body and state `running`; uploaded message files are
never stored in the table. Replaying a finished operation returns the saved
status code, content type, and body without re-running the action; replaying a
running operation returns `409` (`under way`); reusing an ID with a different
body returns `422`. Client disconnects do not abort an accepted action, so a
subsequent retry retrieves the completed reply. On service startup, any
operation still marked `running` transitions to `unknown` and returns `409`
(`unknown`) without re-executing; a `running` row older than its action timeout
plus margin is also treated as `unknown` so a failed save or panic cannot wedge
retries forever. Retention prunes `peer_operations` rows older than 7 days. The
cost is one database write before and after each peer action and keeping recent
JSON replies in Postgres.

**Main panel registry and outbound client.** Connecting or changing a node's
address or key calls `GET <address>/peer/v1/hello` first. The main panel
rejects unsupported protocol versions (checked against `[min, max]`, not
equality), its own `panel_id`, and duplicate `panel_id` entries; `PATCH` also
refuses an address that answers with a different `panel_id`. `GET /api/nodes`
returns structured state (`hasKey`, never the key) and logs never print keys.
Addresses must be `https://` with host and optional port and no path, userinfo,
query, or fragment (`http://` is allowed for loopback only). Outbound clients disable environment proxies and redirects, set explicit dial,
TLS, and response header timeouts, read buffered bodies under a 60 s timeout
(downloads and event streams have no overall timeout), and bound non-stream
response bodies.

**Relay and hostile responses.** `/api/n/{id}/*` forwards to
`<address>/peer/v1/*` under owner authentication through its own whitelist.
Only method, sanitized query (never `token`), body, `Accept`, `Content-Type`,
`Range`, `Last-Event-ID`, `X-Operation`, and the node's `Authorization` key
leave the main panel; cookies, owner tokens, and the main panel's origin never
do. `POST /api/n/{id}/actions` requires a client-supplied `X-Operation` UUID
and returns `400` without calling the node when it is missing. Every remote
response is treated as hostile: only the status code, validated `Content-Type`,
`Content-Length`, `Content-Range`, and `Accept-Ranges` may pass through;
`Set-Cookie`, `Location`, `Refresh`, `Link`, CORS, `Clear-Site-Data`,
`Service-Worker-Allowed`, and all other upstream headers are dropped, and `3xx`
becomes `502`. The main panel always writes `X-Content-Type-Options: nosniff`,
`Referrer-Policy: no-referrer`, `Cache-Control: no-store`, and
`Content-Security-Policy: sandbox; default-src 'none'`, substituting its own
`filePageCSP` for `chat/file/page`. Raster images require matching magic bytes;
downloads always carry `application/octet-stream` and an `attachment`
disposition built from the requested basename; SVG, HTML outside
`chat/file/page`, PDF, spoofed types, malformed `Content-Type`, and unknown
types are also forced to download. SSE streams are relayed unbuffered and
closing either side closes the other.

**Offline, revoked, and idle behavior.** Transport failures and timeouts yield
`503` with `{"node", "offline": true, "lastSeen", "error"}` and preserve
`lastSeen`. A `401` from a node marks it `revoked` and yields `502` with
`{"node", "revoked": true}` (never `401`, which the screen reads as an expired
owner session). When a node becomes `offline` or `revoked`, is deleted, or has
its address or key changed, its open SSE streams are closed immediately. Each
configured node has its own independent 30 s background `hello` loop so a hung
node never stalls the others; a failed initial node-list read is retried after
the check interval. When no nodes are configured, no background workers or
timers run.

**Shared session list in the PWA.** The browser keeps all remote-panel rules in
`web/src/nodes.js` and never merges remote data into the main `snapshot` read
by host controls, terminals, tasks, accounts, usage, or input completions.
Instead, a separate combined snapshot feeds only the session lists, card menus,
and conversation screen. Remote sessions, contours, projects, parent links,
archive rows, and session-addressed notes carry the prefix `<nodeId>~<name>`
strictly against configured nodes returned by `/api/nodes`; a name holding `~`
whose prefix is not a known node stays local. Filesystem paths (`cwd`, `home`,
`path`) are stripped from remote rows so the browser never opens local
repositories, pages, or briefs under a matching path. `nodeURL` rewrites
`/api/*` requests carrying a remote key in `session`, `name`, `contour`,
`project`, or `profile` to `/api/n/{id}/*` without the prefix and refuses
addresses outside the relay whitelist before any request leaves the page; the
service worker bypasses cache and deadlines for remote downloads, HTML pages,
and search just as it does for local ones.

Remote contours omit plugins, tasks, settings, and archive bars and show one
`Open <machine>` link to the node's own address instead. Actions use the node's
`exec` descriptor (`available`, `capabilities.actions`) and carry a per-press
`X-Operation` UUID retried once with the same ID on network drop; remote
conversations also close `act` replies, `Kill right now`, terminals (including
desktop tmux defaults), `/btw`, host windows, status/mcp/setup/skills sheets,
repository/pages/briefs shelves, and inline PDF/audio/video players (offered as
downloads instead). On `503` offline or `502` revoked, the last successful node
snapshot stays visible muted with a timestamped banner (including the date when
not today) or revoked-key notice, remote sessions are excluded from attention
counters, the conversation header shows `AsOf`, and SSE streams reopen
automatically once the node comes back online. Service worker cache fallbacks
(`X-From-Cache: 1`) also keep the node offline with the cached or snapshot
timestamp, adopting the cached snapshot only when no snapshot is held yet; a
failed initial `/api/nodes` load retries at the 15 s cadence while keeping
`nodesLoading` set until the first answer. When a node is reachable but its
collector reports `ageSec` or `sessionsAgeSec` of 60 s or more, the contour
banner names that machine as silent.

Settings manages both directions: `Connected machines` connects nodes, replaces
keys, and runs probes directly against `/api/nodes` (never passing peer keys
through gate state, history, `localStorage`, or toasts), while renaming,
disconnecting, issuing keys, and revoking keys in `Keys for other panels` pass
through the confirmation gate with their consequences stated. A newly issued
key lives only in the open panel's state until dismissed. After any node
mutation, `reloadNodes()` refreshes the session list immediately without
reloading the page. Viewing marks from `/peer/v1/host?viewing=` are kept per
peer key in `peer_session_views` so they clear `called` and `seenAt` without
touching the device-keyed `session_views` foreign key; only a request carrying
the `viewing` query parameter (including an empty `?viewing=` sent when a
remote conversation closes) updates or clears that mark, so background polls
leave it intact. The cost is a separate view snapshot and independent 15 s poll
per configured node; when no nodes exist, only one `/api/nodes` request runs
per page start and tab return.

**Forwarded pushes.** Each node decides locally what merits a notification and
records outgoing messages in `peer_events` via `Sender.UseOutbox` after
queueing the local push (so slow outbox writes never stall local delivery) and
under a mutex (so concurrent senders never commit IDs out of order). Writing
runs only when at least one active peer key exists, skips `test`, `Forwarded`
(preventing loops when two panels connect to each other), `node`, and
`PluginDefaultOff` messages, prunes rows older than 24 hours on insert, and
logs failures without blocking local pushes. Default-on plugin events still
reach `Sender.Send` when an active peer key exists even without local push
subscriptions; `Pushed` on `plugin_events_seen` stays strictly about local
devices. `GET /peer/v1/events?after=<id>&wait=<sec>` (up to 25 s wait and 100
events per reply, no polling loop, cancelled immediately when the key is
revoked) omits filesystem paths, act IDs (hashed when embedded in tags),
`Screen`, `Plugin`, and `Rule`, and rewrites contour keys to `contour:<id>`
(sign-in strings in codex/agy limit tags are hashed too). A request without
`after`, or with `after` past `head` (recreated database), returns only `head`.

The main panel keeps a second per-node loop when `GET /peer/v1/events` is in
`capabilities.routes` (older nodes show a notice in Connected machines and are
not polled for events). Requests to one node start at least 1 s apart, cursor
write failures back off with the retry delay, and first connection or address
changes start from `head` without replaying past events. The cursor
(`peer_nodes.event_cursor`) advances after queueing each batch. Events older
than 5 minutes (`ageSec` computed by the node) are skipped while the cursor
advances; if a catch-up backlog drops stale events without a recent `"is back"`
push and sessions wait on `/peer/v1/host`, one `node` summary push goes out
(`<name> · N sessions wait for you` / `They asked while this panel was away.`).
Responses are capped at 1 MiB; unknown kinds, `node` events, invalid
severities, and empty titles/bodies/tags are dropped. Tags are opaque (control
characters stripped, overlong tags truncated with a digest suffix), invalid
session names drop only `Session` with a log line, and each node is capped at
30 forwarded pushes per minute (one summary log per batch). Translated messages
prefix `Session`, `Tag`, and source keys (`Contour`, `Contours`, `Stack`) with
`<nodeId>~`, set `Title` to `<name> · <title>` using the current node name from
Postgres, drop `Rule`, and set `Forwarded: true`; remote `done`/`gone`
notifications quiet their `<nodeId>~contour:<id>` contour because no filesystem
path leaves the node. When a node is offline for 3 minutes
(`peer_nodes.offline_since`, claimed once via `offline_told`) or its key is
revoked (at once), one `node` push goes out (`No answer for <dur>. Its sessions
are shown as they were.`, no local clock time); when it returns, a single push
replaces the tag with the fresh count of waiting sessions from `/peer/v1/host`
(without `viewing`), using `warning` severity when sessions wait and `info`
otherwise. The cost is that a peer key can read the text of the node's push
notifications, and one account signed in on two machines raises two separate
limit pushes.

**Trust boundary.** The `conversations` scope is not a sandbox: through
`session.send` an agent executes arbitrary commands under its host account, and
`chat/file` returns any file the collector can open. A stolen peer key equals
access to the agents' account on that machine; the scope closes only panel
administration and direct host controls (terminals, docker, accounts, secrets,
plugins, and updates). Issue a key only to your own main panel and revoke it
immediately on suspicion. Node keys are stored in plaintext in the main panel's
database, so a database dump opens the agents on every connected machine. The
main panel's local listener serves `/api/nodes` and `/api/n/*` without login,
just like its own actions.

---

## What the panel does not have, and why

- **Host-level control of other machines.** Each machine runs its own panel
  behind its own host boundary. A main panel relays only scoped conversation
  requests over `/peer/v1/`; terminals, docker, plugins, accounts, secrets, and
  host administration stay on each machine's own panel.
- **`POST` on the socket-proxy.** Never: that is where the point of the split
  disappears.
- **Editing the panel's own settings from the screen.** The list of
  `host.env` and `.env` settings is shown, but read-only: their cost of change
  differs — from "right away" to "recreate the container" — and one identical
  button would deceive the human. The map of contours, groups and projects is
  edited from the screen; that is data, not the panel's setup.
- **Power and the graphics card.** These sources will not be there where the
  panel travels: the UPS watchdog is the machine's own system housekeeping, and
  polling the graphics card twice a minute wakes a laptop's discrete card for a
  chart nobody looks at.
- **Unrequested work in sessions.** The service sends only the preparation
  command and reminder of the context cycle enabled by `autoRestart`. It waits
  for an idle snapshot with no pending question or permission before typing;
  it does not answer a dialog blindly or choose tasks for the new session.
- **Quiet hours and reminders for pushes.** What is heard is chosen by kind and
  by source; when is not a setting. A reason that stands is not pushed again
  until it is gone and comes back.
- **Safari.** The panel lives in one browser. That removes a class of
  workarounds, but building into the markup what is known to be dead there is
  not worth it either.
