package serve

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/drive"
	"github.com/Zansuken/mimamori-agent/internal/gitfolders"
)

// The channel's Git folders messages (MIM-80, packages/protocol RunnerGitFolders and RunnerCommand): rule 5, tested
// against testdata/contract/runner and testdata/contract/runner-commands.

// GitFolders is the daemon's report of its Git folders, after each hello and on each `scan`.
type GitFolders struct {
	Type   string            `json:"type"`
	Report gitfolders.Report `json:"report"`
}

// NewGitFolders wraps a report for the channel.
func NewGitFolders(report gitfolders.Report) GitFolders {
	return GitFolders{Type: "git-folders", Report: report}
}

// Link is one of the machine's links: a project's id and the home-relative folder it is linked to.
type Link struct {
	Project string `json:"project"`
	Path    string `json:"path"`
}

// Command is a message from the room: `scan`, `agents-ask` (decision 0079), `links` with the machine's whole list,
// `logo` (decision 0077), or a driven thread's `thread-start`, `thread-send`, `thread-stop`, `thread-answer`,
// `thread-reply`, `thread-mode` or `thread-ack` (MIM-79, MIM-93, MIM-75), `thread-now` (MIM-151), `thread-rewind` or
// `thread-rewind-undo` (MIM-138), `thread-changes-ack`, `thread-look`,
// `thread-rest`, `thread-ship` or `thread-ship-ack` (MIM-76), `thread-fetch` or `thread-push` (MIM-109), or
// `session-find` (MIM-110), `issues-list` or `issue-read` (MIM-111), `skills-list` (MIM-139),
// `claude-notes-list` (MIM-254), or `pulls-list` (MIM-168).
type Command struct {
	Type string
	// Release is a release's: the latest mima, as x.y.z (decision 0124).
	Release string
	Links   []Link
	// Latest is a scan's: mark the folder used last (decision 0095).
	Latest bool
	// AgentsHelpers is an agents-ask's: this server takes `helpers: false` on an agent (MIM-218).
	AgentsHelpers bool
	// AgentsHelperNames is an agents-ask's: this server takes a `name` on a helper's start (MIM-220, decision 0126).
	AgentsHelperNames bool
	// AgentsModelVersions is an agents-ask's: this server takes a model's `resolved` (MIM-263, decision 0079).
	AgentsModelVersions bool
	// Unsure is a thread-changes-ack's: this server takes `unsure` in a report of changes (MIM-217).
	Unsure bool
	// Start is a thread-changes-ack's: this server takes the reason "no-start" in a report of changes (MIM-244).
	Start bool
	// Project is a logo's, an issue question's or a skills-list's: which linked project; or a thread-setup's. Hash is the SHA-256 of the copy the room holds,
	// empty for none.
	Project string
	Hash    string
	// Projects are a pulls-list's (decision 0138).
	Projects []string
	// Search is an issues-list's words or number, never logged; Number is the issue an issue-read asks.
	Search string
	Number int
	// Thread is a thread command's thread, and ID the command's own (decision 0086): confirmed once it is taken. Empty
	// from a server that does not wait for that, and on a thread-ack.
	Thread string
	ID     string
	// Agent, Path and Worktree are a thread-start's. An absent agent is Claude Code.
	Agent    string
	Path     string
	Worktree bool
	// Text is a thread-start's prompt or a thread-send's text; Model and Mode are theirs.
	Text  string
	Model string
	Mode  string
	// Level is how hard a thread-start's or a thread-send's turn thinks, "" for the agent's own (decision 0109).
	Level string
	// Rules are the team's, of a thread-start, a thread-send or a thread-rules (decision 0112); nil for none.
	Rules *drive.Rules
	// Now is a thread-send's: the message goes into the running turn (decision 0114). Waiting is a thread-now's: the
	// id of the message of the queue that goes in now.
	Now     bool
	Waiting string
	// To is a thread-rewind's prompt to go back to, or a thread-rewind-undo's rewind (decision 0116); Restore puts the
	// files back too.
	To      int
	Restore bool
	// Images are the prompt's or the text's, by reference; nil for none.
	Images []drive.Image
	// Files are its other files, the same way (decision 0119).
	Attached []drive.File
	// Approval, Approve and Always are a thread-answer's: which request, whether it may go ahead, and whether the commands
	// it covers may too from now on.
	Approval string
	Approve  bool
	Always   bool
	// Question and Answers are a thread-reply's: which questions, and an answer to each.
	Question string
	Answers  []drive.Reply
	// Seq is a thread-ack's, Rev a thread-changes-ack's or a thread-ship-ack's.
	Seq int
	Rev int
	// Switch is a thread-send's: the change of agent is a switch at a usage limit (MIM-246, decision 0115). Next is a
	// thread-limit-ack's: what the room does after the limit, "switch" or "wait", "" for nothing.
	Switch bool
	Next   string
	// Orders is an orders': the member keeps an order of agents on (MIM-246).
	Orders bool
	// Gone is a thread-rest's: the thread was deleted, not archived.
	Gone bool
	// Order is a thread-ship's.
	Order drive.ShipOrder
	// Merge is a thread-merge's, and At when its owner gave it.
	Merge drive.MergeOrder
	At    time.Time
	// From and Base are a thread-start's that continues another thread (decision 0098): the branch its worktree is made
	// from, and the one its changes are compared with. Empty on any other start.
	From string
	Base string
	// Branch is the branch a thread-fetch brings, or a thread-push expects; Message is a thread-push's commit message.
	Branch  string
	Message string
	// Session is the Claude Code session a session-find asks about, or a thread-start continues (decision 0099).
	Session string
	// Watch is a thread-watch's order, and Go the answer a thread-watch-go brings (decision 0110).
	Watch drive.WatchOrder
	Go    drive.WatchGo
	// Helper is a thread-start's that helps another thread, Ask the lead's ask that start or a thread-send answers, and
	// Helpers that a thread-send's or a thread-rewind's agent may ask for some; Answer and Wake are a thread-helper-answer's and a
	// thread-helper-go's (decision 0113).
	Helper  *drive.HelperOf
	Ask     string
	Helpers bool
	Answer  drive.HelperAnswer
	Wake    drive.HelperGo
	// Resume is a thread-resume's order, and ResumeGo the answer a thread-resume-go brings (decision 0115).
	Resume   drive.ResumeOrder
	ResumeGo drive.ResumeGo
	// Setup is what a thread-setup says Project's is, both empty for none, and Claim the question it answers. Run is a
	// thread-run's order, and RunAnswer a thread-run-answer's (decision 0123).
	Claim     string
	Setup     drive.CommandTexts
	Run       drive.RunOrder
	RunAnswer drive.RunAnswer
	// Noted is what a command that starts a turn says of its member's notes, and NoteOK the answer of a
	// thread-note-answer to Ask (decision 0132).
	Noted  drive.Noted
	NoteOK bool
}

