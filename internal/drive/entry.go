// Package drive is how `mima serve` drives Claude Code (MIM-79, decisions 0065, 0071 and 0072) and Antigravity (MIM-77,
// decision 0078): one `claude --print` or `agy acp` process per turn, run in the thread's folder on the member's own
// sign-in, whose stream is read into entries, masked, numbered and journaled in ~/.mimamori/threads until the room acks
// them.
//
// Neither `mima hook` nor `mima flush` imports this package (CLAUDE.md, rule 2). It never logs a prompt, a reply or a
// token: only thread ids and codes.
package drive

import (
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"time"
)

// The bounds of packages/protocol threads.ts, in UTF-16 units as zod counts them.
const (
	MaxText       = 100_000
	MaxSummary    = 300
	MaxInput      = 4_000
	MaxOutput     = 16_000
	MaxTurnError  = 1_000
	MaxRequest    = 16_000
	MaxReason     = 1_000
	MaxQuestions  = 4
	MaxOptions    = 10
	MaxQuestion   = 2_000
	MaxLabel      = 200
	MaxDescribed  = 1_000
	MaxAnswer     = 16_000
	MaxAlways     = 200
	MaxEntries    = 100_000
	MaxImages     = 5
	MaxImageBytes = 5 << 20
	maxModelID    = 100
	maxToolID     = 200
	maxToolName   = 100
	maxApprovalID = 200
	cutMarker     = "\n… (cut)"
	timeLayout    = "2006-01-02T15:04:05.000Z"
	notLinked     = "This project's folder is not linked on this machine"
	notHere       = "This thread is not on this machine any more"
	notInstalled  = "Claude Code is not installed on this machine"
	serveStopped  = "mima serve stopped during the turn"
	noResultError = "Claude Code ended without a result"
	noImage       = "Could not get an attachment from Mimamori"
	unknownAgent  = "This version of mima can't drive this thread's agent"
	// A continued session's transcript or folder, gone since the room asked, or a copy not made (decision 0099).
	noSession       = "This session's transcript is no longer on this machine"
	noSessionFolder = "The session's folder is no longer on this machine"
	noCopy          = "Claude Code could not copy the session"
)

// Entry kinds and turn statuses (packages/protocol ThreadEntry, TurnStatus).
const (
	KindPrompt = "prompt"
	KindText   = "text"
	// A plan handed over without a request to answer (MIM-77).
	KindPlan       = "plan"
	KindTool       = "tool"
	KindToolResult = "tool-result"
	KindTurn       = "turn"
	// A tool call waiting for the member's go-ahead, and what became of it (MIM-93).
	KindApproval = "approval"
	KindAnswer   = "approval-answer"
	// The agent's questions, and the member's answers (MIM-75).
	KindQuestion       = "question"
	KindQuestionAnswer = "question-answer"
	// Where a thread continued from a terminal session starts to be driven (decision 0099).
	KindContinued = "continued"
	// The thread went back to an earlier point, or undid it (decision 0116).
	KindRewind = "rewind"
	// The thread moved to another agent, with what that agent received (decision 0131).
	KindAgent = "agent"

	AnswerApproved  = "approved"
	AnswerDenied    = "denied"
	AnswerWithdrawn = "withdrawn"

	StatusDone    = "done"
	StatusFailed  = "failed"
	StatusStopped = "stopped"

	// What became of a worktree's files when the thread went back (a rewind's Files).
	FilesKept     = "kept"
	FilesRestored = "restored"
	// Whether the thread can go back to before a turn: its conversation only, or its worktree's files too (a turn's Back).
	BackTalk  = "talk"
	BackFiles = "files"
)

// Modes a turn may use (packages/protocol ThreadMode).
var (
	Modes = []string{"ask", "accept-edits", "plan", "accept-all"}
	// ImageTypes are the images a prompt may carry (packages/protocol ThreadImageType).
	ImageTypes = []string{"image/png", "image/jpeg", "image/webp", "image/gif"}
)

// Image is an image of a prompt, by reference (decision 0073): the daemon downloads it from Mimamori for its turn.
type Image struct {
	ID   string `json:"id"`
	Type string `json:"type"`
}

// ValidImage checks a reference: an id the server made, and a type Claude Code reads.
func ValidImage(image Image) bool { return ValidID(image.ID) && oneOf(image.Type, ImageTypes) }

// Question is one the agent asks (packages/protocol ThreadQuestion), and Option one of its choices.
type Question struct {
	Question string   `json:"question"`
	Multiple bool     `json:"multiple"`
	Options  []Option `json:"options"`
}

