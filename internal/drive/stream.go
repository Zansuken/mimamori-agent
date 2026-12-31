package drive

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/mask"
	"github.com/Zansuken/mimamori-agent/internal/notes"
)

// stream reads one turn's `--output-format stream-json` lines into entries (decision 0072): replies and tool calls
// from `assistant` lines, tool results from `user` lines, the outcome from the `result` line. `system` lines, which
// carry hook output, thinking blocks and everything else are dropped.
type stream struct {
	// dir is the turn's folder: a file inside it is summarized relative to it.
	dir string
	now func() time.Time
	// tools are the turn's calls by id, so a result knows what it answers.
	tools map[string]call
	// masker is the thread's: what it masked in an earlier entry is masked again in this one.
	masker *mask.Masker
	// result is the turn's result line, once read, and results how many were read.
	result  *result
	results int
	// limit is the plan's usage limit Claude Code last said is reached, nil while none is, and refused that nothing went on
	// since: only then is it what ends the turn. withheld is what Claude Code wrote about a refused request, until the
	// turn's end tells whether that was the limit.
	limit    *claudeLimit
	refused  bool
	withheld []Entry
	// offer is the tool that offers a note, by its whole name, "" for none, and unsaid the calls no entry is made of.
	offer  string
	unsaid map[string]bool
}

// claudeLimit is what a `rate_limit_event` line says of a limit that is reached (SDKRateLimitEvent). Which limit it is
// and what is left are not read.
type claudeLimit struct {
	Status string `json:"status"`
	// Resets is in Unix seconds, seen with Claude Code 2.1.358 (decision 0115).
	Resets int64  `json:"resetsAt"`
	Code   string `json:"errorCode"`
}

// resets is when the limit does, zero when nobody knows: with credits to buy, no time brings the turn back.
func (l claudeLimit) resets() time.Time {
	if l.Resets <= 0 || l.Code != "" {
		return time.Time{}
	}
	return time.Unix(l.Resets, 0)
}

type call struct{ name, path string }

type result struct {
	ok    bool
	error string
}

type streamLine struct {
	Type    string          `json:"type"`
	Subtype string          `json:"subtype"`
	IsError bool            `json:"is_error"`
	Result  json.RawMessage `json:"result"`
	Errors  json.RawMessage `json:"errors"`
	Message struct {
		Model   string          `json:"model"`
		Content json.RawMessage `json:"content"`
	} `json:"message"`
	// Error is an assistant line's: why the request it stands for failed.
	Error json.RawMessage `json:"error"`
	Limit *claudeLimit    `json:"rate_limit_info"`
}

type block struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
	IsError   bool            `json:"is_error"`
}

func newStream(dir string, now func() time.Time, masker *mask.Masker) *stream {
	return &stream{dir: dir, now: now, tools: map[string]call{}, masker: masker, unsaid: map[string]bool{}}
}

// read turns one line into its entries, already masked and within the protocol's bounds.
func (s *stream) read(raw []byte) []Entry {
	var line streamLine
	if json.Unmarshal(bytes.TrimSpace(raw), &line) != nil {
		return nil
	}
	switch line.Type {
	case "assistant":
		entries := s.assistant(line)
		if s.refusal(line) {
			s.refused = true
			s.withheld = append(s.withheld, entries...)
			return nil
		}
		// The agent answered, or something else failed.
		s.refused = false
		return append(s.release(), entries...)
	case "user":
		return append(s.release(), s.user(line)...)
	case "rate_limit_event":
		// Said again when it changes: allowed once more, or paid by credits, it no longer stops anything.
		if s.limit != nil {
			s.withheld = nil
		}
		s.limit = nil
		if line.Limit != nil && line.Limit.Status == "rejected" {
			s.limit, s.refused = line.Limit, true
		}
	case "result":
		s.results++
		s.result = &result{ok: !line.IsError && line.Subtype == "success", error: resultError(line)}
	}
	return nil
}

// limited says the turn ended on the plan's usage limit.
func (s *stream) limited() bool {
	return s.result != nil && !s.result.ok && s.limit != nil && s.refused
}

// refusal says an assistant line is about a request refused for a limit: marked so, or, right after the plan's limit was
// said to be reached, written by Claude Code itself without naming another failure.
func (s *stream) refusal(line streamLine) bool {
	var code string
	_ = json.Unmarshal(line.Error, &code)
	switch code {
	case "rate_limit":
		return true
	case "", "unknown", "billing_error":
		return s.limit != nil && s.refused && line.Message.Model == synthetic
	}
	return false
}

// release gives back what was withheld, unless it was about the plan's limit: those words name it and its reset, and
// a shared thread's readers never see them, even when the turn went on (decision 0115).
func (s *stream) release() []Entry {
	entries := s.withheld
	s.withheld = nil
	if s.limit != nil {
		return nil
	}
	return entries
}