// maxProjectID bounds a project's id, as the server does.
const maxProjectID = 64

// ErrUnknownCommand is a message of a type this mima does not know: a newer server's, ignored.
var ErrUnknownCommand = errors.New("unknown command")

// ParseCommand reads a message from the room as strictly as packages/protocol writes it.
func ParseCommand(text string) (Command, error) {
	var head struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal([]byte(text), &head); err != nil {
		return Command{}, err
	}
	switch head.Type {
	case "scan":
		var ask struct {
			Type string `json:"type"`
			// Latest asks the report to mark the folder used last (decision 0095).
			Latest gitfolders.Flag `json:"latest"`
		}
		if err := strict(text, &ask); err != nil {
			return Command{}, err
		}
		return Command{Type: head.Type, Latest: bool(ask.Latest)}, nil
	case "orders":
		// Whether the member keeps an order of agents on (MIM-246): a helper's report waits for the ack only then.
		var orders struct {
			Type string `json:"type"`
			On   *bool  `json:"on"`
		}
		if err := strict(text, &orders); err != nil {
			return Command{}, err
		}
		if orders.On == nil {
			return Command{}, errors.New("orders without on")
		}
		return Command{Type: head.Type, Orders: *orders.On}, nil
	case "agents-ask":
		var ask struct {
			Type string `json:"type"`
			// Helpers says the server takes `helpers: false` on an agent (MIM-218).
			Helpers gitfolders.Flag `json:"helpers"`
			// HelperNames says the server takes `name` on a helper's start (MIM-220).
			HelperNames gitfolders.Flag `json:"helperNames"`
			// ModelVersions says the server takes `resolved` on a model (MIM-263).
			ModelVersions gitfolders.Flag `json:"modelVersions"`
		}
		if err := strict(text, &ask); err != nil {
			return Command{}, err
		}
		return Command{Type: head.Type, AgentsHelpers: bool(ask.Helpers), AgentsHelperNames: bool(ask.HelperNames),
			AgentsModelVersions: bool(ask.ModelVersions)}, nil
	case "links":
		var links struct {
			Type  string `json:"type"`
			Links []Link `json:"links"`
		}
		if err := strict(text, &links); err != nil {
			return Command{}, err
		}
		if err := validLinks(links.Links); err != nil {
			return Command{}, err
		}
		return Command{Type: "links", Links: links.Links}, nil
	case "logo":
		return parseLogoAsk(text)
	case "session-find":
		return parseSessionFind(text)
	case "issues-list", "issue-read":
		return parseIssueAsk(head.Type, text)
	case "thread-start", "thread-send", "thread-stop", "thread-answer", "thread-reply", "thread-mode", "thread-ack",
		"thread-changes-ack", "thread-look", "thread-rest", "thread-rules", "thread-ship", "thread-ship-ack", "thread-merge", "thread-fetch", "thread-push",
		"thread-watch", "thread-watch-go", "thread-watch-ack", "thread-now", "thread-rewind", "thread-rewind-undo",
		"thread-resume", "thread-resume-go", "thread-limit-ack", "thread-unsent-send", "thread-unsent-remove":
		return parseThreadCommand(head.Type, text)
	case "thread-queue":
		return parseQueueCommand(text)
	case "thread-helper-answer":
		return parseHelperAnswer(text)
	case "thread-note-answer":
		return parseNoteAnswer(text)
	case "thread-helper-go":
		return parseHelperGo(text)
	case "thread-setup":
		return parseSetup(text)
	case "thread-run":
		return parseRun(text)
	case "thread-run-answer":
		return parseRunAnswer(text)
	case "thread-runs-ack":
		return parseRunsAck(text)
	case "skills-list":
		return parseSkillsCommand(text)
	case "claude-notes-list":
		return parseClaudeNotesCommand(text)
	case "pulls-list":
		return parsePullsCommand(text)
	case "release":
		return parseRelease(text)
	}
	return Command{}, ErrUnknownCommand
}