// Option is a choice of a Question.
type Option struct {
	Label       string `json:"label"`
	Description string `json:"description"`
}

// Reply is the member's answer to one question: the options picked, by place, their own words, or both.
type Reply struct {
	Choices []int
	Text    string
}

// ValidReply checks a reply's bounds; the question's own number of options is checked where it waits.
func ValidReply(reply Reply) bool {
	if len(reply.Choices) > MaxOptions || Length(reply.Text) > MaxAnswer {
		return false
	}
	for _, choice := range reply.Choices {
		if choice < 0 || choice >= MaxOptions {
			return false
		}
	}
	return len(reply.Choices) > 0 || reply.Text != ""
}

// Entry is one entry of a driven thread. Kind says which fields it carries; it marshals exactly as packages/protocol's
// ThreadEntry, fields in its order.
type Entry struct {
	Kind string
	// At is the ISO time, in milliseconds and UTC.
	At string
	// Text is a prompt's, a reply's or a plan's.
	Text string
	// Model is a prompt's model code, or the model id a reply reports.
	Model string
	// Mode, Images, Watch, From and Resume are a prompt's: Watch, that the watch of the pull request started the turn; From,
	// that its owner did not write it, FromHelper or FromLead (decision 0113); Resume, that it was sent at the plan's reset.
	Mode   string
	Images []Image
	// Attached is a prompt's other files, by reference (decision 0119).
	Attached []File
	Watch    bool
	From     string
	// Sent is SentDuring or SentUnsure on a prompt sent into a running turn (decision 0114), and Message that message's id.
	Sent    string
	Message string
	Resume  bool
	// ID names a tool call, and its result; or an approval, and its answer.
	ID string
	// Name is the tool a call, or an approval, is for.
	Name    string
	Summary string
	Input   string
	Output  string
	// Request, Cut and Reason are an approval's: what it asks for, whether that is only its start, and why it asks, or nil.
	Request string
	Cut     bool
	Reason  *string
	// Always is the start of the commands an approval may cover from now on, or "" when it covers only this one.
	Always string
	// Answer is an approval's answer.
	Answer string
	// Questions are a question's, and Answers what the member answered, one text each; none when it was withdrawn.
	Questions []Question
	Answers   []string
	// IsError is a tool result's `error`.
	IsError bool
	// Status and Error are a turn's: Error is nil unless it failed.
	Status string
	Error  *string
	// Back is a turn's: BackTalk or BackFiles, "" when the thread can't go back to before it (decision 0116).
	Back string
	// To, Files and Undo are a rewind's: the prompt it went back to, or the rewind it undoes, and what became of the files.
	// Its Error says why it could not.
	To    int
	Files string
	Undo  bool
	// Was and Agent are a change of agent's: from which, to which; Stricter says Mode is stricter than the thread's was,
	// and Hand is what the handover held, Text its whole text (decision 0131).
	Was      string
	Agent    string
	Stricter bool
	Hand     *HandParts
	// auto says Mimamori wrote the prompt, not its owner: a switch's or a resume's own words. For this machine only: it is
	// in no JSON.
	auto bool
}

// HandParts are the parts of a handover, each masked, as the thread shows them.
type HandParts struct {
	Request string `json:"request,omitempty"`
	Plan    string `json:"plan,omitempty"`
	Reply   string `json:"reply,omitempty"`
	Branch  string `json:"branch,omitempty"`
	Latest  string `json:"latest,omitempty"`
	// ByLead and LatestByLead: a helper's lead wrote the request, or the latest message.
	ByLead       bool `json:"byLead,omitempty"`
	LatestByLead bool `json:"latestByLead,omitempty"`
	// Images and Files were not passed on; Passed files were: how many, never which nor where. Helpers counts a lead's
	// open ones.
	Images  int `json:"images,omitempty"`
	Files   int `json:"files,omitempty"`
	Passed  int `json:"passed,omitempty"`
	Helpers int `json:"helpers,omitempty"`
}

