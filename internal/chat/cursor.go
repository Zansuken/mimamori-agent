package chat

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
)

// cursorLine lists the only fields of a Cursor agent transcript line that parseCursor reads (MIM-23). Cursor and the
// Grok Build editor write the same file: ~/.cursor/projects/<project>/agent-transcripts/<id>/<id>.jsonl.
type cursorLine struct {
	Role    string `json:"role"`
	Message struct {
		Content []block `json:"content"`
	} `json:"message"`
}

// userQuery is what the person typed: Cursor wraps it with a <timestamp> and other context.
var userQuery = regexp.MustCompile(`(?s)<user_query>(.*?)</user_query>`)

// parseCursorLines reads Cursor's lines. They carry no id and no time: a message's id is its line's byte offset in the
// file, which stays the same since Cursor only appends, and flush dates it when it reads it.
func parseCursorLines(lines []line) []Message {
	var found []Message
	for _, l := range lines {
		found = append(found, parseCursor(l.Raw, l.Offset)...)
	}
	return found
}

func parseCursor(raw []byte, offset int64) []Message {
	var l cursorLine
	if json.Unmarshal(raw, &l) != nil {
		return nil
	}
	var found []Message
	add := func(role, text string) {
		text = strings.TrimSpace(text)
		if text == "" {
			return
		}
		id := "c" + strconv.FormatInt(offset, 10)
		if len(found) > 0 {
			id += ":" + strconv.Itoa(len(found))
		}
		found = append(found, Message{ID: id, Role: role, Text: cut(text, MaxText)})
	}
	switch l.Role {
	case "user":
		var parts []string
		for _, b := range l.Message.Content {
			if b.Type != "text" {
				continue
			}
			for _, match := range userQuery.FindAllStringSubmatch(b.Text, -1) {
				parts = append(parts, match[1])
			}
		}
		add(RolePrompt, strings.Join(parts, "\n\n"))
	case "assistant":
		for _, b := range l.Message.Content {
			switch b.Type {
			case "text":
				add(RoleReply, b.Text)
			case "tool_use":
				add(RoleTool, cut(b.Name, maxToolName))
			}
		}
	}
	return found
}