func strict(text string, v any) error {
	decoder := json.NewDecoder(bytes.NewReader([]byte(text)))
	decoder.DisallowUnknownFields()
	return decoder.Decode(v)
}

func validLinks(links []Link) error {
	if links == nil {
		return errors.New("no link list")
	}
	if len(links) > gitfolders.MaxFolders {
		return fmt.Errorf("%d links", len(links))
	}
	seen := make(map[string]bool, len(links))
	for _, link := range links {
		if link.Project == "" || len(link.Project) > maxProjectID {
			return errors.New("a link without a project")
		}
		if !gitfolders.ValidPath(link.Path) || seen[link.Path] {
			return errors.New("a link's path is not a home-relative folder, or is there twice")
		}
		seen[link.Path] = true
	}
	return nil
}

// The channel's driven thread messages (MIM-79, packages/protocol threads.ts): rule 5, tested against
// testdata/contract/runner and testdata/contract/runner-commands.

// ThreadEntry is a thread's entry `seq`, sent to the room, which acks it once stored.
type ThreadEntry struct {
	Type   string      `json:"type"`
	Thread string      `json:"thread"`
	Seq    int         `json:"seq"`
	Entry  drive.Entry `json:"entry"`
}

// NewThreadEntry wraps a journaled entry for the channel.
func NewThreadEntry(n drive.Numbered) ThreadEntry {
	return ThreadEntry{Type: "thread-entry", Thread: n.Thread, Seq: n.Seq, Entry: n.Entry}
}

// ThreadConfirm tells the room that a thread's command is taken (decision 0086).
type ThreadConfirm struct {
	Type    string `json:"type"`
	Thread  string `json:"thread"`
	Command string `json:"command"`
}

// NewThreadConfirm confirms a command by its id.
func NewThreadConfirm(command Command) ThreadConfirm {
	return ThreadConfirm{Type: "thread-confirm", Thread: command.Thread, Command: command.ID}
}

// ThreadFetched answers a thread-fetch (decision 0098): the branch is here, or why not, never what git said.
type ThreadFetched struct {
	Type    string `json:"type"`
	Thread  string `json:"thread"`
	Command string `json:"command"`
	Failure string `json:"failure,omitempty"`
}

// NewThreadFetched answers a fetch by its command's id; an empty failure says the branch is here.
func NewThreadFetched(thread, command, failure string) ThreadFetched {
	return ThreadFetched{Type: "thread-fetched", Thread: thread, Command: command, Failure: failure}
}

// SessionFound answers a session-find (decision 0099): the id of the project the session's folder is linked to, or
// why it can't be continued. Never a path.
type SessionFound struct {
	Type    string `json:"type"`
	Command string `json:"command"`
	Project string `json:"project,omitempty"`
	Failure string `json:"failure,omitempty"`
}

// NewSessionFound answers a session-find by its command's id, with one of the two.
func NewSessionFound(command, project, failure string) SessionFound {
	return SessionFound{Type: "session-found", Command: command, Project: project, Failure: failure}
}

func parseSessionFind(text string) (Command, error) {
	var ask struct {
		Type    string `json:"type"`
		Command string `json:"command"`
		Session string `json:"session"`
	}
	if err := strict(text, &ask); err != nil {
		return Command{}, err
	}
	if !drive.ValidID(ask.Command) || !drive.ValidID(ask.Session) {
		return Command{}, errors.New("not a command id or a session id")
	}
	return Command{Type: ask.Type, ID: ask.Command, Session: ask.Session}, nil
}

// ThreadProgress tells the room what a thread's running step is writing: how much, never the words (decision 0087).
type ThreadProgress struct {
	Type string `json:"type"`
	drive.Progress
}

// NewThreadProgress wraps a step's progress for the channel.
func NewThreadProgress(p drive.Progress) ThreadProgress {
	return ThreadProgress{Type: "thread-progress", Progress: p}
}

// ThreadChanges is a thread's changes, sent to the room, which acks their rev once stored (MIM-76, decision 0088).
type ThreadChanges struct {
	Type    string        `json:"type"`
	Thread  string        `json:"thread"`
	Rev     int           `json:"rev"`
	Changes drive.Changes `json:"changes"`
}

// NewThreadChanges wraps a report for the channel.
func NewThreadChanges(r drive.Report) ThreadChanges {
	return ThreadChanges{Type: "thread-changes", Thread: r.Thread, Rev: r.Rev, Changes: r.Changes}
}