// MarshalJSON writes the entry's own fields only.
func (e Entry) MarshalJSON() ([]byte, error) {
	switch e.Kind {
	case KindPrompt:
		return json.Marshal(struct {
			Kind    string  `json:"kind"`
			At      string  `json:"at"`
			Text    string  `json:"text"`
			Model   string  `json:"model"`
			Mode    string  `json:"mode"`
			Images  []Image `json:"images,omitempty"`
			Files   []File  `json:"attachedFiles,omitempty"`
			Watch   bool    `json:"watch,omitempty"`
			From    string  `json:"from,omitempty"`
			Sent    string  `json:"sent,omitempty"`
			Message string  `json:"message,omitempty"`
			Resume  bool    `json:"resume,omitempty"`
		}{e.Kind, e.At, e.Text, e.Model, e.Mode, e.Images, e.Attached, e.Watch, e.From, e.Sent, e.Message, e.Resume})
	case KindText:
		return json.Marshal(struct {
			Kind  string `json:"kind"`
			At    string `json:"at"`
			Text  string `json:"text"`
			Model string `json:"model"`
		}{e.Kind, e.At, e.Text, e.Model})
	case KindPlan:
		return json.Marshal(struct {
			Kind string `json:"kind"`
			At   string `json:"at"`
			Text string `json:"text"`
		}{e.Kind, e.At, e.Text})
	case KindTool:
		return json.Marshal(struct {
			Kind    string `json:"kind"`
			At      string `json:"at"`
			ID      string `json:"id"`
			Name    string `json:"name"`
			Summary string `json:"summary"`
			Input   string `json:"input"`
		}{e.Kind, e.At, e.ID, e.Name, e.Summary, e.Input})
	case KindToolResult:
		return json.Marshal(struct {
			Kind   string `json:"kind"`
			At     string `json:"at"`
			ID     string `json:"id"`
			Output string `json:"output"`
			Error  bool   `json:"error"`
		}{e.Kind, e.At, e.ID, e.Output, e.IsError})
	case KindApproval:
		return json.Marshal(struct {
			Kind    string  `json:"kind"`
			At      string  `json:"at"`
			ID      string  `json:"id"`
			Name    string  `json:"name"`
			Request string  `json:"request"`
			Cut     bool    `json:"cut"`
			Reason  *string `json:"reason"`
			Always  string  `json:"always,omitempty"`
		}{e.Kind, e.At, e.ID, e.Name, e.Request, e.Cut, e.Reason, e.Always})
	case KindQuestion:
		return json.Marshal(struct {
			Kind      string     `json:"kind"`
			At        string     `json:"at"`
			ID        string     `json:"id"`
			Questions []Question `json:"questions"`
		}{e.Kind, e.At, e.ID, e.Questions})
	case KindQuestionAnswer:
		answers := e.Answers
		if answers == nil {
			answers = []string{}
		}
		return json.Marshal(struct {
			Kind    string   `json:"kind"`
			At      string   `json:"at"`
			ID      string   `json:"id"`
			Answers []string `json:"answers"`
		}{e.Kind, e.At, e.ID, answers})
	case KindAnswer:
		return json.Marshal(struct {
			Kind   string `json:"kind"`
			At     string `json:"at"`
			ID     string `json:"id"`
			Answer string `json:"answer"`
		}{e.Kind, e.At, e.ID, e.Answer})
	case KindTurn:
		return json.Marshal(struct {
			Kind   string  `json:"kind"`
			At     string  `json:"at"`
			Status string  `json:"status"`
			Error  *string `json:"error"`
			Back   string  `json:"back,omitempty"`
		}{e.Kind, e.At, e.Status, e.Error, e.Back})
	case KindRewind:
		return json.Marshal(struct {
			Kind  string  `json:"kind"`
			At    string  `json:"at"`
			To    int     `json:"to"`
			Files string  `json:"files"`
			Undo  bool    `json:"undo,omitempty"`
			Error *string `json:"error,omitempty"`
		}{e.Kind, e.At, e.To, e.Files, e.Undo, e.Error})
	case KindAgent:
		return json.Marshal(struct {
			Kind     string     `json:"kind"`
			At       string     `json:"at"`
			Was      string     `json:"was"`
			Agent    string     `json:"agent"`
			Mode     string     `json:"mode"`
			Stricter bool       `json:"stricter,omitempty"`
			Text     string     `json:"text"`
			Hand     *HandParts `json:"handover"`
		}{e.Kind, e.At, e.Was, e.Agent, e.Mode, e.Stricter, e.Text, e.Hand})
	case KindContinued:
		return json.Marshal(struct {
			Kind string `json:"kind"`
			At   string `json:"at"`
		}{e.Kind, e.At})
	}
	return nil, errors.New("unknown entry kind")
}

