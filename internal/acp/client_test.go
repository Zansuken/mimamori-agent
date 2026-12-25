package acp

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

// wire records what the client writes, and what its handler got.
type wire struct {
	lines chan string
	got   []string
}

func (w *wire) Request(id json.RawMessage, method string, _ json.RawMessage) bool {
	w.got = append(w.got, method+" "+string(id))
	return method == "session/request_permission"
}

func (w *wire) Notification(method string, params json.RawMessage) {
	w.got = append(w.got, method+" "+string(params))
}

func connect() (*wire, *Client) {
	w := &wire{lines: make(chan string, 16)}
	return w, New(func(line []byte) { w.lines <- string(line) }, w)
}

func TestACallGetsItsOwnAnswer(t *testing.T) {
	w, c := connect()
	got := make(chan string, 1)
	go func() {
		var result struct {
			SessionID string `json:"sessionId"`
		}
		if err := c.Call(context.Background(), "session/new", map[string]any{"cwd": "/x"}, &result); err != nil {
			got <- err.Error()
			return
		}
		got <- result.SessionID
	}()
	var sent map[string]any
	line := <-w.lines
	if !strings.HasSuffix(line, "\n") || json.Unmarshal([]byte(line), &sent) != nil || sent["jsonrpc"] != "2.0" || sent["method"] != "session/new" {
		t.Fatalf("sent %q", line)
	}
	c.Read([]byte("not json"))
	c.Read([]byte(`{"jsonrpc":"2.0","id":99,"result":{"sessionId":"other"}}`))
	c.Read([]byte(`{"jsonrpc":"2.0","id":1,"result":{"sessionId":"mine"}}`))
	if id := <-got; id != "mine" {
		t.Errorf("got %q", id)
	}
}

// What an agent is answered holds no field it doesn't expect.
func TestAnUnknownRequestIsRefusedInTwoFields(t *testing.T) {
	w, c := connect()
	c.Read([]byte(`{"jsonrpc":"2.0","id":7,"method":"fs/read","params":{}}`))
	var sent struct {
		Error map[string]any `json:"error"`
	}
	if line := <-w.lines; json.Unmarshal([]byte(line), &sent) != nil || len(sent.Error) != 2 || sent.Error["message"] == "" {
		t.Errorf("sent %q", line)
	}
}

func TestARefusalKeepsItsCodeAndWords(t *testing.T) {
	w, c := connect()
	go func() {
		<-w.lines
		c.Read([]byte(`{"jsonrpc":"2.0","id":1,"error":{"code":-32000,"message":"Authentication required"}}`))
	}()
	err := c.Call(context.Background(), "session/new", nil, nil)
	var refusal *Error
	if !errors.As(err, &refusal) || refusal.Code != AuthRequired || err.Error() != "Authentication required" {
		t.Errorf("error %v", err)
	}
}

func TestTheAgentsOwnMessages(t *testing.T) {
	w, c := connect()
	c.Read([]byte(`{"jsonrpc":"2.0","method":"session/update","params":{"a":1}}`))
	c.Read([]byte(`{"jsonrpc":"2.0","id":"r-1","method":"session/request_permission","params":{}}`))
	c.Read([]byte(`{"jsonrpc":"2.0","id":7,"method":"fs/read_text_file","params":{}}`))
	if got := strings.Join(w.got, "|"); got != `session/update {"a":1}|session/request_permission "r-1"|fs/read_text_file 7` {
		t.Errorf("handled %s", got)
	}
	refused := <-w.lines
	if !strings.Contains(refused, `"code":-32601`) || !strings.Contains(refused, `"id":7`) {
		t.Errorf("an unknown request is refused: %s", refused)
	}
	c.Respond(json.RawMessage(`"r-1"`), map[string]string{"a": "b"})
	if answer := <-w.lines; !strings.Contains(answer, `"id":"r-1"`) || !strings.Contains(answer, `"result":{"a":"b"}`) {
		t.Errorf("answer %s", answer)
	}
}

func TestEveryCallEndsWithTheAgent(t *testing.T) {
	w, c := connect()
	ended := make(chan error, 1)
	go func() { ended <- c.Call(context.Background(), "session/prompt", nil, nil) }()
	<-w.lines
	c.Close()
	if err := <-ended; !errors.Is(err, ErrClosed) {
		t.Errorf("waiting call: %v", err)
	}
	if err := c.Call(context.Background(), "session/prompt", nil, nil); !errors.Is(err, ErrClosed) {
		t.Errorf("next call: %v", err)
	}
}

func TestACallStopsWaiting(t *testing.T) {
	_, c := connect()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()
	if err := c.Call(ctx, "initialize", nil, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("error %v", err)
	}
}