// ThreadShipState is where a thread's ship stands, sent to the room, which acks its rev once stored (decision 0088).
type ThreadShipState struct {
	Type   string     `json:"type"`
	Thread string     `json:"thread"`
	Rev    int        `json:"rev"`
	Ship   drive.Ship `json:"ship"`
}

// NewThreadShipState wraps a ship's state for the channel.
func NewThreadShipState(r drive.ShipReport) ThreadShipState {
	return ThreadShipState{Type: "thread-ship-state", Thread: r.Thread, Rev: r.Rev, Ship: r.Ship}
}

// WatchClaim asks the room for a turn or a push of a watched thread (decision 0110).
type WatchClaim struct {
	Type   string `json:"type"`
	Thread string `json:"thread"`
	Watch  string `json:"watch"`
	Step   string `json:"step"`
	Event  string `json:"event,omitempty"`
}

// NewWatchClaim wraps a claim for the channel.
func NewWatchClaim(c drive.WatchClaim) WatchClaim {
	return WatchClaim{Type: "thread-watch-claim", Thread: c.Thread, Watch: c.Watch, Step: c.Step, Event: c.Event}
}

// WatchState says a watch is on, or why it stopped, and how many comments came: never a word of them. The room acks
// its rev once stored.
type WatchState struct {
	Type     string  `json:"type"`
	Thread   string  `json:"thread"`
	Watch    string  `json:"watch"`
	Rev      int     `json:"rev"`
	Stopped  *string `json:"stopped"`
	Comments int     `json:"comments"`
}

// NewWatchState wraps a watch's report for the channel.
func NewWatchState(r drive.WatchReport) WatchState {
	s := WatchState{Type: "thread-watch-state", Thread: r.Thread, Watch: r.Watch, Rev: r.Rev, Comments: r.Comments}
	if r.Stopped != "" {
		s.Stopped = &r.Stopped
	}
	return s
}

// ThreadLimit says a turn ended on its agent's usage limit, and when that resets, null when the agent didn't say
// (decision 0115): never the plan, which limit it was, how much is left or the agent's words. The room acks its rev.
type ThreadLimit struct {
	Type    string         `json:"type"`
	Thread  string         `json:"thread"`
	Rev     int            `json:"rev"`
	Turn    int            `json:"turn"`
	Resets  *string        `json:"resets"`
	Dropped *DroppedResume `json:"dropped,omitempty"`
}

// DroppedResume is an order mima dropped by itself.
type DroppedResume struct {
	Order string `json:"order"`
	Why   string `json:"why"`
}

// NewThreadLimit wraps a thread's limit for the channel.
func NewThreadLimit(r drive.LimitReport) ThreadLimit {
	l := ThreadLimit{Type: "thread-limit", Thread: r.Thread, Rev: r.Rev, Turn: r.Turn}
	if !r.Resets.IsZero() {
		at := r.Resets.UTC().Format("2006-01-02T15:04:05.000Z")
		l.Resets = &at
	}
	if r.Order != "" {
		l.Dropped = &DroppedResume{Order: r.Order, Why: r.Why}
	}
	return l
}

// ResumeClaim asks the room to start a resume that is due (decision 0115).
// SwitchDropped says a switch the room sent was dropped (MIM-246): packages/protocol RunnerThreadSwitchDropped.
type SwitchDropped struct {
	Type    string `json:"type"`
	Thread  string `json:"thread"`
	Command string `json:"command"`
}

func NewSwitchDropped(d drive.SwitchDrop) SwitchDropped {
	return SwitchDropped{Type: "thread-switch-dropped", Thread: d.Thread, Command: d.Command}
}

type ResumeClaim struct {
	Type   string `json:"type"`
	Thread string `json:"thread"`
	Order  string `json:"order"`
}

// NewResumeClaim wraps a claim for the channel.
func NewResumeClaim(c drive.ResumeClaim) ResumeClaim {
	return ResumeClaim{Type: "thread-resume-claim", Thread: c.Thread, Order: c.Order}
}

// validOrder checks a ship's order as packages/protocol ShipOrder does.
func validOrder(o drive.ShipOrder) error {
	switch {
	case strings.TrimSpace(o.Message) == "" || drive.Length(o.Message) > drive.MaxCommitMessage:
		return errors.New("a commit message empty or too long")
	case o.Title == "" || strings.ContainsAny(o.Title, "\r\n") || drive.Length(o.Title) > drive.MaxPullTitle:
		return errors.New("a title empty, too long or on two lines")
	case o.Into == "" || drive.Length(o.Into) > drive.MaxBranch:
		return errors.New("no branch to merge into")
	}
	return nil
}

var fullHash = regexp.MustCompile(`^[0-9a-f]{40,64}$`)

// validMerge checks a merge's order as packages/protocol MergeOrder does.
func validMerge(o drive.MergeOrder) error {
	switch {
	case o.Number < 1:
		return errors.New("no pull request")
	case !fullHash.MatchString(o.Head):
		return errors.New("not a full commit hash")
	case !drive.ValidBranch(o.Into):
		return errors.New("not a branch name")
	case o.Method != "merge" && o.Method != "squash" && o.Method != "rebase":
		return errors.New("unknown merge method")
	}
	return nil
}

