package drive

import (
	"strings"
	"testing"
)

// What Pi writes is counted, named by its tool and file, and never repeated (MIM-101, decision 0087).
func TestAPiStepSaysWhatItWrites(t *testing.T) {
	s := newPiSetup(t)
	th := &thread{id: id, state: state{Agent: AgentPi, Next: 3}}
	s.m.mu.Lock()
	s.m.threads[id] = th
	s.m.mu.Unlock()
	turn := &piTurn{m: s.m, t: th, dir: s.folder, calls: map[string]*piCall{}}
	now := func() Progress {
		t.Helper()
		all := s.m.Progress()
		if len(all) != 1 {
			t.Fatalf("progress %+v", all)
		}
		return all[0]
	}
	say := func(lines ...string) {
		for _, line := range lines {
			turn.line([]byte(line))
		}
	}
	update := func(fields string) string {
		return `{"type":"message_update","usage":{"output":0},"assistantMessageEvent":{"contentIndex":0,` + fields + `}}`
	}

	say(`{"type":"turn_start"}`, `{"type":"message_end","message":{"role":"user","content":"Go"}}`, `{"type":"message_start","message":{"role":"assistant","content":[]}}`)
	if p := now(); p != (Progress{Thread: id, Seq: 3, Doing: DoingReading}) {
		t.Errorf("before the first token %+v", p)
	}
	say(update(`"type":"thinking_start"`), update(`"type":"thinking_delta","delta":"SECRET"`))
	if p := now(); p != (Progress{Thread: id, Seq: 3, Doing: DoingThinking, Chars: 6}) {
		t.Errorf("thinking %+v", p)
	}
	say(update(`"type":"text_start"`), update(`"type":"text_delta","delta":"é"`), update(`"type":"text_delta","delta":"SECRET"`))
	if p := now(); p != (Progress{Thread: id, Seq: 3, Doing: DoingReply, Chars: 7}) {
		t.Errorf("reply %+v", p)
	}
	say(update(`"type":"toolcall_start","id":"c1","toolName":"edit"`), update(`"type":"toolcall_delta","delta":"{\"path\": \"src/ch"`))
	if p := now(); p != (Progress{Thread: id, Seq: 3, Doing: DoingTool, Tool: "edit", Chars: 16}) {
		t.Errorf("a path half written %+v", p)
	}
	say(update(`"type":"toolcall_delta","delta":"at.ts\",\"edits\":[{\"path\":\"SECRET\""`))
	if p := now(); p.Summary != "src/chat.ts" || p.Tool != "edit" || p.Chars <= 16 {
		t.Errorf("edit %+v", p)
	}

	// The step ended: its entry says the rest.
	say(`{"type":"message_end","message":{"role":"assistant","content":[],"stopReason":"toolUse"}}`)
	if all := s.m.Progress(); len(all) != 0 {
		t.Errorf("after the step %+v", all)
	}
	say(`{"type":"turn_start"}`, `{"type":"tool_execution_start","toolCallId":"c1","toolName":"read","args":{}}`)
	if all := s.m.Progress(); len(all) != 0 {
		t.Errorf("after an entry %+v", all)
	}
	say(`{"type":"turn_start"}`)
	if p := now(); p.Seq != 4 {
		t.Errorf("seq %+v", p)
	}
	s.m.mu.Lock()
	th.stopping = true
	s.m.mu.Unlock()
	if all := s.m.Progress(); len(all) != 0 {
		t.Errorf("while stopping %+v", all)
	}
}

func TestPathSoFar(t *testing.T) {
	for args, want := range map[string]string{
		`{"path":"a.ts"`:                             "a.ts",
		`{"path":"a\"b.ts","content":"x"`:            `a"b.ts`,
		`{"path":"a.t`:                               "",
		`{"content":"{\"path\":\"b.ts\"}"`:           "",
		`{"command":"ls","path":"c.ts"}`:             "",
		strings.Repeat(" ", 3) + `{ "path" : "d.ts"`: "d.ts",
	} {
		if got := pathSoFar([]byte(args)); got != want {
			t.Errorf("%s: %q", args, got)
		}
	}
}
