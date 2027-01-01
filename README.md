# mima

The Mimamori agent: links a machine to [Mimamori](https://mimamori.dev) and runs as the hook of
Claude Code, Cursor, Codex CLI, Gemini CLI, Google Antigravity and OpenCode, so a team sees which agents are working, done or waiting for someone.

## What it sends

An event is metadata only, never content. Each one holds: an event id, the time, the tool (`claude-code`,
`cursor`, `grok`, `codex`, `gemini`, `antigravity` or `opencode`), the session id, the project's **name** (the git repository's name, read from its
`origin` remote, else the folder's; never a path, a remote URL or its owner), the kind of event, and the
name of the tool the agent uses (`Edit`, `Bash`…) without its input. Inside a subagent it also holds the tool's own
id for that run and the subagent's type: a built-in name (`Explore`, `Plan`…) or `custom`, never the name of one you
wrote. A stop says how many background tasks still run, a count only.

Never in an event: prompts, agent replies, file content, shell commands, file paths. The tests enforce it:
every fixture hides content in strings containing `SECRET`, and none may reach an event
(`internal/event/event_test.go`).

OpenCode sends events only, never usage or chat: it has a plugin instead of command hooks, which hands `mima hook`
nothing but the event's name, ids, the folder, a tool's name and a subagent's name (decision 0106).

**Driven threads.** A thread you start and drive from Mimamori, through `mima serve` on a machine
where you enabled it, sends its content: prompts, replies, tool calls with their input and output, the approvals and
questions it asks you, its plans and your answers, and its diff: the files it changed, with their paths and lines
(decision 0088), then its pull request and how shipping it went. In a project folder that is everything changed there since the thread started, yours included. Mimamori keeps it encrypted with a key per team for 90 days.
`mima` never sends a credential or your environment of its own accord; when the agent itself reads or prints a secret
(a `.env` file, a key), `mima` masks the ones it recognizes before sending, as best it can. Images you attach to a
prompt come from Mimamori to this machine and are not masked; `mima` sends back only their ids. Agents you start
yourself stay as above. See decisions 0065, 0066, 0073, 0075 and 0076. The same service also sends the logo of a project
linked on the machine, one small image (see Driving, decision 0077), and which agents it can drive (decision 0079).

"Don't ask again" in a thread keeps the rule on this machine, in `~/.mimamori/permissions/`, one file per linked folder, for
the turns you drive there. Your own deny and ask rules win over it. Delete the file, or a line of it, to be asked again.

**Shared chat, off by default.** When the team's owner allows agent chats and you turn on "Share my
agents' chat" in the app, `mima` also sends your Claude Code, grok, Cursor, Codex, Gemini CLI and Antigravity sessions' prompts, the agent's text
replies and the names of the tools it calls, read from the session's transcript. Codex's and Gemini CLI's come from
their hooks instead (prompt, tool names, the turn's last reply); Antigravity's prompt and tool names come from its
hooks and its replies from its transcript. What hooks give is kept in a log of `mima`'s own in
`~/.mimamori/chat` until sent, and gone with the session's note. Never a tool's
input or output (commands, file content, diffs), never thinking, never a path. Inside a subagent, only the names of the
tools it calls, marked with its run and type (a built-in name, or `custom` for one you wrote). The server keeps the
last 200 messages of each session for at most 24 hours, and deletes them when either switch is
turned off. A thread you drive from Mimamori is never sent there, shared or not, and a terminal that resumes its
session shares only what is said from then on (for Claude Code, the server drops all of that session's chat). The tests
enforce what is kept (`internal/chat/*_test.go`, `internal/hook/driven_test.go`).

**The team's scope.** The team's owner chooses what its agents send: Activity (always), Usage and Chat. The
server says the team's choice in every reply; `mima` keeps it in `~/.mimamori/state.json` and sends nothing
outside it. `mima status` prints it.

**Folders, chosen on the machine.** `mima scope add ~/code/acme` limits this machine to the projects under that
folder (and any others you add): an agent working anywhere else sends nothing at all, chat and usage included.
`mima scope list` shows them, `mima scope remove` drops one. They stay in `~/.mimamori/folders.json`: Mimamori
only learns how many there are. With none declared, every folder sends, unless the team's owner chose "Only
declared folders": then the machine sends nothing until you add one, and `mima status` says so. A Claude Code
cloud environment is not covered by this rule.

**Usage, if the team's owner turns it on.** For each Claude Code reply, `mima` sends the message id, its time,
the model id and four token counts (input, output, cache read, cache creation), with the session id and the
project's name. It reads them from the session's transcript (and its subagents' transcripts) in
`mima flush`, only for replies written after it learned that Usage is on. Never a prompt, a reply's text, a
tool's input or a path. Turning Usage off stops it at the next send and deletes what the server kept. The tests
enforce what is sent (`internal/usage/usage_test.go`). The grok terminal sends its own per-turn counts and cost,
the Grok Build editor its turn's counts from its stop hook, Codex each model request's counts from its
PostModelRequest hook, and Gemini CLI each reply's model and counts from its session file
(`~/.gemini/tmp/<project>/chats/*.jsonl`), and Antigravity each model step's model and counts from its transcript.

## Install

One command sets the machine up: copy it from your Welcome page (in Mimamori: Settings, Machines, Add a computer). It carries a setup code, good once
for about 15 minutes.

```sh
curl -fsSL https://mimamori.dev/install | MIMA_CODE=XXXX-XXXX-XXXX sh          # macOS, Linux
$env:MIMA_CODE = "XXXX-XXXX-XXXX"; irm https://mimamori.dev/install.ps1 | iex  # Windows (PowerShell)
```

The script installs `mima` and starts `mima setup`, which asks one question in the terminal, naming the team, your
account and this machine: yes, and let Mimamori start agents here (link, hooks and driving); yes, only show my agents
(link and hooks); or no (nothing). Before your answer, only the code and the step leave the machine (decision 0092).
No answer, Ctrl+C or a closed terminal is a no. With no terminal to answer in, the browser approves as `mima login`
does, and driving stays off. Run again on a linked machine, it asks nothing.

The same can be done step by step: without a code, the script installs `mima` alone; then run `mima login` and
`mima install`.

`mima login` opens a page where you approve this machine for your team. It sends the machine's short
hostname (or the name given with `--name`) and its OS, once; the token it gets back is kept in
`~/.mimamori/credentials.json`, readable by you only. `--api <url>` (or `MIMA_API`) points it at
another Mimamori, such as a staging one.

`mima install` adds Mimamori's plugin to the tools it finds, after listing what it will change and
asking (`--yes` skips the question):

- Claude Code: a local marketplace in `~/.mimamori/plugin`, added with `claude plugin marketplace add`
  and `claude plugin install mimamori@mimamori`. Without the `claude` command, the same two entries
  (`extraKnownMarketplaces`, `enabledPlugins`) go into `~/.claude/settings.json`, after a backup.
- Cursor: the plugin in `~/.cursor/plugins/local/mimamori`. Reload the Cursor window afterwards.
- Codex CLI: Mimamori's hooks in `$CODEX_HOME/hooks.json` (default `~/.codex/hooks.json`), beside
  your own, after a backup. Codex runs a hook only once you trust it: type `/hooks` in Codex once.
- Gemini CLI: Mimamori's hooks in `~/.gemini/settings.json` (or `$GEMINI_CLI_HOME/.gemini`), beside
  your other settings and hooks, after a backup. Nothing to trust: start a new Gemini session.
- Antigravity (app, `agy` CLI and editor): a `mimamori` hook in `~/.gemini/config/hooks.json`, beside
  your other hooks, after a backup. Start a new conversation to load it.
- OpenCode: one file, `plugins/mimamori.js` in OpenCode's global config folder (`$XDG_CONFIG_HOME/opencode`, else
  `~/.config/opencode`). A file of that name that `mima` did not write is left alone. Restart OpenCode to load it.

Every hook runs `~/.mimamori/bin/mima`; `mima install` copies itself there when it runs from
elsewhere. Run it again after a new `mima` to refresh the binary and the plugins. `mima uninstall`
removes Mimamori's plugin entries and folders, nothing else. `mima status` shows the link, each
plugin, what the team lets this machine send, the last send and the events waiting.

## Updates

`mima` updates itself (decision 0051). Each answer from Mimamori names the latest release (decision
0064); when this version is behind it, the background sender fetches it at once, retrying no more
than every 10 minutes, and so does a version below the team's minimum. Without that answer it looks
once a day. It checks the release's `checksums.txt` against its Ed25519 signature and the archive
against its checksum, then swaps the binary. The previous one stays as `mima.bak` and comes back if
the new one does not start. `mima update` updates now; `MIMA_NO_AUTO_UPDATE=1` turns the automatic
update off. A development build never updates itself. The first send of a new version also brings
the plugins already installed up to date with it, without asking; it never adds one to a tool that
has none.

## Driving (`mima serve`)

`mima serve enable`, or the first answer of `mima setup` (decision 0091), lets Mimamori start and steer your agents on
this machine, for you only (decision 0066). It asks
Mimamori for a runner token, which only opens this machine's command channel, keeps it in
`~/.mimamori/credentials.json` beside the machine token, then installs a background service at the user level, with no
administrator rights: a systemd user unit on Linux (`~/.config/systemd/user/mimamori-serve.service`), a LaunchAgent on
macOS (`~/Library/LaunchAgents/dev.mimamori.serve.plist`), a Task Scheduler task run at logon on Windows (`Mimamori
serve`). The service runs `mima serve run`, which keeps one outbound WebSocket to Mimamori: no port is opened on the
machine. It reconnects with backoff (1 second, doubling to 5 minutes) and logs to `~/.mimamori/serve.log`, never a
token. `mima serve disable` stops and removes the service and the token. Turning driving off on the Machines page
revokes the token at once: the service deletes it and stops. Neither `mima install` nor an update ever enables it, and
the hook neither knows nor waits on it.

When Claude Code needs your go-ahead in a driven thread (a hook or a rule that asks), the request shows in the thread with
Approve and Deny, and waits: only your answer lets it go ahead (decision 0075). Its own questions and its plans wait there
for your answer too (decision 0076). In Plan mode, Claude Code may run a command without asking, even one that changes
files, such as a build.

On each connection, and when you open New thread, at most once a minute, the service tells Mimamori which agents this machine
can drive (decision 0079): for Claude Code, Codex, Antigravity, Pi, OpenCode and Grok, whether it is installed, its version,
whether someone is signed in (not for Claude Code or Pi), the models it offers and, for Claude Code, Codex and OpenCode, the thinking levels each model takes (decision 0109). Never the account, its plan, a credential, a path or any other
program. To learn Antigravity's, it opens a session of `agy acp` in `~/.mimamori/agents` and closes it, with no prompt: it
spends none of your quota. Only you see the list, and turning driving off deletes it.

After an update of `mima`, the service starts again by itself on the new version, within a minute, once no thread works
on this machine (decision 0074). A service started by 0.1.16 or 0.1.17 does not: run `mima serve enable` once.

On each connection, and when you open New project, the service lists your Git folders so you can make projects of them
(decision 0071): the folders you declared with `mima scope` if you declared any, else your home folder, four levels
down. It reads `.git` and the Git config as files, never runs `git`, and skips hidden folders, `node_modules` and the
system folders. For each folder it sends only its path relative to your home folder (`~/code/api`) and its normalized
remote (`origin`, else the only remote; never a user, a credential or a port), and nothing outside your home folder.
Mimamori sends back which project each folder is linked to, kept in `~/.mimamori/links.json`.

When a page of yours asks, the list also marks the one repository you used last (decision 0095), so the first job can
start on it: the newest modification time of `.git/logs/HEAD` or `.git/HEAD`, read as a file. No time leaves the
machine, only the mark.

For a linked folder, Mimamori may ask for the project's logo, once a day at most (decision 0077). The service looks for
`favicon.svg`, `icon.svg`, `logo.svg`, `apple-touch-icon.png`, `icon.png`, `logo.png`, `favicon.png` or
`favicon.ico`, in the repository's root, `public`, `static`, `assets`, `app`, `src/app`, `src/assets` or
`apps/*/public`, and sends the first that is an SVG, PNG or ICO, nearly square and 64 KB at most, with its place in the
repository. It opens no other file and follows no symbolic link. The team's owner turns it off in Settings; choosing
another icon stops it for that project.

A thread you start from Mimamori runs on this machine as your own `claude` CLI, signed in as you, one `claude --print`
process per turn in the linked folder (or a new worktree under `~/.mimamori/worktrees/`, on a branch
`mimamori/<first 8 of the thread id>`), and only in a folder linked here (decision 0072). `mima serve` reads the turn's
replies, tool calls with their input and output, and how it ended; it drops thinking and the system lines that carry
hook output, masks the secrets it recognizes, numbers each entry and keeps it in `~/.mimamori/threads/` until Mimamori
has stored it, so nothing is lost while the connection is down. Stop kills the turn's whole process tree; a message sent
during a turn waits for it.

On Windows, every agent `mima` starts gets `NoDefaultCurrentDirectoryInExePath=1` (decision 0066): programs are looked for
in your `PATH` alone, so a `node.exe` of a repository can't run in place of Node when an agent installed by npm starts.
What the agent runs gets it too: a program of the current folder is started as `.\tool`, not `tool`. That goes for a hook
or an MCP server your project names by a bare name that is only in its folder. An agent you start yourself is not concerned.

After each turn `mima serve` compares the thread's folder with `git`, masks what it recognizes and sends the latest diff
(decision 0088): at most 300 files, 64 KB each, 512 KB in all, and never the content of a `.env` file. A worktree is
compared with the branch it started from, a project folder with its state when the thread started, kept as a Git tree
under `refs/mimamori/` and never pushed. Once the thread is archived, deleted or 90 days without a turn, its worktree is
removed, with the files Git ignores there, unless it holds uncommitted changes or commits that are neither on a remote,
nor on the base, nor in a merged pull request. Its branch always stays.

A project can have a setup command and up to five others, written on its page in Mimamori (decision 0123). `mima` runs
one only after you agreed, in Mimamori, to its exact text for this project's folder on this machine. It keeps that in
`~/.mimamori/commands/agreed.json` and checks it itself: one character of difference, a missing entry or a file it can't
read, and it runs nothing and asks. Delete an entry, or the file, to be asked again. The setup runs once in each new
worktree before the agent, 15 minutes at most, never in the project folder; if it fails, the agent gets the end of its
output with your message, masked and marked as data. A helper gets the setup only if you agreed to it, and if the agent
that started it has committed nothing since its own worktree was made or works in "Accept everything": what an install
command runs is in those files. The others run when you start them, 8 hours at most, and end with the thread, its
worktree, driving or `mima serve`. Ending one ends the processes it started: a job object on Windows, where one that a
service starts for it (WMI, a scheduled task) is not included and goes on; the session and the processes seen under it
on macOS and Linux, where a program that detaches itself on purpose can get away. After a crash, the next `mima serve`
ends what the last one had started, by process number and start time. A command gets your environment without `mima`'s
tokens or any `MIMAMORI_` variable. On Windows, `NoDefaultCurrentDirectoryInExePath` is set: a script of the folder
needs its path (`.\setup.bat`), so none can pass for a program of your `PATH`. Mimamori receives the last run of each:
its text, how it ended, when, and its last 200 lines, masked. The agent has no way to start, stop, change or read them.
Not tried on macOS.

On your order in Mimamori, `mima serve` ships a worktree: `git add -A` and a commit, a push of the thread's branch, then
`gh pr create` when the remote is on GitHub. It runs your own `git` and `gh`, signed in as you, with the repository's
hooks, and never asks for or sends a credential. It never forces a push and never pushes another branch. It stops at the
first step that fails and sends the last lines of what was said, masked; a retry skips what is done. Then it reads the
pull request's state with `gh pr view`, after each turn and when you open the thread's changes.

On your order, `mima serve` merges a thread's pull request with your own `gh` (decision 0102), only at the commit
Mimamori showed you (`--match-head-commit`), or adds it to the merge queue of the target branch. It never passes
`--admin` or `--auto` and deletes no branch. For this it also says the pull request's head commit, whether it is a draft
or queued, and the merge methods the repository allows (`gh api graphql`), and, if GitHub refused, what it said, masked.

When you turn a watch on for a thread (decision 0110), `mima serve` reads its pull request with your own `gh`, every 2
minutes while checks run and every 10 otherwise, and only while it reaches Mimamori. When the checks of the latest
commit have ended and one failed, or the pull request conflicts with its base, it asks Mimamori for a turn: once per
commit and event, never while a turn runs or a message waits. The agent reads the failures itself. After a turn that
ended well, `mima` commits what is left and pushes the thread's branch by the path above: never forced, never a merge,
never another branch. A turn on a helper's result (below) pushes nothing by itself: what it left goes with the next
push, after your next turn that ends well, after a turn of the watch, or when you push. It stops after 3 turns that
don't get the checks passing, after 14 days, when the pull request is merged or closed, when a push is refused, when
`gh` is missing or signed out, or when you stop it. It also counts the review comments others left (`gh api`) and sends
their number only, never their text or author. The hook takes no part in any of this.

When you let a thread's agent start helpers (decision 0113; from `mima` 0.1.40 a new thread in its own worktree may do so
from its first message, once you agreed to helpers in Mimamori, and unless you or your team turned them off), `mima
serve` gives that agent, for each turn, a small MCP server of five tools: start a helper, write to one, list them, read one's result, stop one. The server is `mima
helpers`, a child of the agent, which speaks to `mima serve` through a Unix socket in `~/.mimamori` (`helpers.sock`): no
port is opened, and nothing is written in the agent's settings or in your project. Each turn has a key of its own, and a
name of its own for the server, which end with it; only the five tools go ahead without asking you. `mima serve` asks
Mimamori about every request, and does nothing without its yes. A helper is a driven thread like any other, yours, on
this machine and in this project, in its own worktree, made from the last commit of the first thread's branch, and never
in a looser permission mode. There are 3 at once at most, and 10 in all for a thread. When a helper's turn ends well,
`mima` commits what is left on that helper's branch, on this machine only: never a push, a merge or a pull request. Your
repository's Git hooks do not run on that commit, nor when the helper's worktree is made: nobody clicked for them, and
the agent may have written them. The first thread's agent then gets one turn with the helper's last reply, masked,
10,000 characters at most. When there is more, the message says so, and the agent may read the rest in parts from a file
`mima` keeps on this machine with the helper's thread: the first thread then says which part was read, not what it
holds. What newly leaves the machine is that reply, sent again as that message, and what the agent
asked its helpers. Both are in the first thread: when it is shared, its readers read them, even if the helper is not
shared.

When a driven turn ends on a usage limit that `mima serve` recognizes (decision 0115), it tells Mimamori so, for you
only, with the time it resets when the agent said it: Claude Code's `rate_limit_event`, Codex's
`account/rateLimits/updated`. It never reads that time from a sentence, and this message never holds the plan's name, how
much is left or the agent's words. The turn's own error then says what the agent's other failures say. With Antigravity,
OpenCode and Pi, or a limit it doesn't recognize, the agent's sentence is the turn's error, as for any failure, and who
reads the thread reads it. That happens with Grok too: `mima` recognizes its limit only when the error holds a `limitHit`
field, and Grok Build 2.0.25 also sends a plain "Rate limited" without it.

Mimamori never tells the people you share the thread with that your limit was reached or when it resets. They still see
that a turn failed, then that one started later, and may guess.

If you press "Resume at reset", `mima serve` keeps the order in the thread's file. The messages that waited are there too,
each until its own turn starts. One minute after the reset it asks Mimamori, and starts one turn on a yes only, one
thread at a time, under your team's rules. It gives up 12 hours after the reset, or when the limit comes back. Until the
messages that waited are sent, neither a watch nor a helper's result starts a turn before them. Going back to an earlier
message cancels the resume, and takes them back without sending them. It never moves to another account, another agent or
paid credits.

You can also have a thread resume by itself each time the limit resets (from 0.1.40). Mimamori then plans the same resume
at each limit, three times in a row at most without a message from you and for 24 hours at most, for the thread and its
helpers. `mima serve` asks it before each one, as above, and sends nothing more for it.

You can take a thread back to a message you sent (decision 0116), with Claude Code, Codex, Antigravity and OpenCode.
Nothing happens before you send the new message. `mima serve` then has the agent copy its own conversation up to that
point, and the thread goes on in the copy: `mima` never edits an agent's session files, and the original stays whole.
For OpenCode it starts `opencode serve` for that copy only, on 127.0.0.1 with a password used once. For Claude Code it
reads its transcript, for the ids of its messages. If the agent doesn't have that point any more, or refuses it, nothing
changes and the thread says so.

For a thread in its own worktree, `mima serve` keeps a snapshot of the files before each turn, as a Git tree under
`refs/mimamori/turn/<first 8 of the thread id>/`: what is committed, edited and new, without what Git ignores. When you
choose to put the files back, it changes files only. Your branch, its commits, the index and the remote stay as they
are, and so do the files Git ignores, unless one is in the way of a file that comes back. Right before, it keeps the
present under `refs/mimamori/back/`, with any ignored file it replaces. Undo returns to it until the thread's next
message, yours or a helper's result. None of your repository's Git hooks run for this, and the thread can't be shipped
meanwhile. After that you can still get a file back by hand, from the worktree:

```sh
git for-each-ref refs/mimamori/back                    # one line for each time you went back
git restore --source=<one of these refs> -- <a file>   # or . for all of them
```

These refs are never pushed, and go when you delete the thread. What leaves the machine: for each turn, whether the
thread can go back to before it, with its files or not; and when it went back, to which message, whether the files were
kept or put back, and why it failed if it did.

A teammate can continue one of your threads on their own machine (decision 0098). Before the new thread exists, their
`mima serve` fetches your branch, and the branch it started from, from the remote of their linked folder into
`refs/mimamori/from/`, with their own Git sign-in and without touching their branches or checkout. It makes the new
worktree at that commit, then deletes the ref. It answers with one code (done, not linked, no remote, branch gone, fetch
failed), never what `git` said. On your machine, for a "Team can unblock" thread, a teammate may ask for a push: `git
add -A`, a commit with the message Mimamori writes, and a push of the thread's branch, never forced, never onto the
base, with no pull request, and never during a turn. After each turn and look, `mima serve` also says what is pushed of
a worktree's branch and whether work is left.

You can also continue one of your own Claude Code terminal sessions from Mimamori (decision 0099). When you press
Continue, Mimamori sends `mima serve` the session's id. The service looks for its transcript under your Claude
configuration folder (`CLAUDE_CONFIG_DIR`, else `~/.claude`) and checks that the folder it ran in is linked here, is
inside one that is, or is a worktree of one. It answers one code (not linked, session gone, folder gone, failed) or the
linked project's id, never a path. The first turn is then `claude --resume <session> --fork-session --session-id
<thread>`, so your session's transcript is never written to; the next ones `--resume <thread>`, in the same folder,
with no worktree. Only your last message and the agent's last text reply are sent, masked, then what is new: never an
earlier message or tool call. The copy's transcript holds them all, so `mima` notes the moment of the copy, and shared
chats and usage read nothing of it from before. The changes are counted from that moment too. As the agent may quote
what it read in the terminal, `mima` first reads the session's transcript for the secrets to mask, `.env` files
included, and keeps them in memory only.

When you open "Start from an issue" in New thread, search there or pick an issue (decision 0103), `mima serve` runs
your own `gh issue list` or `gh issue view` for the GitHub repository of the linked folder: the one its branch is
pushed to, or its parent when that is a fork and the parent is a remote too. It sends the numbers, titles, labels and
dates of at most 30 open issues, then the title, address and text of the picked one, 10,000 characters at most, with
hidden comments and invisible characters removed and recognized secrets masked. Otherwise it sends one code. It never
lists a pull request, reads no comment, writes nothing on GitHub, and keeps and logs none of it.

An Antigravity thread runs your own `agy`, signed in as you, through its ACP server: one `agy acp` process per turn
(decision 0078). `mima` never reads or relays your Google credential; sign in with `agy acp --login`. It drives agy in
two modes: Accept edits, where agy may change files in the project and the system's temporary folder without asking and
asks before a command or a change elsewhere, and Plan. What agy asks shows in the thread with Approve and Deny, for that
one time; your own agy permission rules still apply, so a command you allowed there does not ask. A denial ends its turn.
A mode you change during a turn applies from your next message. Stop asks agy to cancel, then kills its process tree
after 2 seconds. The service starts agy with `MIMAMORI_THREAD`, the thread's id, so the hook reports the thread and not a
second session.

agy writes by itself most of what decides how an agent runs, so `mima` makes it ask (see the list below): each turn's
`agy acp` is given a folder of `mima`'s, from `~/.mimamori`, whose hook answers for that process only. Before it sends
your message, it sends a line starting `mimamori-check` that the hook ends before the model: if the hook doesn't end it,
your message doesn't run. agy keeps that line in its conversation. Nothing is written in your agy settings or in the
project. Tried on Windows with agy 1.6.4.

An OpenCode thread runs your own `opencode`, signed in as you, through ACP: one `opencode acp` process per turn
(decision 0107). `mima` never reads or relays your credentials; sign in with `opencode auth login`. It has four modes:
Ask each time, Accept edits, Plan and Accept everything. `mima` gives OpenCode the matching permissions through the
environment of that process and a small plugin in `~/.mimamori`, checks they apply before it sends your message, and
writes nothing in your settings or the project's. What your own settings deny stays denied. The project's
`opencode.json` and `.opencode/` are left out of a driven thread; its `AGENTS.md` is still read. An approval is for that
one time, and a denial ends the turn. Subagents, questions, slash commands and usage are not offered. A teammate can read
a shared thread but not act on it, as OpenCode's terms keep your account to you.

Where edits are accepted for Antigravity, OpenCode, Pi or Grok, a change to what decides how an agent or git runs
(`.git`, `.claude`, `.agents`, `.opencode`, `.pi`, `.mcp.json`, `opencode.json` and the like) is still asked for, and one
that reaches them through a link is asked for or refused.

A Grok thread runs your own `grok`, signed in as you, through ACP: one `grok agent stdio` process per turn (decision
0108). `mima` never reads or relays your credentials; sign in with `grok login`. It has four modes: Ask each time,
Accept edits, Plan and Accept everything. Your Grok may approve by itself (Auto, always-approve, saved rules), so `mima`
gives that one process a plugin of its own, from `~/.mimamori`, whose hook asks before each call. Before it sends your
message, it sends a line starting `mimamori-check` that the hook blocks before the model: if it isn't blocked, the turn
stops. Grok keeps that line in its prompt history for the folder. `mima` never passes `--always-approve` and writes
nothing in your settings or the project's; what you or your organization deny stays denied. An approval is for that one
time, and a denial ends the turn. Web fetch runs in Accept everything only. Questions and slash commands are refused. The
driver reads no usage itself, but the Claude Code plugin's hooks, where `mima install` added it, count a driven session
as they count a terminal one: while your team's Usage is on, its model and token counts are sent, under Grok's own
session id (decision 0046). A teammate can read a shared thread but not act on it, as xAI's terms keep your
account to you. Tried on Windows with Grok Build 2.0.25.

A driven agent is kept out of `~/.mimamori`, which holds this machine's tokens and your other threads, in every mode
(decision 0121). Only its thread's own worktree and attached files are open. It is refused, you are not asked, and the
turn goes on. A path is judged by where it really goes, links and short names included, and a search that starts above
the folder counts as reading it: with your home folder as the project, an agent has to name a folder in it to search. A
command `mima` can't work out is refused when it could lead there. Claude Code, Codex and OpenCode ask `mima closed-gate` before each call; `mima serve`
answers for Pi, and the gates of Grok and Antigravity refuse by themselves. Nothing is written in your agents' settings.

Each Codex thread also opens with permissions of its own, so its sandbox keeps that folder closed whatever a command
says, and with you as the one who approves: Codex could approve by itself before. `mima serve` compares what Codex
reports with what it asked for, and runs nothing if they differ. On Windows that takes the sandbox of an up-to-date
Windows 11 24H2 or newer; without it Codex asks before nearly every command, and `mima` lets the project's edits go ahead where the
mode says so.

What this doesn't stop: a command is judged by its text, which can't catch everything. One that has a program put the path
together, runs a script file that holds it or starts another agent gets through wherever nobody is asked and no sandbox
holds it. That is "Accept everything" for every agent, Claude Code's Plan mode, and a command your own rules always allow.
If the check can't start, OpenCode doesn't run the call, nor does Claude Code from 2.1.295; an older Claude Code and Codex
do. Tried on Windows with Claude Code 2.1.358, Codex 0.180.0, OpenCode 1.19.6 and Pi 1.11.0; not on macOS or Linux, nor
with Antigravity and Grok. The oldest Codex that takes these permissions isn't known: with one that doesn't, your message
doesn't run and the thread asks you to update Codex.

A prompt may carry up to five images (decision 0073). `mima serve` downloads them from Mimamori with the runner token,
which reads the images of this machine's own threads only, and gives them to the agent on its standard input. `mima`
keeps them in memory and writes none to disk; the agent keeps them in its own session, as it does the rest of the
conversation. If one can't be downloaded, the turn fails and says so.

## How events travel

The hook never touches the network: it appends the event to `~/.mimamori/spool/events.jsonl` and
returns in a few milliseconds. If no sender runs, it starts `mima flush` in the background, which
posts the events in batches, waits out network failures (up to 30 seconds between attempts), drops
events older than 10 minutes, and exits once the spool is empty. Grok Build ends what a hook started when the hook
returns, so after a driven Grok turn `mima serve` starts a sender itself. A hook prints nothing for Claude
Code, Codex and OpenCode and `{}` for Cursor, Gemini CLI and Antigravity, and always exits 0.

## Develop

```sh
go vet ./... && go test ./...
```

This folder is developed inside the private Mimamori monorepo and mirrored here on each change.
The contract fixtures in `testdata/contract/` are shared with the server's schema.

## License

[FSL-1.1-ALv2](LICENSE.md): free to read, use and modify, except for a competing product. Each
version becomes Apache 2.0 two years after its release.