func parseThreadCommand(kind, text string) (Command, error) {
	// Pointers tell a field left out from its zero value: zod requires each.
	var v struct {
		Type     string  `json:"type"`
		Thread   *string `json:"thread"`
		Command  *string `json:"command"`
		Path     *string `json:"path"`
		Worktree *bool   `json:"worktree"`
		Prompt   *string `json:"prompt"`
		Text     *string `json:"text"`
		Model    *string `json:"model"`
		Mode     *string `json:"mode"`
		Level    *string `json:"level"`
		Now      *bool   `json:"now"`
		Switch   *bool   `json:"switch"`
		Next     *string `json:"next"`
		To       *int    `json:"to"`
		Files    *string `json:"files"`
		Seq      *int    `json:"seq"`
		Rev      *int    `json:"rev"`
		Gone     *bool   `json:"gone"`
		Message  *string `json:"message"`
		Title    *string `json:"title"`
		Into     *string `json:"into"`
		Approval *string `json:"approval"`
		Approve  *bool   `json:"approve"`
		Always   *bool   `json:"always"`
		Question *string `json:"question"`
		Answers  *[]struct {
			Choices *[]int  `json:"choices"`
			Text    *string `json:"text"`
		} `json:"answers"`
		Images   *[]drive.Image `json:"images"`
		Attached *[]drive.File  `json:"attachedFiles"`
		Agent    *string        `json:"agent"`
		From     *string        `json:"from"`
		Base     *string        `json:"base"`
		Branch   *string        `json:"branch"`
		Resume   *string        `json:"resume"`
		At       *string        `json:"at"`
		Number   *int           `json:"number"`
		Head     *string        `json:"head"`
		Method   *string        `json:"method"`
		Watch    *string        `json:"watch"`
		On       *bool          `json:"on"`
		Until    *string        `json:"until"`
		Step     *string        `json:"step"`
		OK       *bool          `json:"ok"`
		Order    *string        `json:"order"`
		Rules    *sentRules     `json:"rules"`
		Helper   *struct {
			Lead   string `json:"lead"`
			Number int    `json:"number"`
			Ask    string `json:"ask"`
		} `json:"helper"`
		Ask     *string   `json:"ask"`
		Helpers *bool     `json:"helpers"`
		Unsure  *bool     `json:"unsure"`
		Start   *bool     `json:"start"`
		Notes   sentNotes `json:"notes"`
		Offers  *bool     `json:"offers"`
	}
	if err := strict(text, &v); err != nil {
		return Command{}, err
	}
	if v.Thread == nil || !drive.ValidID(*v.Thread) {
		return Command{}, errors.New("not a thread id")
	}
	cmd := Command{Type: kind, Thread: *v.Thread}
	if v.Command != nil {
		if kind == "thread-ack" || !drive.ValidID(*v.Command) {
			return Command{}, errors.New("not a command id")
		}
		cmd.ID = *v.Command
	}
	// Which fields each type carries, and nothing else.
	has := map[string]bool{"path": v.Path != nil, "worktree": v.Worktree != nil, "prompt": v.Prompt != nil,
		"text": v.Text != nil, "model": v.Model != nil, "mode": v.Mode != nil, "seq": v.Seq != nil,
		"rev": v.Rev != nil, "gone": v.Gone != nil,
		"message": v.Message != nil, "title": v.Title != nil, "into": v.Into != nil,
		"approval": v.Approval != nil, "approve": v.Approve != nil,
		"question": v.Question != nil, "answers": v.Answers != nil, "branch": v.Branch != nil,
		"to": v.To != nil, "files": v.Files != nil,
		"at": v.At != nil, "number": v.Number != nil, "head": v.Head != nil, "method": v.Method != nil,
		"watch": v.Watch != nil, "on": v.On != nil, "until": v.Until != nil, "step": v.Step != nil, "ok": v.OK != nil,
		"order": v.Order != nil}
	want := map[string][]string{
		"thread-start": {"path", "worktree", "prompt", "model", "mode"},
		"thread-send":  {"text", "model", "mode"},
		"thread-stop":  {},
		"thread-now":   {"message"},
		// What a restart left unsent (decision 0130): the id of the message, as thread-now's.
		"thread-unsent-send":   {"message"},
		"thread-unsent-remove": {"message"},
		"thread-answer":        {"approval", "approve"},
		"thread-reply":         {"question", "answers"},
		"thread-mode":          {"mode"},
		"thread-ack":           {"seq"},

		"thread-rewind":      {"to", "files", "text", "model", "mode"},
		"thread-rewind-undo": {"to"},

		"thread-changes-ack": {"rev"},
		"thread-look":        {},
		"thread-rest":        {"gone"},
		"thread-ship":        {"message", "title", "into"},
		"thread-ship-ack":    {"rev"},
		"thread-fetch":       {"path", "branch"},
		"thread-push":        {"branch", "message"},
		"thread-merge":       {"at", "number", "head", "into", "method"},
		"thread-watch":       {"watch", "on"},
		"thread-watch-go":    {"watch", "step", "ok"},
		"thread-watch-ack":   {"rev"},
		"thread-resume":      {"order", "on"},
		"thread-resume-go":   {"order", "ok"},
		"thread-limit-ack":   {"rev"},
		"thread-rules":       {},
	}[kind]
	// A watch turned on carries more than one turned off, and a turn allowed more than any other answer.
	if kind == "thread-watch" && v.On != nil && *v.On {
		want = append(want, "branch", "message", "until")
	}
	if kind == "thread-watch-go" && v.OK != nil && *v.OK && v.Step != nil && *v.Step == "turn" {
		want = append(want, "text", "model", "mode")
	}
	if kind == "thread-resume-go" && v.OK != nil && *v.OK {
		want = append(want, "text", "model", "mode")
	}
	// These bring a message of the member's, which runs a turn.
	brings := kind == "thread-start" || kind == "thread-send" || kind == "thread-rewind"
	if (v.Images != nil || v.Attached != nil) && !brings {
		return Command{}, errors.New("a field of another command")
	}
	if v.Level != nil {
		if !brings {
			return Command{}, errors.New("a field of another command")
		}
		if !drive.ValidLevel(*v.Level) {
			return Command{}, errors.New("not a thinking level")
		}
		cmd.Level = *v.Level
	}
	if v.Now != nil {
		if kind != "thread-send" || !*v.Now {
			return Command{}, errors.New("a field of another command")
		}
		cmd.Now = true
	}
	turn := (kind == "thread-watch-go" || kind == "thread-resume-go") && v.Text != nil
	if kind == "thread-rules" && v.Rules == nil {
		return Command{}, errors.New("no rules")
	}
	var rules *drive.Rules
	if v.Rules != nil {
		if !brings && kind != "thread-rules" && kind != "thread-now" && kind != "thread-unsent-send" && !turn {
			return Command{}, errors.New("a field of another command")
		}
		var err error
		if rules, err = v.Rules.read(); err != nil {
			return Command{}, err
		}
		if !turn {
			cmd.Rules = rules
		}
	}
	if v.Helpers != nil {
		// A start's: a new thread in a worktree of its own (MIM-238).
		leads := kind == "thread-start" && v.Worktree != nil && *v.Worktree && v.From == nil && v.Helper == nil
		if (kind != "thread-send" && kind != "thread-rewind" && !leads && !turn) || !*v.Helpers || v.Ask != nil {
			return Command{}, errors.New("helpers go with a turn that may have them, only")
		}
		cmd.Helpers = !turn
	}
	owners := brings || kind == "thread-unsent-send"
	if v.Notes != nil && !owners && !turn {
		return Command{}, errors.New("a field of another command")
	}
	if v.Offers != nil && (!owners || !*v.Offers || v.Notes == nil || v.Ask != nil || v.Helper != nil) {
		return Command{}, errors.New("a note is offered in a turn of the thread's owner that has the notes, only")
	}
	if !turn {
		cmd.Noted = drive.Noted{Notes: v.Notes, Offers: v.Offers != nil}
	}
	if v.Ask != nil {
		if kind != "thread-send" || !drive.ValidID(*v.Ask) || v.Now != nil {
			return Command{}, errors.New("an ask of another command, not an ask id, or a lead's message sent into a turn")
		}
		cmd.Ask = *v.Ask
	}
	if (v.Agent != nil && kind != "thread-send" || v.Resume != nil || v.Helper != nil) && kind != "thread-start" {
		return Command{}, errors.New("a field of another command")
	}
	if v.Switch != nil && (kind != "thread-send" || !*v.Switch || v.Agent == nil) {
		return Command{}, errors.New("a switch is a thread-send's, with its agent")
	}
	cmd.Switch = v.Switch != nil
	if v.Next != nil {
		if kind != "thread-limit-ack" || *v.Next != "switch" && *v.Next != "wait" {
			return Command{}, errors.New("a field of another command")
		}
		cmd.Next = *v.Next
	}
	if v.Always != nil && kind != "thread-answer" {
		return Command{}, errors.New("a field of another command")
	}
	if v.Unsure != nil && (kind != "thread-changes-ack" || !*v.Unsure) {
		return Command{}, errors.New("a field of another command")
	}
	cmd.Unsure = v.Unsure != nil
	if v.Start != nil && (kind != "thread-changes-ack" || !*v.Start) {
		return Command{}, errors.New("a field of another command")
	}
	cmd.Start = v.Start != nil
	if (v.From != nil && kind != "thread-start") || (v.Base != nil && kind != "thread-start" && kind != "thread-fetch") {
		return Command{}, errors.New("a field of another command")
	}
	for _, branch := range []*string{v.From, v.Base, v.Branch} {
		if branch != nil && !drive.ValidBranch(*branch) {
			return Command{}, errors.New("not a branch name")
		}
	}
	count := 0
	for _, field := range want {
		if !has[field] {
			return Command{}, fmt.Errorf("no %s", field)
		}
		count++
	}
	for _, present := range has {
		if present {
			count--
		}
	}
	if count != 0 {
		return Command{}, errors.New("a field of another command")
	}
	if v.To != nil {
		if cmd.ID == "" {
			return Command{}, errors.New("going back is done once: it needs its command id")
		}
		if *v.To < 0 || *v.To > drive.MaxEntries {
			return Command{}, errors.New("an entry out of bounds")
		}
		cmd.To = *v.To
	}
	switch kind {
	case "thread-rewind":
		if *v.Files != "keep" && *v.Files != "restore" {
			return Command{}, errors.New("the files are kept or put back")
		}
		cmd.Text, cmd.Restore = *v.Text, *v.Files == "restore"
	case "thread-rewind-undo":
		return cmd, nil
	case "thread-start":
		if !gitfolders.ValidPath(*v.Path) {
			return Command{}, errors.New("the path is not a home-relative folder")
		}
		cmd.Agent = drive.AgentClaude
		if v.Agent != nil {
			if !drive.ValidAgent(*v.Agent) {
				return Command{}, errors.New("unknown agent")
			}
			cmd.Agent = *v.Agent
		}
		cmd.Path, cmd.Worktree, cmd.Text = *v.Path, *v.Worktree, *v.Prompt
		if v.Resume != nil {
			if !drive.ValidID(*v.Resume) || *v.Worktree || v.Agent != nil {
				return Command{}, errors.New("a session is continued by Claude Code, in its own folder")
			}
			cmd.Session = *v.Resume
		}
		if v.From != nil {
			if !*v.Worktree {
				return Command{}, errors.New("a branch to start from, outside a worktree")
			}
			cmd.From = *v.From
		}
		if v.Base != nil {
			if v.From == nil {
				return Command{}, errors.New("a base without its branch")
			}
			cmd.Base = *v.Base
		}
		if h := v.Helper; h != nil {
			if !*v.Worktree || v.From != nil || !drive.ValidID(h.Lead) || !drive.ValidID(h.Ask) || h.Number < 1 || h.Number > drive.MaxHelpers {
				return Command{}, errors.New("a helper has a lead, a number, an ask and a worktree of its own")
			}
			cmd.Helper, cmd.Ask = &drive.HelperOf{Lead: h.Lead, Number: h.Number}, h.Ask
		}
	case "thread-send":
		cmd.Text = *v.Text
		// To another agent, between two turns and from its owner only (decision 0131).
		if v.Agent != nil {
			if !drive.ValidAgent(*v.Agent) || v.Now != nil || v.Ask != nil {
				return Command{}, errors.New("an unknown agent, or a change of agent sent into a turn or by a lead")
			}
			cmd.Agent = *v.Agent
		}
	case "thread-ack":
		if *v.Seq < 0 || *v.Seq > drive.MaxEntries {
			return Command{}, errors.New("seq out of bounds")
		}
		cmd.Seq = *v.Seq
		return cmd, nil
	case "thread-answer":
		if !drive.ValidApproval(*v.Approval) {
			return Command{}, errors.New("not an approval id")
		}
		if v.Always != nil && (!*v.Always || !*v.Approve) {
			return Command{}, errors.New("a refusal covers nothing else")
		}
		cmd.Approval, cmd.Approve, cmd.Always = *v.Approval, *v.Approve, v.Always != nil
		return cmd, nil
	case "thread-reply":
		if !drive.ValidApproval(*v.Question) {
			return Command{}, errors.New("not a question id")
		}
		if n := len(*v.Answers); n == 0 || n > drive.MaxQuestions {
			return Command{}, fmt.Errorf("%d answers", n)
		}
		cmd.Question = *v.Question
		for _, answer := range *v.Answers {
			if answer.Choices == nil || answer.Text == nil {
				return Command{}, errors.New("an answer without its choices or its text")
			}
			reply := drive.Reply{Choices: *answer.Choices, Text: *answer.Text}
			if !drive.ValidReply(reply) {
				return Command{}, errors.New("an answer out of bounds")
			}
			cmd.Answers = append(cmd.Answers, reply)
		}
		return cmd, nil
	case "thread-mode":
		if !drive.ValidMode(*v.Mode) {
			return Command{}, errors.New("unknown mode")
		}
		cmd.Mode = *v.Mode
		return cmd, nil
	case "thread-stop", "thread-look", "thread-rules":
		return cmd, nil
	case "thread-now", "thread-unsent-send", "thread-unsent-remove":
		if cmd.ID == "" || !drive.ValidID(*v.Message) {
			return Command{}, errors.New("a waiting message goes in once: it needs its command id and the message's")
		}
		cmd.Waiting = *v.Message
		return cmd, nil
	case "thread-watch":
		if !drive.ValidID(*v.Watch) {
			return Command{}, errors.New("not a watch id")
		}
		cmd.Watch = drive.WatchOrder{Watch: *v.Watch, On: *v.On}
		if !*v.On {
			return cmd, nil
		}
		if n := drive.Length(*v.Message); n == 0 || n > drive.MaxCommitMessage {
			return Command{}, errors.New("a commit message empty or too long")
		}
		until, err := time.Parse(time.RFC3339, *v.Until)
		if err != nil {
			return Command{}, errors.New("not a time")
		}
		cmd.Watch.Branch, cmd.Watch.Message, cmd.Watch.Until = *v.Branch, *v.Message, until
		return cmd, nil
	case "thread-watch-go":
		if !drive.ValidID(*v.Watch) || (*v.Step != "turn" && *v.Step != "push") {
			return Command{}, errors.New("not a watch id or a step")
		}
		cmd.Go = drive.WatchGo{Watch: *v.Watch, Step: *v.Step, OK: *v.OK}
		if v.Text == nil {
			return cmd, nil
		}
		if n := drive.Length(*v.Text); n == 0 || n > drive.MaxText || !drive.ValidModel(*v.Model) || !drive.ValidMode(*v.Mode) {
			return Command{}, errors.New("a turn's text, model or mode out of bounds")
		}
		cmd.Go.Text, cmd.Go.Model, cmd.Go.Mode, cmd.Go.Rules = *v.Text, *v.Model, *v.Mode, rules
		cmd.Go.Helpers, cmd.Go.Notes = v.Helpers != nil, v.Notes
		return cmd, nil
	case "thread-resume":
		if !drive.ValidID(*v.Order) {
			return Command{}, errors.New("not an order's id")
		}
		cmd.Resume = drive.ResumeOrder{Order: *v.Order, On: *v.On}
		return cmd, nil
	case "thread-resume-go":
		if !drive.ValidID(*v.Order) {
			return Command{}, errors.New("not an order's id")
		}
		cmd.ResumeGo = drive.ResumeGo{Order: *v.Order, OK: *v.OK}
		if v.Text == nil {
			return cmd, nil
		}
		if n := drive.Length(*v.Text); n == 0 || n > drive.MaxText || !drive.ValidModel(*v.Model) || !drive.ValidMode(*v.Mode) {
			return Command{}, errors.New("a turn's text, model or mode out of bounds")
		}
		cmd.ResumeGo.Text, cmd.ResumeGo.Model, cmd.ResumeGo.Mode, cmd.ResumeGo.Rules = *v.Text, *v.Model, *v.Mode, rules
		cmd.ResumeGo.Helpers, cmd.ResumeGo.Notes = v.Helpers != nil, v.Notes
		return cmd, nil
	case "thread-changes-ack", "thread-ship-ack", "thread-watch-ack", "thread-limit-ack":
		if *v.Rev < 1 {
			return Command{}, errors.New("rev out of bounds")
		}
		cmd.Rev = *v.Rev
		return cmd, nil
	case "thread-rest":
		cmd.Gone = *v.Gone
		return cmd, nil
	case "thread-ship":
		cmd.Order = drive.ShipOrder{Message: *v.Message, Title: *v.Title, Into: *v.Into}
		return cmd, validOrder(cmd.Order)
	case "thread-merge":
		if cmd.ID == "" {
			return Command{}, errors.New("a merge is taken once: it needs its command id")
		}
		at, err := time.Parse(time.RFC3339, *v.At)
		if err != nil {
			return Command{}, errors.New("not a time")
		}
		cmd.At, cmd.Merge = at, drive.MergeOrder{Number: *v.Number, Head: *v.Head, Into: *v.Into, Method: *v.Method}
		return cmd, validMerge(cmd.Merge)
	case "thread-fetch":
		if cmd.ID == "" {
			return Command{}, errors.New("a fetch is answered by its command id")
		}
		if !gitfolders.ValidPath(*v.Path) {
			return Command{}, errors.New("the path is not a home-relative folder")
		}
		cmd.Path, cmd.Branch = *v.Path, *v.Branch
		if v.Base != nil {
			cmd.Base = *v.Base
		}
		return cmd, nil
	case "thread-push":
		if strings.TrimSpace(*v.Message) == "" || drive.Length(*v.Message) > drive.MaxCommitMessage {
			return Command{}, errors.New("a commit message empty or too long")
		}
		cmd.Branch, cmd.Message = *v.Branch, *v.Message
		return cmd, nil
	}
	if v.Images != nil {
		if n := len(*v.Images); n == 0 || n > drive.MaxImages {
			return Command{}, fmt.Errorf("%d images", n)
		}
		for _, image := range *v.Images {
			if !drive.ValidImage(image) {
				return Command{}, errors.New("not an image reference")
			}
		}
		cmd.Images = *v.Images
	}
	if v.Attached != nil {
		if n := len(*v.Attached); n == 0 || n+len(cmd.Images) > drive.MaxAttachments {
			return Command{}, fmt.Errorf("%d files", n)
		}
		for _, file := range *v.Attached {
			if !drive.ValidFile(file) {
				return Command{}, errors.New("not a file reference")
			}
		}
		cmd.Attached = *v.Attached
	}
	if n := drive.Length(cmd.Text); (n == 0 && cmd.Images == nil && cmd.Attached == nil) || n > drive.MaxText {
		return Command{}, errors.New("empty or too long")
	}
	if !drive.ValidModel(*v.Model) || !drive.ValidMode(*v.Mode) {
		return Command{}, errors.New("unknown model or mode")
	}
	cmd.Model, cmd.Mode = *v.Model, *v.Mode
	return cmd, nil
}