// UnmarshalJSON reads an entry back from the journal.
func (e *Entry) UnmarshalJSON(raw []byte) error {
	var v struct {
		Kind      string          `json:"kind"`
		At        string          `json:"at"`
		Text      string          `json:"text"`
		Model     string          `json:"model"`
		Mode      string          `json:"mode"`
		Images    []Image         `json:"images"`
		Attached  []File          `json:"attachedFiles"`
		Watch     bool            `json:"watch"`
		From      string          `json:"from"`
		Sent      string          `json:"sent"`
		Message   string          `json:"message"`
		Resume    bool            `json:"resume"`
		ID        string          `json:"id"`
		Name      string          `json:"name"`
		Summary   string          `json:"summary"`
		Input     string          `json:"input"`
		Output    string          `json:"output"`
		Request   string          `json:"request"`
		Cut       bool            `json:"cut"`
		Reason    *string         `json:"reason"`
		Always    string          `json:"always"`
		Answer    string          `json:"answer"`
		Questions []Question      `json:"questions"`
		Answers   []string        `json:"answers"`
		Status    string          `json:"status"`
		Error     json.RawMessage `json:"error"`
		Back      string          `json:"back"`
		To        int             `json:"to"`
		Files     string          `json:"files"`
		Undo      bool            `json:"undo"`
		Was       string          `json:"was"`
		Agent     string          `json:"agent"`
		Stricter  bool            `json:"stricter"`
		Hand      *HandParts      `json:"handover"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		return err
	}
	*e = Entry{Kind: v.Kind, At: v.At, Text: v.Text, Model: v.Model, Mode: v.Mode, Images: v.Images, Attached: v.Attached, Watch: v.Watch,
		From: v.From, Sent: v.Sent, Message: v.Message, Resume: v.Resume, ID: v.ID, Name: v.Name,
		Summary: v.Summary, Input: v.Input, Output: v.Output, Request: v.Request, Cut: v.Cut, Reason: v.Reason,
		Always: v.Always, Answer: v.Answer, Questions: v.Questions, Answers: v.Answers, Status: v.Status,
		Back: v.Back, To: v.To, Files: v.Files, Undo: v.Undo, Was: v.Was, Agent: v.Agent, Stricter: v.Stricter, Hand: v.Hand}
	switch {
	case v.Kind == KindToolResult:
		return json.Unmarshal(v.Error, &e.IsError)
	case v.Kind == KindTurn, v.Kind == KindRewind && v.Error != nil:
		return json.Unmarshal(v.Error, &e.Error)
	}
	return nil
}

// Numbered is a thread's entry with its number, counted from 0: what the daemon sends as `thread-entry`.
type Numbered struct {
	Thread string
	Seq    int
	Entry  Entry
}

// uuid is zod's z.uuid(): the RFC 9562 variants, and the nil and max UUIDs.
var uuid = regexp.MustCompile(`^(?:[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[1-8][0-9a-fA-F]{3}-[89abAB][0-9a-fA-F]{3}-[0-9a-fA-F]{12}|00000000-0000-0000-0000-000000000000|ffffffff-ffff-ffff-ffff-ffffffffffff)$`)

// ValidID tells whether id is a thread id as the server makes them.
func ValidID(id string) bool { return uuid.MatchString(id) }

// ValidApproval tells whether id can be an approval's.
func ValidApproval(id string) bool { return id != "" && Length(id) <= maxApprovalID }

// modelID is packages/protocol ThreadModel: an id its agent gave it, never an option of a command line.
var modelID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]{0,99}$`)

// ValidModel and ValidMode check a turn's model and mode.
func ValidModel(model string) bool { return modelID.MatchString(model) }
func ValidMode(mode string) bool   { return oneOf(mode, Modes) }

func oneOf(s string, list []string) bool {
	for _, v := range list {
		if s == v {
			return true
		}
	}
	return false
}

// Length is a string's length as JavaScript counts it, in UTF-16 units.
func Length(s string) int {
	n := 0
	for _, r := range s {
		n += units(r)
	}
	return n
}

func units(r rune) int {
	if r >= 0x10000 {
		return 2
	}
	return 1
}

// cut keeps at most max UTF-16 units of s, never splitting a character.
func cut(s string, max int) string {
	n := 0
	for i, r := range s {
		if n+units(r) > max {
			return s[:i]
		}
		n += units(r)
	}
	return s
}

// cutMarked cuts s to max with a marker saying so.
func cutMarked(s string, max int) string {
	if Length(s) <= max {
		return s
	}
	return cut(s, max-Length(cutMarker)) + cutMarker
}

// firstLine is the first line of s with text on it, trimmed.
func firstLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			return line
		}
	}
	return ""
}

func stamp(t time.Time) string { return t.UTC().Format(timeLayout) }
