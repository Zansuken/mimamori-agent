# Changelog

What each `mima` release changes in what leaves the machine, and how it behaves.

## 0.1.40 (2027-01-02)

- **A thread may resume by itself each time its plan's limit resets (MIM-241, decision 0115 as amended).** Its owner turns
  it on for one thread, and its helpers follow: three resumes in a row at most without a message from them, for 24 hours at
  most.
  - Mimamori counts, and plans each resume as it plans the one its owner asks for with "Resume at reset". `mima` still asks
    before each one, one minute after the reset, and starts nothing on a no.
  - Nothing new leaves the machine, and nothing new is sent to it. Mimamori offers it from this version, the first it was
    tried with.
- **A thread's agent may start helpers from its first message (MIM-238, decision 0113 as amended).** Until now only from
  its owner's next message. The server sends it only for an owner who agreed to helpers, in a thread with a worktree of its
  own. An agent is now told, with the tool that starts a helper, that one is worth it for work that can go on apart, never
  for a small step.
- **A team may allow no helper in its projects (MIM-238, decision 0112 as amended).** `mima` is given the rule with the
  others and refuses a lead's request before it asks the server; the helpers at work go on.
  - Nothing new leaves the machine. An older `mima` is sent neither, and the server refuses on its own.
- **A refusal of the closed folder quotes the part of the call it stopped at (MIM-268, decision 0121 as amended).** An
  agent whose command had ten steps couldn't tell which one was the matter.
  - The quote is the agent's own text, masked, on one line of 80 characters at most: never a closed path it didn't
    write, where a link leads, or whether something exists. When the part can't be told, the refusal says so.
  - An argument whose name says it is a secret is never quoted, and a call above 32,000 bytes gets its reason alone.
  - After a `cd` that may not happen, the agent is told to write each path with `..` in full too: giving the `cd` its
    full path wasn't enough. That is said only where the call then passes.
  - Nothing new leaves the machine but those words, in the thread's entry that already held the command.
  - What is refused and what runs is the same as in 0.1.39, on every system.
- **A change of agent cuts no long message (MIM-269, decision 0131 as amended).** The new agent had the first 6,000
  characters of the request and 4,000 of the latest message.
  - Past them, the whole message, masked, is in a file the agent is told to read: in the folder of the thread's files,
    for the member only, read-only, gone with the thread. It is no attachment, and is counted nowhere.
  - The new agent is also told the last commit's short hash, whether changes are not committed, and what an earlier turn
    may have left running, each only when `mima` knows it. It is told that Mimamori doesn't know whether a check passed.
  - Nothing new on the wire: the thread's entry is as long as before, and says that the whole message was passed on.
- **A helper's long report reaches its lead whole, in parts (MIM-269, decision 0113 as amended).** The lead's message holds
  10,000 characters as before. When the report is longer it says so, and `read_helper` takes a `part`.
  - The whole report stays on the machine, in the helper's own file beside its state: masked, for the member only, 200,000
    characters at most, the last 4 long ones, gone with the thread.
  - Nothing new on the wire but the part's number, in the lead's own call. The lead's entry of a later part says which one
    was read, in the place of its text. The server is asked about a read as before, without the part.
  - The later parts are of the report the lead began, even when its helper has ended another turn since.
- **A helper's short closing note no longer hides its report (MIM-269, decision 0127 as amended).** With Claude Code, when a
  result's last text has 1,000 characters at most and an earlier one has 2,000 at least and 4 times as many, the lead gets
  both, the long one first.
- **OpenCode 2 is driven where it was tried: 2.7.0 on Windows (MIM-264, decision 0107 as amended).** In the four modes. On any
  other version 2, or on macOS and Linux, no turn starts with it: a thread, a message, a helper, a resume, a change of agent
  or a switch at a limit. OpenCode 1 works as before.
  - Nothing goes to the model until a plugin of `mima`'s, loaded in that very OpenCode, has said back the turn's agent,
    model and rules. What you once allowed for good in OpenCode is asked for again when the mode asks.
  - Not offered on version 2: a web fetch, going back to an earlier message, a message during a turn, thinking levels.
  - OpenCode's own memory, an experiment of version 2, is off in what `mima` runs (decision 0133).
  - `mima` asks OpenCode its version first. No server is left behind by what it asks a version 2.
  - `mima install` adds no live view plugin for a version 2, and `mima status` says so (decision 0106 as amended).
  - Nothing new on the wire: the version was sent already, and is now read as OpenCode 2 writes it. Of a version 2 it can't
    drive, the machine says no model, nor whether someone is signed in.
- **A member sees all the open pull requests of their projects in one list (MIM-168, decision 0138).**
  - New on the wire, only when the machine's owner opens the page or refreshes it: for each linked project on GitHub, up
    to 30 open pull requests, each with its number, masked title, address, author's login, draft or not, when it was
    opened and last changed, its checks and its review in one word, and whether the owner's review is asked for; and
    whether there are more. Else one code. Never a description, a comment, a branch, a file or a diff.
  - `mima` reads them with the member's own `gh`, 20 projects at most, 4 at once, 30 seconds in all. It writes nothing on
    GitHub, keeps nothing, and logs nothing of a pull request. A new question stops the one before, its `gh` with it.
  - When GitHub gives only a part, as to a token that can't read the checks, the rows stay and the rest is `unknown`.
  - For issues too (decision 0103): why `gh` failed is read on its error output alone, never in a title, and a limit of
    GitHub's is no longer said to be a repository the account can't read.
  - An older server never asks.

## 0.1.39 (2026-12-31)

- **The machine says which model each of Claude Code's names stands for (MIM-263, decision 0079 as amended).** The
  page shows "Opus 5.6" where it showed "Opus", to the machine's owner only.
  - New on the wire: with the list of agents, `resolved` on a model of Claude Code's (`claude-opus-5-6` for `opus`),
    and `fable` in that list when Claude Code offers it. `resolved` is sent only once the server says it takes it.
  - Read from the answer `mima` already asked Claude Code for: no new process and no message to a model.
- **Every agent driven from Mimamori is given its member's own notes, and four may offer one (MIM-253, decision 0132).**
  - New to the machine: with each command that starts a turn, the thread owner's notes, 60 short lines at most. They go to
    the agent by its own way for added instructions, for that turn, never on a command line. The file that holds them
    for a turn is in `~/.mimamori/notes`, read by the agent's own process or by `mima`'s hook, and removed with the turn:
    nothing more of that folder is opened to an agent. No file of an agent or of a project changes.
  - New on the wire: how many notes the agent was given, and a note that Claude Code, Codex, Antigravity or OpenCode
    offers with the member's words behind it, both masked, for the thread's owner alone. Nothing is kept until they say
    so. The call is in no entry, progress or event. Pi and Grok Build only read.
  - A note never holds a character nobody sees, but those of an emoji: `mima` refuses an offer that has one.
  - Not proven with OpenCode 2.x: `mima` can't run a turn of it yet, notes or not.
  - An older server sends no notes, and is told nothing.
- **Claude Code's own memory, and Codex's, is off in every run `mima` drives (MIM-254, decision 0133).** By that run's
  environment and settings: no file of the member or of the project changes, and an agent started in a terminal keeps its
  memory. A Claude Code too old to know the setting runs as before.
- **A member can bring Claude Code's own notes into their memory (MIM-254, decision 0133).**
  - New on the wire, only when the machine's owner opens the list: each note's masked line (500 characters at most)
    and its project, up to 100 notes, and how many are not listed. For linked projects only. Never a path, a file
    name or a folder: a note that names a place on the machine is counted, not sent.
  - `mima` only reads those files: regular ones, of 64 KiB at most, following no link. An uncertain project folder
    gives no notes. An incomplete scan gives no answer, including over 5,000 entries or 200 note files per project,
    an oversized file or more than 10 seconds overall. Nothing of a note is logged.
  - An older server never asks.

## 0.1.38 (2026-12-29)

- **`mima serve` no longer freezes when a page asks what waits for a turn (MIM-245, decision 0130).** In 0.1.37 the loop
  that read the question handed its answer to a channel that only this same loop empties, and waited for good: the
  machine showed offline and took no message, while a turn already running went on unseen. The answer is now written at
  once. The server no longer asks a 0.1.37. A 0.1.37 that is already frozen must be restarted: `mima update`, then
  `mima serve enable`.

## 0.1.37 (2026-12-29)

- **A thread made from a clone on a detached commit no longer shows other people's files (MIM-244, decision 0088).** When
  the project's clone was on no branch, the thread's changes were counted from the commit its worktree was made from, so a
  branch moved to the latest `origin/dev` listed everything `dev` had gained. They are now counted from the most recent
  commit the thread's branch shares with a branch of origin's (its own branch, pushed or tracked under any name, and
  `origin/HEAD` left out), a pull request may go into `dev` (when origin has one that holds that commit) as well as the
  default branch, never another branch of origin's, and when no start can be told the changes say so and list no file.
  With no branch of origin's at all the commit the worktree was made from stays the start. A clone on a branch is counted
  as before.
  - New on the wire: a reason, `no-start`, in the changes, sent only once the server says it takes it; no path or branch
    name beyond what was sent.