func (s *stream) blocks(line streamLine) []block {
	var blocks []block
	if json.Unmarshal(line.Message.Content, &blocks) != nil {
		return nil
	}
	return blocks
}

func (s *stream) assistant(line streamLine) []Entry {
	at := stamp(s.now())
	model := cut(line.Message.Model, maxModelID)
	if model == "" {
		model = "unknown"
	}
	var entries []Entry
	for _, b := range s.blocks(line) {
		switch b.Type {
		case "text":
			if strings.TrimSpace(b.Text) == "" {
				continue
			}
			entries = append(entries, Entry{Kind: KindText, At: at, Text: cut(s.masker.Text(b.Text), MaxText), Model: model})
		case "tool_use":
			if b.ID == "" || b.Name == "" || len(b.ID) > maxToolID || len(b.Name) > maxToolName {
				continue
			}
			var input map[string]any
			_ = json.Unmarshal(b.Input, &input)
			// The call that offers a note, and the search that loads the tool: nobody reads either in the thread.
			if s.offer != "" && (b.Name == s.offer || b.Name == "ToolSearch" && strings.Contains(str(input, "query"), notes.Tool)) {
				s.unsaid[b.ID] = true
				continue
			}
			s.tools[b.ID] = call{name: b.Name, path: str(input, "file_path")}
			compact := new(bytes.Buffer)
			if json.Compact(compact, b.Input) != nil {
				compact.Reset()
				compact.WriteString("{}")
			}
			entries = append(entries, Entry{
				Kind:    KindTool,
				At:      at,
				ID:      b.ID,
				Name:    b.Name,
				Summary: cut(s.masker.Text(firstLine(summary(b.Name, input, s.dir))), MaxSummary),
				Input:   cut(s.masker.Text(compact.String()), MaxInput),
			})
		}
	}
	return entries
}

func (s *stream) user(line streamLine) []Entry {
	at := stamp(s.now())
	var entries []Entry
	for _, b := range s.blocks(line) {
		if s.unsaid[b.ToolUseID] || b.Type != "tool_result" || b.ToolUseID == "" || len(b.ToolUseID) > maxToolID {
			continue
		}
		output := resultText(b.Content)
		if c := s.tools[b.ToolUseID]; c.name == "Read" && strings.HasPrefix(filepath.Base(c.path), ".env") {
			output = s.masker.EnvFile(output)
		}
		entries = append(entries, Entry{
			Kind:    KindToolResult,
			At:      at,
			ID:      b.ToolUseID,
			Output:  cutMarked(s.masker.Text(output), MaxOutput),
			IsError: b.IsError,
		})
	}
	return entries
}

// resultText is a tool result's content: a string, or the text of its parts.
func resultText(raw json.RawMessage) string {
	var text string
	if json.Unmarshal(raw, &text) == nil {
		return text
	}
	var parts []block
	if json.Unmarshal(raw, &parts) != nil {
		return ""
	}
	var texts []string
	for _, p := range parts {
		if p.Type == "text" {
			texts = append(texts, p.Text)
		}
	}
	return strings.Join(texts, "\n")
}

// resultError is a failed result's text: its `result`, else its first error, else its subtype.
func resultError(line streamLine) string {
	var text string
	if json.Unmarshal(line.Result, &text) == nil && strings.TrimSpace(text) != "" {
		return text
	}
	var errs []string
	if json.Unmarshal(line.Errors, &errs) == nil && len(errs) > 0 {
		return errs[0]
	}
	return line.Subtype
}

// summary is a tool call in one line: the file it touches relative to the folder, a command's first line, a search.
func summary(name string, input map[string]any, dir string) string {
	switch name {
	case "Read", "Edit", "Write", "MultiEdit":
		return relative(str(input, "file_path"), dir)
	case "NotebookEdit":
		if path := str(input, "notebook_path"); path != "" {
			return relative(path, dir)
		}
		return relative(str(input, "file_path"), dir)
	case "Bash":
		return firstLine(str(input, "command"))
	case "Grep":
		text := `"` + str(input, "pattern") + `"`
		if path := str(input, "path"); path != "" {
			text += " in " + relative(path, dir)
		}
		return text
	case "Glob":
		return str(input, "pattern")
	case "WebFetch":
		return str(input, "url")
	case "WebSearch":
		return str(input, "query")
	case "Task", "Agent":
		return str(input, "description")
	case "TodoWrite":
		return "to-do list"
	}
	return ""
}

// relative is a path inside the folder relative to it, with forward slashes; outside it, only its name.
func relative(path, dir string) string {
	if path == "" {
		return ""
	}
	if !filepath.IsAbs(path) {
		return filepath.ToSlash(path)
	}
	if rel, err := filepath.Rel(dir, path); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return filepath.ToSlash(rel)
	}
	return filepath.Base(path)
}

func str(input map[string]any, key string) string {
	v, _ := input[key].(string)
	return v
}