- **A thread can go on with another agent at a usage limit, on its owner's order (MIM-246, decision 0115 as amended).**
  The server keeps the member's order of agents and decides; `mima` takes its `thread-send` marked `switch` as any change
  of agent (MIM-148's `changeAgent`, the same checks and handover), and also refuses an agent that is at its own limit
  on this machine with a reset still ahead, this very thread's former agent included. Before the new agent reads
  anything, what the stopped agent changed in the thread's own worktree is committed on the thread's own branch
  (`mimamori/…`), with no Git hook run, never pushed; a thread with no worktree of its own keeps its files as they are. A
  switch that came during a turn which ended well is dropped, and the room is told (`thread-switch-dropped`, the
  switch's command id and nothing more) so that its owner's page no longer says it happened. A helper switches while its lead works. While the member
  keeps an order on (the room's `orders`), its lead hears nothing of the turn that met the limit until the server's ack
  says whether anything follows (`next`), then one report, the next turn's, which says that the helper changed agent and
  never why; a refused switch, a wait never ordered or five minutes with nothing started give the lead its report.
  - Without `switch`, a change of agent is as before. With no order, or before the room said (offline), the lead is told
    at once, as before.
  - Nothing new leaves the machine: the switch is the thread's own content, and a refusal's words never tell the limit.

- **Codex: the reset of its usage limit is no longer lost (MIM-246, decision 0115).** At the first real Codex limit
  (Codex 0.180.0), the last update before the failure was another limit's (`"premium"`) with no window, after
  `"codex"` with the right reset, and `mima` kept only the last one: it said that Codex doesn't say when it resets. Each
  limit's windows are now kept apart, and an update with no window erases nothing. When the turn ends on the limit and
  no window said is used up, `mima` asks Codex `account/rateLimits/read` once, with three seconds, before closing it: no
  clear answer leaves the reset unknown, as before. The error's sentence is never read, and nothing more leaves the
  machine.

- **Pi: the plumbing to recognize a usage limit, with no provider recognized yet (MIM-252, decision 0115).** Tried with
  Pi 1.10.0 on a local fake provider: Pi's extension is given a provider answer's status and headers, never its body
  nor a code, and no plan Pi documents says in a header that it is used up (a bare 429 is what a short rate limit sends
  too). So no provider can be told for sure, and the list of rules `mima` gives the extension is empty: a Pi thread keeps
  the provider's error, as before, and the extension listens to nothing. When a provider can be told for sure, it is one
  rule: then the turn ends on the limit and the thread can resume at the reset, as for Claude Code and Codex.
  - Nothing new leaves the machine: a rule's match is one number, the reset, between the extension and `mima`, and only
    that the limit was reached and when it resets goes on, as for the others. A local model has no rule.
  - A Pi that doesn't send the event, or a provider with no rule, behaves as before.

- **Antigravity's usage limit is recognized, and the thread can resume at its reset (MIM-250, decision 0115).** `agy acp`
  says nothing of a limit, so after a turn fails `mima` runs `agy usage --json` once, with five seconds, and reads
  whether the limit of the group that covers the thread's model (Gemini models for a Gemini model) is used up. If so the
  turn ends on the limit, its owner sees it with the reset when `agy` gave one, and "Resume at reset" works as for Claude
  Code and Codex. Any other failure, a limit with something left, the command failing, timing out or printing something
  else, a model no group covers, a Gemini API key (which has no plan) and an `agy` older than 1.5.22 keep the turn's
  error, as before.
  - Nothing new leaves the machine but that the limit was reached and when it resets: never how much is left, a group's
    or a plan's name, or `agy`'s words. The command writes in `agy`'s own folder what its first command always writes (a
    default project record, logs); it runs no model and starts no conversation.
  - Seen with `agy` 1.6.5 against the real account, once, with a full allowance: no real limit has been seen.

- **A thread can change agent between two turns (MIM-148, decision 0131).** A `thread-send` may name another agent:
  `mima` hands the thread over in one place (`changeAgent`, which MIM-246's switch at a usage limit will call), then runs
  the message there. The new agent starts a conversation of its own, in the same folder and on the same branch (a new
  Claude Code or Pi session gets a new id; going back to an earlier agent never resumes its old conversation), and reads
  first a short handover put together with no AI from the thread's masked entries: the request (for a helper, its lead's
  task; a first message with only a file stays the request), the last plan, the previous agent's last reply, the latest
  message when it isn't the first, and the state of the branch. Never a tool's input or output, nor what going back took
  away. It is told where the files of earlier messages are in `~/.mimamori/files/<thread>/`, as a first agent is, and a
  lead's open helpers with their names and states; images are counted. The thread gets an `agent` entry with what was
  received, which says how many files and helpers and never where nor which.
  - New on the machine: `~/.mimamori/threads/<thread>.known`, for the member only. It keeps what a handover is made of (the
    first message, then the last 8 with their last reply and plan, masked and cut), since the journal drops an entry once
    the server has it. It goes with the thread.
  - Refused, with the reason under the message, and nothing changed: during a turn, an agent this `mima` can't drive,
    one the team doesn't allow, a mode that lets the new agent do more without asking than the thread's did (Codex's
    Accept edits runs commands, Antigravity's Plan edits), an agent with no mode as strict, and an agent that can't lead
    for a lead with open helpers. Also an agent the machine last said it lacks or no one is signed in to (or whose
    program can't be found when it hasn't said), and a command (`/review`) for a message: the handover would go first.
  - A change that reaches the machine while a turn runs (one started meanwhile by the watch, a helper, a resume) is never
    written into that turn: the message waits in the queue with its change, which is decided as its turn comes.
  - Waiting messages go to the new agent in order, the handover before the first. Going back to a message from before
    the change is refused: the places to go back to are forgotten at the change.
  - The thread's mode is kept on the machine as its owner last set it, to measure the change by.
  - Nothing new leaves the machine: the handover is thread content, kept as the thread (0065).

- **OpenCode's usage limit is recognized, and the thread can resume at its reset (MIM-249, decision 0115).** When an
  OpenCode thread meets the limit of its own Go plan or its free tier, the turn now ends, and its owner sees that the
  limit is reached and, when OpenCode's provider said it, when it resets, as for Claude Code and Codex. "Resume at reset"
  works for it. Only a code OpenCode gives for these two limits counts (`account_rate_limit` and `free_tier_limit` in
  OpenCode 1.x, heard by `mima`'s plugin, whose turn is cancelled so that OpenCode stops retrying; `provider.go-limit` and
  `provider.free-limit` in the prompt's error of OpenCode 2.x). A sentence is never read. A short rate limit, an
  overloaded server, a network failure, another provider's quota, a workspace's budget and any model of another
  provider stay the turn's error, as before. An OpenCode that sends none of these codes behaves as before.
  - New on the wire: nothing but what 0115 already lets through, that the limit was reached and when it resets. The
    plugin hands `mima` one number, the time of OpenCode's next attempt, never a name, a link or OpenCode's words.
  - Seen against OpenCode 1.19.6 and 2.7.0 with a local fake provider, not against OpenCode's own service. 2.7.0
    changed its plugin API, which the rest of the OpenCode driver (0107) is not proven against.
- **A message waiting for the end of a turn is shown again, and none runs twice (MIM-245, decision 0130).** The queue of
  a driven thread was in the daemon's memory only, so its owner's page lost sight of a message that still waited after a
  reload, and sent it again: it ran three times in a Codex thread. Now `mima` answers a `thread-queue` question from the
  owner's page with what waits, in order: each message's id, its words, how many attachments it has (no name, no file)
  and whether it was sent now. Mimamori passes it on and keeps and logs none of it.
  - The queue is also written in the thread's own file, as the messages kept at a usage limit are. A message leaves it
    when its turn starts, or when it is sent into the turn, removed or stopped.
  - After a restart of `mima serve`, what waited is **not sent**: it runs by itself never, and a message that comes again
    with the same id runs nothing. Its owner may send it, as a new message, or remove it (`thread-unsent-send`,
    `thread-unsent-remove`); the first carries the team's rules, which `mima` judges again.
  - A message runs once: its id is taken once by the machine, whether a page sends it again, the room sends the command
    twice or the connection is lost between.
  - Only the owner's own words are told, not a lead's or the watch's. An older `mima` doesn't read the question: the page
    says it can't tell what waits.

## 0.1.36 (2026-12-29)

- **The closed-folder guard no longer refuses text that nothing runs (MIM-222, decision 0121).** On Linux and macOS, a
  driven agent may write a file with a here-document (`cat > a.ts <<'EOF'`) whose text names `~/.mimamori`, the home
  folder or `../..`, when every command of the call runs nothing it is given (`cat`, `tee`, `echo`, `ls`, `mkdir`, `cp`
  and the like). A message given whole between quotes to `git commit`, `git tag`, `gh pr` or `gh issue`, or on their
  input from a here-document, is not read as paths either, when nothing in the call writes a file and Git is given no
  option that runs a program. Everything else in the call is judged as before, the file written too.
  - The same goes for a PowerShell here-string (`@'` … `'@`) written with `Set-Content`, `Add-Content` or `Out-File`,
    when PowerShell and Bash read the call alike, and for a patch given to `apply_patch`: its text is left out, and
    every file it adds, changes, moves or deletes is judged as a path the call writes.
  - Still refused, and listed in 0121: a here-document written and run, tested, committed or sent in the same call (two
    calls pass), a script given inline, a `cd` that may not happen before a `..` that would lead into the folder, and
    anything on Windows, where cmd runs a here-document's lines.
  - A refusal now says, where it can, what couldn't be judged and what form passes: write the file in a call of its
    own (on Windows, with the edit tool), make an inline script's change with the edit tool or save it as a file, give
    each `cd` its full path. It never names a closed path. Any other refusal
    reads as before.
  - Nothing new leaves the machine.

- **A lead is given a helper's report, and the answers that came after it (MIM-231, decision 0127).** When a background
  task ends after a Claude Code helper's result and its agent speaks again, or a message queued for the helper starts a
  second turn right after the first, the lead used to get only the last text, often one line. Now it gets one message,
  at the end, with the report (the last text before the agent's first result) and then each later answer, marked as
  coming after it. Past 10,000 characters the report is kept first and the message says that part was cut.
  `read_helper` returns the same text. A turn with a single text gives the lead exactly what it gave before. Codex,
  Antigravity, OpenCode, Pi and Grok Build end a turn at their first result and behave as before.
  - Nothing new on the wire: it is text the helper wrote, already sent as its entries, masked.

- **A sandbox build, for trying a freshly built `mima` for real before a release (MIM-233, decision 0128).** Built only
  by `pnpm mima:sandbox`, with the `mimasandbox` tag, never published. Such a build reaches no service manager: `mima
  serve enable`, `serve disable` and `setup` refuse, and nothing calls `systemctl`, `launchctl` or `schtasks`. It checks
  updates with a throwaway key set at link time and only that key (given none, it installs no release), and its daemon logs where `MIMA_SANDBOX_LOG` says.
  - A release build is unchanged: it has no such key (a link-time value finds nothing to set), still trusts Mimamori's
    release key only, ignores `MIMA_SANDBOX_LOG`, and installs and runs its service as before.
  - Nothing new leaves the machine.

## 0.1.35 (2026-12-28)

- **A lead may give a helper a short name when it starts it (MIM-220, decision 0126).** The `start_helper` tool takes an
  optional `name`, on one line and 60 characters at most, which becomes the helper's title in Mimamori in place of the
  one made from its task. Without one, the title is made as before.
  - New on the wire: that name, masked like the task, with the start request, and nothing else. `mima` sends it only
    after the server has said, on its `agents-ask`, that it takes a name (`helperNames: true`). With an older server the
    name is dropped on the machine and the helper starts as before; an older `mima` doesn't offer the field, and its
    helpers are titled from their task.

- **The Git commands `mima` runs by itself in every driven thread no longer start a program that only the repository's
  config names (MIM-217, decision 0113).** MIM-211 did this for a helper's worktree and its commit. Now it covers the
  snapshot of a folder when a thread starts and before each turn, the comparison after a turn or a look, the look at the
  branch that follows it, `git status` in a lead's folder before a helper starts, the look at a worktree before it is
  removed and its removal, and going back to a message. An agent that can write `.git/config` could otherwise name a
  filter, `core.fsmonitor` or another program there, and `mima` would start it outside the thread's approvals.
  - What you set in your global or system Git config runs as before, Git LFS installed globally included. The buttons
    you click (Ship, Commit, Push, Merge) keep your hooks and filters, and the repository's. Starting a worktree thread
    still runs the repository's checkout filter and `post-checkout` hook, so your own Git LFS `--local` files arrive whole.
  - A file under a filter that only the repository sets (Git LFS installed with `--local`, git-crypt, a filter that
    changes the content) is now kept in a snapshot as its bytes on disk, and going back writes those bytes: the file is
    the same to the byte afterwards, whatever the repository's rules on line endings, `ident` or `working-tree-encoding`
    say. A sparse checkout's files outside the cone are left alone. Going back to a snapshot an older `mima` made runs
    the repository's filters, which it went through, and none of its other programs.
  - In a folder thread, such a file counts as changed only when its bytes changed. A worktree is compared with a
    commit, whose copy went through the filter, so `mima` can't tell: when Git sees such a file touched, the page says
    that changes may exist that can't be listed, above Ship too, which stays offered. New on the wire: that flag alone
    (`unsure: true`), never which files nor how many, sent only once the server says it takes it.
  - The cost: reading such a file once per change (one 200 MiB file, about half a second), then about 30 ms a turn on a
    repository of 2,400 files; without such a filter, about 1 ms. Each version read is kept among the repository's
    objects, about its size for an LFS file: a snapshot's while its thread's refs last, a comparison's until Git's own
    clean-up.

- **A machine that only runs Mimamori threads follows a release within the hour (MIM-219, decision 0124).** Until now only
  `mima flush`, started by the hooks of an agent, updated `mima`: with no agent started in a terminal, `mima serve` stayed
  on an old version. Mimamori now tells `mima serve` the latest release after it connects, then every half hour, and it
  updates itself as `mima flush` does: same signature check, same `mima.bak`, `MIMA_NO_AUTO_UPDATE` still turns it off, and
  a development build never updates. The daemon starts again on the new version only between turns, as before (0074).
  - Two updates never swap the file at the same time: `mima flush`, `mima serve` and `mima update` share a lock
    (`update.lock`, in `~/.mimamori`), and one that finds it held tries again later. A lock left by a process that died
    ends after 2 minutes.
  - The holder of the lock keeps it fresh while it works, so a slow update is never taken over; `mima update` gives up
    after 3 minutes. If the release isn't published yet or the update fails, `mima serve` tries again by itself every
    10 minutes. Where the previous version's backup can't be removed (on Windows, while the daemon runs from it), the
    update says so before downloading anything.
  - A `mima` older than 0.1.35 is sent nothing new. Nothing new leaves your machine: the message comes to it, and it
    downloads from GitHub, or Mimamori's copy, as before.

- **`mima serve`'s log names no path, and helpers start under a deep home folder (MIM-218, decisions 0113 and 0121).**
  - An error the daemon logs used to be the system's own words, and could name two full paths (`rename <path> <path>:
    Access is denied`). Every error `mima serve` logs now says what could not be done and why, with no path: the links, a
    thread's files and state, the update (also in `mima status`' last update), the project logos, the agents' plugins and
    gates. A test fails if a log line is given an error as it is.
  - Helpers (0113) talk to `mima serve` over a socket, and a Unix socket's path is limited to about 100 characters: under a
    deep home folder they did not start, and only the log said why. The socket is now opened in a short folder only you
    can open when the path in `~/.mimamori` is too long: `$XDG_RUNTIME_DIR` on Linux, your own temporary folder on
    macOS. A driven agent is refused that folder as it is refused `~/.mimamori` (0121). Where there is no such folder
    (Windows, or a system that doesn't give one), the page says that helpers can't start on this computer, and their
    switch no longer shows on.
  - New on the wire: a flag `helpers: false` on each agent a machine reports, only when it has no place for the socket,
    and only once the server has said, on the channel, that it takes the flag (an older server refuses it). A `mima`
    older than 0.1.35 says nothing, and its page is as it was. Never a path.
  - **On macOS with a deep home folder, Codex can no longer write in the temporary folder (`$TMPDIR`).** The socket's
    folder is in it, and Codex's sandbox can't close one folder in a place it may write: it reads and writes the
    project, and reads the rest, as before. If `TMPDIR` is not set, no place is used and helpers can't start: `/tmp` is
    everyone's.

## 0.1.34 (2026-12-28)

- **On Windows, a `node.exe` in a project no longer runs in place of Node (MIM-216, decision 0066).** An agent installed by
  npm is a script (`pi.cmd`, `codex.cmd`) that starts `node` by its name alone, and Windows looked in the current folder
  before the `PATH`: a `node.exe`, `node.cmd` or `node.bat` of a repository would have run with your rights, before any
  check of `mima`. Every agent `mima` starts now has `NoDefaultCurrentDirectoryInExePath=1` in its environment: turns,
  helpers, going back to a message, what `mima serve` asks an agent for its version, sign-in, models and skills, and
  `mima install`. A value of your own can't turn it off.
  - **What an agent runs gets it too: a program of the current folder is started as `.\tool`, no longer `tool`.** This
    goes for a command in `cmd.exe`, and for a hook or an MCP server your project names by a bare name that is only
    in its folder: write `.\tool`, or its whole path.
  - An agent you start yourself in a terminal doesn't change, nor do macOS and Linux. Nothing new leaves your machine.

## 0.1.33 (2026-12-28)

- **Pi's subagents start on Windows (MIM-210).** With Pi installed by npm, its `subagent` tool failed with
  `spawn pi ENOENT`. It now starts the same Pi that runs the turn, on every system, without a shell: the text a model
  writes for a subagent is never read as a command, and a program named `pi` in your project is never taken for it. `PI_BIN`
  still names another program. As before, a subagent is refused `~/.mimamori` and starts no other.
  - On Windows, Stop also ends what a Pi turn or its subagent left running through Git Bash.
  - Nothing new leaves your machine.
- **Many worktrees removed at once (MIM-213).** Those of one repository now go one after the other: when driving was turned
  off for a team, Git could fail one that met another's half-removed. One that waits more than two minutes for its turn goes
  at the next daily clean-up.
- **A slow agent keeps its models (MIM-213, decision 0079).** An agent that takes more than 15 seconds to say what it offers,
  or fails to, as on a busy machine, no longer loses its list of models: `mima serve` gives the one it last said, for 7 days
  at most, from `~/.mimamori/models.json`. One that answers with none, is signed out or is gone has none. Nothing new leaves
  your machine.
- **Making a helper's worktree and committing its work run no program that the repository's Git config names (MIM-211,
  decision 0113).** Nobody clicks for these two, and an agent could have written that config: a filter, a signing
  program, `core.fsmonitor`, a hook that is a setting. What you set in your global or system Git config runs as before.
  - Git LFS keeps working when it was set up with `git lfs install`. **With `git lfs install --local`, a helper gets the
    pointer files**, not their content, and so with an `lfs.extension` or an `lfs.customtransfer` in the repository's config.
    The same goes for any filter set there only: with git-crypt, a helper gets the encrypted files.
  - `mima` then leaves the files such a filter covers out of the helper's commit when they changed, and the agent that
    started the helper is told. To have the filter in helpers, set it in your global config.
  - In a partial clone, Git downloads no missing object there: a helper that needs one does not start, and says so.
  - A filter that waits is stopped, with what it started: after 5 minutes, or 30 seconds at the commit. Helpers need Git 2.31 or later.
  - Your own threads and your Git config don't change, and nothing new leaves your machine.
- **On Windows, `mima`'s Git commands no longer go through a junction to `~/.mimamori` (MIM-214, decision 0121).** Git for
  Windows walks into a junction as into a folder. One in your project that led to `~/.mimamori`, into it or to a folder
  that holds it could bring your machine's token and other threads' files into a thread's diff, a snapshot or a commit.
  They are now left out, wherever the junction is.
  - A junction that can't be followed stops the diff, the snapshot and the commit. The commit says why, without naming it.
  - If something of `~/.mimamori` was staged through a junction, `mima` commits nothing until you unstage it.
  - **Going back to a message no longer deletes or writes over files through a junction, wherever it leads.** When putting
    the files back would need to, they stay as they are and the thread says that they were not put back.
  - **Cleaning up a worktree no longer empties the folders its junctions lead to.** Git did, for a junction your repository
    ignores, such as a `node_modules` shared with your main folder. The junction goes, what it leads to stays. A worktree
    that changed while it waited to be removed, or that Git would refuse to remove, keeps its junctions.
  - On every system, `~/.mimamori` alone no longer counts as work that is not committed, in a home folder kept in Git too.
  - macOS and Linux don't change otherwise: Git keeps a link as a link there. Nothing new leaves your machine.

## 0.1.32 (2026-12-28)

- **Attach any file to a message (MIM-156, decision 0119).** A message of a driven thread can carry files besides
  images: a log, a CSV, a PDF, anything but a folder, a `.env` file or a private key. `mima serve` downloads each with
  its own token into `~/.mimamori/files/<thread>/`, outside your project, readable by you only, never executable, and
  never opens or runs it. The agent gets your message and where each file is. The folder goes with the thread, at once or
  at the next clean-up.
  - Claude Code and OpenCode are allowed to read that folder of the thread without asking, and nothing else: writing
    there still asks. Codex and Pi read it without asking too. Antigravity and Grok Build were not tried: they ask
    as they do to read outside the project.
  - On Windows, that folder keeps the rights of `~/.mimamori`, so that Codex's sandbox can read it. If those rights let
    Everyone, Users, Authenticated Users, Guests or Anonymous in, `mima` closes the folder to them, and Codex may not be
    able to read a file there.
  - Nothing new leaves your machine.
- **A project's setup and other commands (MIM-166, decision 0123).** A project can have one setup command and up to five
  others, written on its page in Mimamori. `mima serve` runs one only once you agreed to its exact text for that project on
  this machine. It keeps your agreements in `~/.mimamori/commands/agreed.json` and checks them itself, whatever Mimamori
  says. A changed text asks again.
  - The setup runs once in each new worktree, before the agent, 15 minutes at most, never in the project folder. If it
    fails, the agent starts with the end of the masked output in its message.
  - A helper gets it only if you agreed to it, and if the agent that started it has committed nothing since its own worktree
    was made or works in "Accept everything". Else it starts without, and its thread says why.
  - The others start from a thread, by its owner, 8 hours at most. They end when you stop them, when the thread is archived
    or deleted, before its worktree is cleaned up, when driving is turned off and when `mima serve` stops. Ending one ends
    the processes it started, but for a program that detaches itself on purpose on macOS and Linux, or that a service
    starts for it on Windows. After a crash, the next `mima serve` ends what was left.
  - They run nothing once the thread's folder is linked to another project, or its worktree replaced by a link.
  - They get your environment without `mima`'s tokens or any `MIMAMORI_` variable, and the agent has no way to reach them.
    On Windows, a script of the folder needs its path (`.\setup.bat`), so none can pass for a program of your `PATH`.
  - New on the wire, in a project with commands only: of each command's last run in a thread, its text, where it ran, how
    it ended, when, its exit code and its last 200 lines, masked. An update of `mima` waits for a running command.
  - Tried on Windows. Its tests also pass on Linux. Not tried on macOS.
- **Driven agents are kept out of Mimamori's own folder (MIM-202, decision 0121).** `~/.mimamori` holds this machine's
  tokens and your other threads' files, and Codex and Pi could read it without asking, as could any agent in "Accept
  everything". A driven agent is now refused all of it but its thread's own worktree and attached files, in every mode,
  without asking you. A search or a listing that starts above the folder is refused as well, and so is a command `mima`
  can't work out when it could lead there.
  - A command is judged by its text, which can't catch everything. In "Accept everything", in Claude Code's Plan mode, or
    when your own rules always allow a command, a program that puts the path together or a script file that holds it
    still gets through.
  - The agents that Claude Code, Codex and Pi start by themselves are held to the same rule.
  - If your project is your home folder, an agent can't search the whole of it: it has to name a folder in it.
  - Each call of Claude Code, Codex and OpenCode starts `mima closed-gate` for a moment. If that can't start or answer,
    OpenCode doesn't run the call, nor does Claude Code from 2.1.295. An older Claude Code and Codex run it.
  - In a driven thread, Claude Code's hooks run even if you or the project turned them all off (`disableAllHooks`): a
    cloned project's own hooks too.
- **`mima`'s own Git commands leave `~/.mimamori` out (MIM-209, decision 0121).** If your project is a repository that
  holds the folder, as a home folder kept in Git does, the thread's diff, going back to a message and the commit a thread
  makes no longer take it, whatever your `.gitignore` says. If you staged something of it yourself, the commit is refused
  and says so: unstage it first. Tried on Windows.
- **Codex asks you before it writes outside the project, on Windows too (MIM-202, decision 0121).** In "Accept edits" on
  Windows, Codex gave such requests to a reviewer of its own, which said yes in your place. `mima` now names you as the
  one who approves, on every thread.
  - Each thread opens with permissions of its own, which keep `~/.mimamori` closed to commands in "Ask each time" and
    "Accept edits". If Codex reports others than those asked for, your message doesn't run and the thread says why.
  - On Windows that takes an up-to-date Windows 11 24H2 or newer. Without it, Codex asks you before nearly every command.
  - In those two modes a command can no longer list your home folder or the root of your disk.
  - In "Accept everything", and on a Windows without that sandbox, Codex can no longer type into a program that runs.
  - Codex no longer adds the project to the trusted ones in your `config.toml` when a driven thread starts.
  - Elsewhere on your machine, Codex and Pi still read without asking.
  - Codex's sandbox goes through each file and folder at the top of your home folder. With thousands of them it starts
    slowly. If it hasn't started after two minutes, the turn ends and the thread says why and what to do (MIM-212).
- Tried on Windows with Claude Code, Codex, OpenCode and Pi. Not tried on macOS or Linux, nor with Antigravity and Grok
  Build: both refuse the folder too, by unit tests only. Nothing new leaves your machine.

## 0.1.31 (2026-12-25)

- **Go back to an earlier message (MIM-138, decision 0116).** On a thread of yours, **Go back to here** takes the
  conversation back to before a message you sent: Claude Code, Codex, Antigravity and OpenCode can. The agent copies its
  own conversation up to there and the thread goes on in the copy; `mima` edits none of the agent's files. Before each
  turn of a thread in its own worktree, `mima` keeps a snapshot of the files under `refs/mimamori/turn/`, without those
  Git ignores: you can put them back too, new and deleted ones included. The branch, its commits and what is pushed never
  move. Right before, the present is kept under `refs/mimamori/back/`: Undo returns to it until the thread's next
  message, and Git can after. These refs are never pushed and go when you delete the thread. No Git hook of the
  repository runs for them. Going back ends a watch on the pull request. For Claude Code, `mima` reads the ids of the
  messages in its transcript, and its hooks now get the thread's id in `MIMAMORI_THREAD`, as Codex's do. New on the
  wire: for each turn, whether the thread can go back to before it, with its files or not; and when it went back, to
  which message, whether the files were kept or put back, and why it failed if it did. Never a snapshot, a ref or an
  agent's id.
- **An agent can start helper threads (MIM-135, decision 0113).** From a thread's panel you can let its agent start
  others: Claude Code, Codex, Antigravity, OpenCode and Pi can, in a thread with its own worktree, and any agent this
  machine drives can be the helper. Off until you turn it on, thread by thread; 3 at once and 10 in all. The agent asks
  `mima serve` through tools it gets for that turn only, over a Unix socket in `~/.mimamori`: no port, and nothing
  written in the agent's settings or in your project. Mimamori answers each request first, and a helper never runs in a
  looser mode than the thread that started it. A helper works in its own worktree; when its turn ends well, `mima`
  commits what is left on that branch, on this machine only, never pushed or merged, and without running the
  repository's Git hooks. A watch does not push what a turn on a helper's result left: it goes with the next push. The
  first thread gets one turn with the helper's last reply, 20 in a row at most without a message from you. New on the
  wire: what the agent asks its helpers, and a helper's last reply passed on to it (10,000 characters at most), both
  masked and kept like the thread.
- **Resume a thread at its plan's reset (MIM-152, decision 0115).** When a driven turn ends on your agent's usage limit,
  the thread now says so and when it resets. For Claude Code and Codex, which tell the time, you can press **Resume at
  reset**, each time: one minute after it, `mima serve` asks Mimamori, then sends what was waiting, or "Continue where
  you stopped." Nothing starts without a yes. Several threads go one after the other, and stop if the limit comes back.
  A machine that was off resumes within 12 hours of the reset, or not at all. A message of yours, a stop, archiving or
  going back to an earlier message cancels it. Messages that waited are now kept in the thread's file under
  `~/.mimamori`, each until its turn starts, instead of failing one by one. Grok doesn't say when its limit resets, and Antigravity, OpenCode and Pi don't say in a way `mima`
  can rely on that one was reached: no resume there. New on the wire, for you only: that the limit was reached, when it
  resets, that `mima` asks to resume or dropped the order, and why; and, kept with the thread, that a message was sent at
  the reset. None of these holds your plan's name, how much is left or the agent's own words, and nothing of it is
  logged. Who reads the thread is never told, but sees a turn that failed and a later one, and may guess. A limit `mima`
  doesn't recognize is, as before, the turn's error in the agent's words: Grok's "Rate limited" is one when it comes
  without the field `mima` reads.
- **Send a message into the running turn (MIM-151, decision 0114).** Claude Code, Codex, Antigravity, OpenCode and Pi
  take a message while they work: **Send now** on a thread puts yours into the turn, without stopping it. It keeps the
  turn's model, mode and level, and waits while the agent asks for an approval or an answer, or when it starts with
  `/`. Your team's rules hold for it as for any message. `mima` sends a message once: when it can't tell whether the agent got it, the thread says so and it is not sent
  again. Nothing new leaves the machine. To tell which message Claude Code took, `mima` now starts it with
  `--replay-user-messages`.
- **Your team's rules for driven agents (MIM-140, decision 0112).** A team owner can set the loosest permission mode
  and the agents allowed in the team's projects. `mima serve` is given those rules with each start, message and turn of
  a watch, keeps them beside the thread, and refuses what they forbid on its own: a turn of an agent or a mode they
  don't allow doesn't run, a mode can't be loosened past them during a turn, and a plan isn't carried out where the
  team allows Plan only. Antigravity carries its plan out by itself, so it doesn't run where the team allows no more
  than Plan or Ask each time. When the rules get stricter, a running turn is lowered at once where the agent can, waiting
  messages follow, and the turn of an agent no longer allowed is ended. Nothing more leaves your machine. Personal
  projects and agents you don't drive from Mimamori are left alone.
- **The commands and skills an agent has (MIM-139, decision 0111).** When you open the menu of a thread's composer (`/`,
  or the Commands button on a phone), `mima serve` says the names of that agent's commands and skills in the linked
  project, with one line of each (150 characters at most, masked, 100 entries at most), to you only. Mimamori keeps and
  logs none of it. Never a path, a skill's content, or a skill of a folder that is not linked; a description that quotes
  a path is left out. For Claude Code, `mima` asks one `claude` with no prompt, hook or session, from a folder of its
  own with the project added; for Codex, one app server with no thread; for Antigravity, it reads its skill folders, and
  only the head of each file. A `/compact` in a Codex thread is now Codex's own compaction, not text.
- **Watch a pull request (MIM-137, decision 0110).** From a thread's panel you can have `mima serve` watch its pull
  request with your own `gh`, every 2 minutes while checks run and every 10 otherwise. When the latest commit's checks
  fail, or it conflicts with its base, the agent gets a turn; after a turn that ends well, `mima` commits what is left
  and pushes the thread's branch, never forced, never a merge. It stops after 3 turns that don't get the checks
  passing, after 14 days, when the pull request is merged or closed, or when you stop it. Off until you turn it on,
  thread by thread. New on the wire: that a watch is on, why it stopped, and how many new review comments there are,
  never their text or author. No comment reaches the agent.
- **How hard a driven thread thinks (MIM-153, decision 0109).** With its models, `mima serve` now says the thinking
  levels each one takes, for Claude Code, Codex and OpenCode, to you only. You can pick one from a thread's model menu;
  with Default, the agent is started as before. To read Claude Code's, it starts one `claude` with no prompt, hook or
  session, and keeps only the levels of its four aliases. With a level set, `CLAUDE_CODE_EFFORT_LEVEL` is taken out of
  that turn's environment, which would win over it. An OpenCode session keeps a level: back to Default, `mima` puts back
  what the session had. The agent's thoughts never leave the machine.
- **OpenCode settings that don't read are named (MIM-190).** With a syntax error or a wrong value in your
  `opencode.json`, a driven thread said that OpenCode had not kept to the permission settings, and to update. It now says
  that OpenCode can't read its settings, and to run `opencode debug config` on that machine. The turn still does not run,
  and nothing of the file or of what OpenCode said about it leaves the machine or is logged.
- **Antigravity asks before it changes what decides how an agent runs (MIM-189, decision 0078).** In "Accept edits", agy
  asked for `.git` by itself but wrote `.claude`, `.cursor`, `.agents`, `.mcp.json` and the like without a word. Now a
  driven thread asks for each, also through a link or a junction. `.agent`, `_agents` and `_agent`, which agy reads as
  `.agents`, are asked for too, by Antigravity, Grok, OpenCode and Pi. How it behaves: each turn's `agy acp` is given a
  hook of `mima`'s, for that process only. Before your message, `mima` sends a line that the hook ends before the model,
  and your message doesn't run if it doesn't. That line stays in agy's conversation, and `mima hook` counts it as no
  turn of yours. Nothing is written in your agy settings or in the project, and nothing more leaves the machine.

## 0.1.30 (2026-12-24)

- **The first OpenCode turn on a machine gets the time to install (MIM-114).** OpenCode installs the packages its
  plugins need before it answers its first command, which can take more than a minute: `mima` now waits up to five
  before the prompt, where it gave up after one. Stop still ends it at once.
- **A long refusal to merge keeps its beginning (MIM-114).** GitHub says why first: `mima` sends the start of what it
  said, cut at the end of a line, where it sent the end. Still masked, and no more than before.
- **Stopping a Codex thread.** `mima` now always tells Codex to interrupt the turn, also when it was waiting for an
  approval or had just started.
- **"Accept edits" asks before a change to what decides how an agent runs (MIM-114).** For OpenCode and Pi, as for
  Grok, a change to `.git`, `.claude`, `.opencode`, `.pi`, `.mcp.json`, `opencode.json` and the like is asked for, and
  one that reaches them through a link or a junction is asked for or refused. Before, a file written to `.git/hooks` ran
  at your next commit without a word.
- **A driven thread is never in the shared chat (MIM-114, decisions 0027 and 0065).** Until now, with agent chats
  allowed and yours shared, a thread driven from Mimamori also sent its prompts and replies to the team's live view,
  shared or not. Now nothing of it leaves that way, and a terminal that resumes its session shares only what is said
  after. The server drops it from older versions too.
- **Driving Grok Build (MIM-114, decision 0108).** With driving on, a thread can run your own `grok`, in Ask each time,
  Accept edits, Plan or Accept everything. What leaves the machine: a driven thread's content, as for the other agents,
  and in the list of what the machine drives, whether Grok is installed, its version, whether it is signed in and at most
  20 model names. Usage is as for a Grok
  terminal session: the driver reads none, but where the Claude Code plugin is installed and the team's Usage is on, its
  hooks send a driven session's model and token counts, under Grok's own session id. How it behaves: one `grok agent stdio` process per turn, given a hook of
  `mima`'s that makes it ask before each call, for that process only, checked with a prompt that never reaches the model
  before yours is sent. That check line stays in Grok's prompt history for the folder. `--always-approve` is never
  passed and nothing is written in your Grok settings. Web fetch runs in Accept everything only, and questions and slash
  commands are refused. Grok ends what a hook started when the hook returns, so `mima serve` sends the queued events
  itself about a minute after a Grok turn.
- **Driving OpenCode (MIM-114, decision 0107).** With driving on, a thread can run your own `opencode`, in Ask each
  time, Accept edits, Plan or Accept everything. What leaves the machine: a driven thread's content, as for the other
  agents, and in the list of what the machine drives, whether OpenCode is installed, its version, whether it is signed
  in and at most 20 model names. No usage. How it behaves: one `opencode acp` process per turn, with permissions given to
  that process only, checked before your message is sent. Nothing is written in your OpenCode settings. The project's
  `opencode.json` and `.opencode/` are left out. Subagents, questions and slash commands are refused.
- **Starting a thread from a GitHub issue (MIM-111, decision 0103).** With driving on, New thread can list and search
  the open issues of a linked project and fill your message with the one you pick. What leaves the machine, only when you
  ask: at most 30 numbers, titles, label names and dates, then the picked issue's number, title, address and text (10,000
  characters at most), all masked, else one code. How it behaves: `mima` runs your own `gh issue list` and
  `gh issue view` for the repository of the linked folder, three reads at a time, removes hidden comments and invisible
  characters, never lists a pull request, writes nothing on GitHub and keeps nothing.
- **Merging a thread's pull request (MIM-112, decision 0102).** Only when you order it, for a thread of yours. What
  leaves the machine: with what was already said of an open pull request, its head commit, whether it is a draft or
  queued, whether a merge queue holds its branch and the merge methods the repository allows; after an order, how it
  went and, if GitHub refused, what it said, masked, 1,000 characters at most. How it behaves: `mima` reads the state
  again, then runs your own `gh pr merge` with `--match-head-commit`, or adds the pull request to the merge queue. It
  never passes `--admin` or `--auto`, deletes no branch, and turns auto-merge off again if GitHub turned it on. It
  refuses a moved head, a draft, a conflict, another target branch, an order more than 3 minutes old, and while a turn
  or a ship runs.
- **OpenCode in the live view (MIM-114, decision 0106).** `mima install` and `mima setup` find OpenCode and add one
  plugin, `plugins/mimamori.js` in its global config folder; `mima uninstall` removes that file only, and a file of
  that name `mima` did not write is left alone. Restart OpenCode once. What leaves the machine: the same events as for
  the other tools, with the tool `opencode`, and after `mima setup`'s yes, that OpenCode was found. No usage and no
  shared chat. How it behaves: the plugin reads no prompt, reply, title, command or tool input; it starts `mima hook`
  in the background and never waits for it.
- **Continuing a terminal session (MIM-110, decision 0099).** With driving on, you can continue one of your own Claude
  Code sessions from Mimamori, in a copy. What leaves the machine, only once you ask: one code, or the id of the linked
  project the session ran in; then your last message and the agent's last text reply, masked, with their times and the
  reply's model id; then what is new, as for any thread. Never an earlier message, tool call or result, never a path.
  How it behaves: `mima` reads the session's transcript under your Claude configuration folder, starts only in a linked
  folder, one inside it or a worktree of it, runs the first turn with `--resume <session> --fork-session` so your
  session is never written to, and works in that folder with no new worktree. Shared chats and usage read nothing of the
  copy from before the moment it was made.
- **Continuing a teammate's thread (MIM-109, decision 0098).** A teammate who reads a shared thread can go on from its
  branch on their own machine, and on a "Team can unblock" thread can ask yours to commit and push it. What leaves the
  machine: after each turn and look of a thread in its own worktree, the short hash pushed and whether work is left
  (what a ship already said, now without one too); after a fetch, one code (done, not linked, no remote, branch gone,
  fetch failed), never what `git` said; after a teammate's push, the same steps and failure as a ship. How it behaves: a
  fetch brings the branch into `refs/mimamori/from/`, where the new worktree starts, and updates the remote-tracking
  branch of its base, never touching your branches or checkout. A teammate's push commits everything in the worktree
  with Mimamori's message and pushes that branch: never forced, never onto the base, no pull request, never during a
  turn.

## 0.1.29 (2026-12-23)

- **The folder you used last (MIM-118, decision 0095).** With driving on, when Mimamori asks while you have its page
  open, the list of your Git folders marks one as used last, so the first job starts on it. What leaves the machine:
  that one mark, never a time or an order. How it behaves: `mima` reads the modification times of each repository's
  `.git/logs/HEAD` and `.git/HEAD`, as files, inside the folders it already reads and through no link.
- **One command sets a machine up (MIM-107, decisions 0091 and 0092).** The command of your Welcome page carries a code,
  good once, for about 15 minutes, for you and your team, and the install script hands it to `mima setup`. What leaves
  the machine: before you answer, that code and the step `mima` is at, nothing else, not even the machine's name or
  system. Mimamori answers with the team and the account the question names. After a yes, the machine's short hostname
  and its OS, as `mima login` sends them, then the step, the coding tools found, and which step failed (saving the link,
  the hooks or driving), never a message or a path. After a no, only the code and the step. How it behaves: one question,
  asked in the terminal itself, with three answers. The first links the machine, adds the hooks and turns driving on, as
  `mima serve enable` does; the second leaves driving off; the third does nothing. No answer, Ctrl+C or a closed
  terminal is a no, and keys typed before the question shows are dropped. With no terminal to answer in,
  the browser approves as before and driving stays off. Run again on a linked machine, it asks nothing and changes
  nothing that works. `mima login`, `mima install` and `mima serve enable` work as before.
- **Staging and local are named (MIM-129).** Nothing new leaves the machine. How it behaves: when `mima setup` talks to a
  Mimamori that is not production, its question says which one, "Mimamori Staging" or "Mimamori Local".
- **A new thread's changes (MIM-130).** Nothing new leaves the machine. How it behaves: when you look at a thread's
  changes while it begins, `mima` compares once it knows where the thread starts, instead of saying Git did not answer.

## 0.1.28 (2026-12-20)

- **A driven thread's changes (MIM-76, decision 0088).** What leaves the machine: after each turn of a thread you drive,
  and when you open its changes in Mimamori, the branch it works on, its base, the repository's default branch, and each
  changed file with its path, its counts and its diff. At most 300 files, 64 KB a file and 512 KB in all; secrets `mima`
  recognizes are masked, and a `.env` file is named without its content. A thread in its own worktree is compared with
  the branch it started from. A thread in your project folder is compared with the folder as it was when the thread
  started, so your own edits since then are in it. Agents you start yourself send none of this. How it behaves: that
  first state is kept in your repository as a Git tree under `refs/mimamori/`, which `mima` never pushes; your index and
  files are untouched. Once a thread is archived, deleted or 90 days without a turn, `mima serve` removes its worktree,
  with the files Git ignores there. A worktree with uncommitted changes, or commits that are neither on a remote nor on
  the base, stays. The branch always stays, and a new message makes the worktree again.
- **Commit, push and pull request from a thread (MIM-76, decision 0088).** Only when you order it, and only for a thread
  in its own worktree. What leaves the machine: to your own Git remote, the commit and the thread's branch, then the pull
  request, with your `git` and `gh` sign-ins, which `mima` never reads or sends. To Mimamori: whether the remote is on
  GitHub, the step it is at, the short hashes, your order, the pull request (number, title, address, state, checks, base,
  conflict), and, when a step fails, the last lines `git` or `gh` said, masked. How it behaves: `git add -A` then a
  commit, with the repository's own hooks; a push to the thread's branch, never forced and never to another branch. A
  step may take five minutes. After each turn, `gh pr view` reads the state of the branch's pull request, whoever opened
  it. A worktree whose pull request was merged is removed like one that is pushed.

## 0.1.27 (never published: these changes ship in 0.1.28)

- **The machine confirms each command of a driven thread (MIM-84, decision 0086).** What leaves the machine: for each
  start, message, stop, answer or mode it takes, the thread's id and the command's, both made by Mimamori. How it
  behaves: a command lost on the way is sent again when `mima serve` reconnects within 15 seconds, and one that comes
  twice runs once. `~/.mimamori/threads/<id>.json` keeps the ids of the last messages and stops taken. A message sent
  right after a stop, while the stopped turn still ends, now runs instead of being dropped.

- **A Pi thread says what is being written (MIM-101, decision 0087).** What leaves the machine: while a step of a Pi
  thread you started from Mimamori is being written, what it is (reading its context, a thought, a reply, a call of
  which tool and on which file) and how many characters it has so far, every 2 seconds at most. Never the words before
  they are written, and never the words of a thought. Mimamori shows it to you and keeps nothing of it.

## 0.1.26 (never published: these changes ship in 0.1.28)

- **Pi finds the repository's MCP tools (MIM-98).** Nothing new leaves the machine. How it behaves:
  `~/.mimamori/pi/claude-compat.ts` now tells Pi that MCP tools are called from a `codemode` script rather than listed
  among its tools, how to look up their arguments, and which servers the repository's `.mcp.json` brings. A project
  agent that uses MCP tools is told how to call them too.

## 0.1.25 (2026-12-19)

- **Codex threads (MIM-97, decision 0083).** What leaves the machine: for a thread you start with Codex, the same
  content as a Claude Code thread, masked and kept the same way: prompts, replies, tool calls with their input and
  output, what is asked and answered. Codex's reasoning is never sent, nor what changes in a `.env` file. The list of
  what the machine can drive now names Codex: its version, whether someone is signed in (never who, nor their plan)
  and its models. How it behaves: `mima serve` runs your own `codex app-server`, one per turn, in the thread's folder.
  Ask each time, Accept edits and Accept everything are Codex's approval policy and sandbox (read-only, the project,
  or none); what Codex asks about beyond its sandbox waits for your answer in Mimamori.

## 0.1.24 (2026-12-18)

- **Pi keeps a to-do list (MIM-99).** Nothing new leaves the machine: the list is a tool call of the driven thread,
  sent like any other. How it behaves: `~/.mimamori/pi/claude-compat.ts` adds a `TodoWrite` tool shaped like Claude
  Code's, which Mimamori shows live as the turn's steps. It changes nothing in the project, so it never waits for an
  approval, whatever the mode.

## 0.1.23 (2026-12-18)

- **Pi connects the repository's MCP servers (decision 0082).** Nothing new leaves the machine through mima. How it
  behaves: `~/.mimamori/pi/claude-compat.ts` registers the servers of the repository's `.mcp.json` (Claude Code's
  project MCP file) for each Pi turn, so a thread finds them in its fresh worktree. A server of the same name in Pi's
  own `mcp.json` wins; an OAuth server needs one `pi mcp login` on the machine.

## 0.1.22 (2026-12-18)

- **Pi uses the repository's `.claude/` setup (decision 0081).** Nothing new leaves the machine. How it behaves: a
  second extension of mima's, `~/.mimamori/pi/claude-compat.ts`, loads first in each Pi turn. It offers
  `.claude/skills/` as Pi skills, runs the project's `PreToolUse` and `SessionStart` command hooks as Claude Code does
  (a deny blocks the call, an ask asks you), adds a `subagent` tool that runs `.claude/agents/` in a fresh `pi`
  process with only the tools they list, and an `ask_user` tool that asks you a question.

## 0.1.21 (2026-12-18)

- **Pi threads (decision 0080).** What leaves the machine: for a thread you start with Pi, the same content as a Claude
  Code thread, masked and kept the same way: prompts, replies, tool calls with their input and output, what is asked
  and your answers; never Pi's thinking. How it behaves: `mima serve` runs your own `pi --mode rpc`, one process per
  turn, on the thread's id as Pi's session, with an extension of mima's, `~/.mimamori/pi/mimamori.ts`, written before
  each turn. Pi asks before nothing by itself: the extension holds each call until mima answers. Reads go ahead; edits in
  the project go ahead in Accept edits; everything goes ahead in Accept everything; the rest waits for you, once.
  Another extension's dialog comes to you as a question.
- **What the machine can drive** now includes Pi: whether it is installed, its version, and its models as
  `provider/id` (20 at most, the default first, then those served on your machine or network). mima starts
  `pi --mode rpc --no-session` in `~/.mimamori/agents` to ask, with no prompt, and reads no Pi config or key.

## 0.1.20 (2026-12-17)

- **Antigravity threads (MIM-77, decision 0078).** What leaves the machine: for a thread you start with Antigravity, the
  same content as a Claude Code thread, masked and kept the same way: prompts, replies, tool calls with their input and
  output, what it asks you and your answers, and its plans. How it behaves: `mima serve` runs your own `agy acp`, one
  process per turn, signed in as you, and never reads a Google credential. It drives agy in Accept edits (files in the
  project and the temporary folder change unasked; commands wait for you) and Plan, never in its Auto mode. Only your
  answer lets what it asks go ahead, once. `agy` starts with `MIMAMORI_THREAD`, and the hook reports that id as the session.
- **What the machine can drive (MIM-77, decision 0079).** What leaves a driving machine: for Claude Code and
  Antigravity, whether it is installed, its version, whether someone is signed in (Antigravity only) and its models (20
  at most). Never the account, its plan or a path. How it behaves: `mima serve` asks them on each connection and when
  you open New thread, once a minute at most; it opens an `agy acp` session in `~/.mimamori/agents` and closes it with no
  prompt. The hook does none of this.

## 0.1.19 (2026-12-17)

- **A project's logo (MIM-87, decision 0077).** What leaves a driving machine: for each folder linked to a project, at
  most one small image, so the project's icon in Mimamori is its own logo. Only a file named `favicon.svg`, `icon.svg`,
  `logo.svg`, `apple-touch-icon.png`, `icon.png`, `logo.png`, `favicon.png` or `favicon.ico`, in the repository's root,
  `public`, `static`, `assets`, `app`, `src/app`, `src/assets` or `apps/*/public`, with its place in the repository;
  64 KB at most, close to square, an SVG, PNG or ICO by its content. How it behaves: `mima serve` reads it when
  Mimamori asks, once a day at most, and sends the file only when it changed. No other file is opened, no link is
  followed, and the hook does none of this. The team owner turns it off with "Project logos" in Settings; choosing
  another icon stops it for one project.
- **Questions, plans, lasting approvals and modes in driven threads (MIM-75, decision 0076).** What leaves the machine:
  when Claude Code asks you something, the thread gets its questions and their options, then your answers; when it hands over a
  plan, the plan (up to 16,000 characters). Masked and kept like the rest of the thread. An approval also says which
  commands "Don't ask again" would cover. How it behaves: questions and plans wait for you in the thread, where they were
  declined before. "Don't ask again" keeps Claude Code's own rule for that command in `~/.mimamori/permissions/`, one file
  per linked folder, given to each later turn there with `--settings`; your deny and ask rules still win. A thread can also
  run in "Ask each time" and "Accept edits", and its mode can change while a turn runs: every turn now starts with
  `--allow-dangerously-skip-permissions` (not as root), which allows that change and turns nothing on by itself. Should Claude Code refuse a
  stricter mode, the turn stops and says why.

## 0.1.18 (2026-12-17)

- **Approvals in driven threads (MIM-93, decision 0075).** What leaves the machine: when Claude Code asks for your
  go-ahead on a tool call, the thread gets the tool's name, the command or the tool's input (up to 16,000 characters)
  and the reason given, then your answer; masked and kept like the rest of the thread. How it behaves: the request waits
  for your Approve or Deny in the thread, with no timeout, where it was refused at once before. Every turn now runs with
  `--input-format stream-json --permission-prompt-tool stdio`. Claude Code's own questions are declined, and it writes
  them in its reply.
- **`mima serve` follows an update (MIM-91, decision 0074).** Nothing new leaves the machine. How it behaves: the
  service looks at its own binary, and once an update replaced it and no turn runs or waits, it ends and starts again
  on the new version, through systemd, launchd or the Task Scheduler (there with a short `mima serve resume`). Turning
  driving off still starts nothing again. A service started by 0.1.16 or 0.1.17 needs `mima serve enable` once.

## 0.1.17 (2026-12-17)

- **Images in driven threads (MIM-90, decision 0073).** Nothing new leaves the machine but the ids and types of the
  images a prompt came with. How it behaves: a prompt may carry up to five images (PNG, JPEG, WebP, GIF; 5 MB each),
  with or without text. `mima serve` downloads them from Mimamori with the runner token, follows no redirect, keeps
  them in memory only, and gives them to Claude Code with `--input-format stream-json`, still one process per turn. A
  turn without images runs as before. Stop cancels a download; one that fails ends the turn failed with the reason.
  Mimamori refuses an image for an older `mima`.

## 0.1.16 (2026-12-16)

- **Driven threads (MIM-79, decisions 0065 and 0072).** What now leaves a driving machine: the content of a thread
  started from Mimamori, and only of it: its prompts, Claude Code's replies, its tool calls with their input (as JSON,
  cut at 4,000 characters) and output (cut at 16,000), and how each turn ended. `mima` masks the secrets it recognizes
  first (private keys; AWS, GitHub, Anthropic, OpenAI, Stripe, Slack, Google, Mimamori tokens; JWTs; values named like
  a secret, token, key or password; every value of a `.env*` file read), best effort. Thinking and system lines,
  which carry hook output, never leave. How it behaves: `mima serve` runs the member's own `claude` CLI on their own
  sign-in, one `claude --print --output-format stream-json` process per turn, the thread id as its session id, in a
  folder linked on this machine only, or in a new worktree under `~/.mimamori/worktrees/<first 8>` on the branch
  `mimamori/<first 8>`. A message sent during a turn waits for it; Stop kills the turn's process tree. Each entry is
  numbered and journaled in `~/.mimamori/threads/` (mode 0600) until the room acks it, and sent again after a
  reconnect. A turn running when the daemon stopped ends failed at its next start; driving turned off stops every turn.
  Agents not driven send exactly what they did.
- **`mima serve` (MIM-73, decisions 0066 and 0070).** `mima serve enable` turns driving on for this machine: it gets a
  runner token (`mimr_`), kept in `credentials.json`, and installs a user-level background service (systemd user unit,
  LaunchAgent, or a Task Scheduler logon task) that keeps one outbound WebSocket to Mimamori, reconnecting with backoff.
  On it, the daemon sends only a hello (its `mima` version and OS) and pings; no command travels yet. `mima serve
  disable` removes the service and the token; a token turned off on the Machines page makes the daemon delete it and
  stop. Nothing changes for a machine that does not enable it: the hook, `mima install` and the updates never touch it.
  `mima status` says whether driving is on. First dependency: `github.com/coder/websocket`.

## 0.1.15 (2026-12-15)

- **Updates within minutes (MIM-68, decision 0064).** Mimamori's answer to each batch names the latest release
  (`agent.latestVersion`); a `mima` behind it updates on that send instead of waiting for its daily check, then tries
  no more than every 10 minutes while still behind. Without it (an older server, or GitHub out of reach) the daily
  check stays. Below the team's minimum, a check that finds the release not yet published waits 10 minutes too instead
  of asking again on every send. Nothing new leaves the machine. `mima status` says when this `mima` is behind the
  latest release.

## 0.1.14 (2026-12-15)

- **Subagents (MIM-66, decision 0062).** Events fired inside a subagent carry `subagent`: the tool's own run id and the
  subagent's type, a built-in name (Explore, Plan, general-purpose, worker, explorer…) or `custom`, never the name a
  member gave their own subagent. A new `subagent-start` event marks a run starting. Hooks added: `SubagentStart` and
  `StopFailure` for Claude Code, `SubagentStart` for Codex, `subagentStart` for Cursor. While the team's Usage is on, a
  reply made inside a subagent says so (`subagent: true`); while the chat is shared, a subagent's tool names are sent
  marked with its run, never its prompt, reply or tool input.
- **Background work on a stop (MIM-66).** A Claude Code stop says how many background tasks still run (`background`,
  a count only), so the row stays Working until they report back.
- **Real waits (MIM-66).** Claude Code's sign-in link prompts (`elicitation_url_dialog`) and API errors such as a usage
  limit (`StopFailure`) are reported as Waiting.
- **Google Antigravity (MIM-67, decision 0063).** `mima install` adds a `mimamori` hook to Antigravity's global hooks
  file (`~/.gemini/config/hooks.json`), used by its app, its CLI (`agy`) and its editor, beside the person's other
  hooks, after a backup; `mima uninstall` takes only it out. Sessions report as tool `antigravity`: Working, Probably
  waiting (a tool started and not ended: Antigravity has no wait hook), Your turn; they end on the idle timeout. The
  prompt every Antigravity hook carries never reaches an event. The hook prints `{}`. While Usage is on, each model
  step's model and token counts are read from the conversation's transcript (never its text); while the chat is
  shared, the prompt as typed and tool names come from the hooks and the replies from the transcript.
- Gemini CLI is no longer found by `~/.gemini` alone, which Antigravity also uses: by its command, its `settings.json`
  or its sessions' folder.

## 0.1.13 (2026-12-15)

- **Gemini CLI (MIM-65, decision 0061).** `mima install` adds Mimamori's hooks to Gemini CLI's user settings
  (`~/.gemini/settings.json`), beside the person's own settings and hooks, after a backup; `mima uninstall` takes only
  those out. Gemini sessions report as tool `gemini`: Working, Waiting on a tool permission, Your turn, Ended. The hook
  prints `{}`. While the team's Usage is on, each reply's model and token counts are read from the session's own file
  (never its text); while the chat is shared, the prompt, tool names and final reply come from the hooks, as for Codex.

## 0.1.12 (2026-12-15)

- **Updates through Mimamori (MIM-59, decision 0060).** When GitHub's releases cannot be reached, as in a Claude project
  thread, mima updates itself from Mimamori's copy at `<api>/api/releases`, with the same signature check. In a Claude
  Code cloud session it looks for a release every hour, so a new thread runs the latest mima without re-saving the
  environment's setup script.

## 0.1.11 (2026-12-15)

- **Prompts a project thread gets through its coordinator (MIM-62, decision 0059).** When the person's words reach a
  Claude project thread relayed by the project's coordinator, the prompt is only those words (each `<cited
  author="user">`), never the relay's ids or other cited messages. A relay without them gives no prompt.
- **How a project thread's prompt arrived (MIM-62, decision 0059).** That prompt also says how it arrived (`via`:
  `thread`, `coordinator` or `spawn`) and, when relayed, carries the coordinator's own note to the thread (`note`), so
  the app can fold that context under the person's words.

## 0.1.10 (2026-12-15)

- **Project threads' prompts and replies (MIM-60, decision 0057).** In a Claude project thread, while the chat is shared,
  the prompt is the person's message found in the event that starts the turn (its `<message trigger="true"
  from="human">`, nothing else of that event), and each text the thread sends its person with
  `mcp__hearthbot__post_message` is a reply. That tool's `text` is the only tool input mima reads.

## 0.1.9 (2026-12-15)

- **Chat from Claude Code cloud sessions (MIM-58, decision 0056).** A Claude Code session where `CLAUDE_CODE_REMOTE` is
  set (claude.ai cloud sessions, Claude project threads) keeps no transcript on disk. While the chat is shared, its
  prompts, tool names and each turn's last reply now come from its hooks, like Codex's, kept in
  `~/.mimamori/chat/<id>.claude-code.jsonl` (mode 0600) until sent; that log goes with its note. Nothing else of the
  hooks' input is written. On a computer, the transcript is read as before.

## 0.1.8 (2026-12-14)

- **Codex CLI (MIM-32, decision 0054).** `mima install` adds Mimamori's hooks to `$CODEX_HOME/hooks.json`
  (default `~/.codex`), beside the person's own and after a backup; `mima uninstall` takes only them out. Codex runs
  them once trusted in `/hooks`. A Codex session reports as tool `codex`: Working, Waiting on a permission request,
  Your turn after Stop or an interrupt (Esc), Ended. The hook prints nothing for Codex.
- While the team's Usage is on, each Codex model request's model and token counts (PostModelRequest) are held and
  sent like the editor's turns. Input is the part not read from the cache.
- While the chat is shared, a Codex session's prompts, tool names and each turn's last reply come from its hooks,
  kept in `~/.mimamori/chat/<id>.codex.jsonl` (mode 0600) until sent; that log goes with its note.

## 0.1.7 (2026-12-14)

- **Agents named after their git repository (MIM-53, decision 0052).** An event's `project` is now the name of the
  git repository the agent works in: the last part of its `origin` remote URL without `.git`, else the repository
  folder's name. A clone in `mimamori-2`, a worktree or a session started in `apps/app` all show as `mimamori`.
  Outside a repository, or in a repository rooted at the home folder, it is the folder's name, as before. `mima`
  reads `.git` itself (no `git` process, no network); the URL, its host and owner, and every path stay on the machine.
- **Plugins follow the binary (MIM-52).** The first `mima flush` of a new version brings the plugins already installed
  (Claude Code, Cursor, the Grok Build editor extension) up to date with it, without asking, and copies itself to
  `~/.mimamori/bin` when that binary differs. It never adds a plugin to a tool that does not have one. Once per
  version, retried an hour after a failure; development builds never do it. Running sessions load the new plugin at
  their next start or window reload.

## 0.1.6 (2026-12-14)

- **Self-update (MIM-51, decision 0051).** `mima flush` looks for a new release once a day and installs it after
  checking the release's signed checksums. The previous binary stays as `mima.bak` and comes back if the new one does
  not start. When the server says this version is below the team's minimum, the update happens at once. `mima update`
  does it on demand; `MIMA_NO_AUTO_UPDATE=1` turns the automatic one off. `mima status` prints a `Version:` line.
- Each event batch carries mima's version (`version`), shown on the Machines page.

## 0.1.5 (never published: these changes ship in 0.1.6)

- **Folder scope (MIM-38, decision 0050).** `mima scope add|remove|list` declares the folders whose agents send. The
  hook drops every event, chat and usage note of an agent working outside them, before anything is queued. Only the
  count of folders leaves the machine, in each batch (`folders`). Under the team's "Only declared folders", a machine
  with none sends nothing and asks the server for the team's choice every 10 minutes at most. `mima status` prints a
  `Folders:` line, and `mima login` says to run `mima scope add` when the team requires it.

## 0.1.4 (2026-12-14)

- **Grok Build editor usage (MIM-49, decision 0047).** While the team's owner has Usage on, the editor's `stop` hook
  keeps the turn's model id, four token counts and the editor's own price when it gives one, in a small pending file
  that `mima flush` sends. Nothing else from the payload; `afterAgentResponse` (the reply's text) is still ignored.
- **grok terminal usage (MIM-46, decision 0046).** While the team's owner has Usage on, `mima flush` also sends, for
  each ended turn of a `grok` session and each model it used, the model id, the four token counts, the number of model
  calls and grok's own price, read only from the session's `usage.json` (under `GROK_HOME` or `~/.grok`). Only turns
  ended after `mima` learned that Usage is on, each once. Never the conversation (`updates.jsonl`).

## 0.1.3 (2026-12-14)

- **Data scope (MIM-37, decision 0042).** `mima` reads the team's data scope from the server's reply to each event
  batch, caches it, and shows it in `mima status`. It sends nothing outside the scope the team's owner set.

- **Usage (MIM-40, decision 0042).** While the team's owner has Usage on, `mima flush` sends, for each Claude Code
  reply, the model id and four token counts (input, output, cache read, cache creation) to `POST /api/usage`, read
  from the session's transcript and its subagents' transcripts. Only replies written after `mima` learned that Usage
  is on. No text, no tool input, no path. Usage off: nothing is read, the local notes are deleted.
- **1-hour cache writes (MIM-42).** Each reply's usage also carries how many of its cache writes went to the 1-hour
  cache (`cacheCreation1h`), which costs more than the 5-minute one, so the estimated cost on the Stats page is right
  for Claude subscribers. Still a token count.
