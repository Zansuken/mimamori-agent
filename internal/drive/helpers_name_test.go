package drive

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

// MIM-220, decision 0126: a lead may give a helper a short name when it starts it.

func TestAStartTakesAName(t *testing.T) {
	l := newLed(t)
	key := l.works("accept-all")
	secret := "ghp_" + strings.Repeat("a1B2", 9)
	done := l.call(key, HelperCall{Action: "start", Text: "write the tests", Name: "  Parser " + secret + "  "})
	a := l.asked()
	if a.Name != "Parser [masked]" {
		t.Errorf("name %q: spaces trimmed, the secret masked", a.Name)
	}
	if !l.m.At("").StartHelper(otherID, "~/code/api", HelperOf{id, 1}, a.Ask, "claude-code", a.Text, "default", "ask") {
		t.Fatalf("not taken: %+v", reply(t, done))
	}
	reply(t, done)
	l.m.Stop(id)
}

func TestWithoutANameAStartAsksAsBefore(t *testing.T) {
	l := newLed(t)
	key := l.works("accept-all")
	got := l.starts(key, otherID, 1, "claude-code", "reply", "ask")
	if got.Failed {
		t.Errorf("refused %+v", got)
	}
	l.m.Stop(id)
}

func TestANameIsOneShortLine(t *testing.T) {
	long := strings.Repeat("n", MaxHelperName)
	for name, c := range map[string]struct {
		call HelperCall
		ok   bool
	}{
		"sixty":            {HelperCall{Action: "start", Text: "x", Name: long}, true},
		"sixty-one":        {HelperCall{Action: "start", Text: "x", Name: long + "n"}, false},
		"two-unit emoji":   {HelperCall{Action: "start", Text: "x", Name: strings.Repeat("n", MaxHelperName-1) + "😀"}, false},
		"a line break":     {HelperCall{Action: "start", Text: "x", Name: "one\ntwo"}, false},
		"a direction mark": {HelperCall{Action: "start", Text: "x", Name: "one\u202Etwo"}, false},
		"zero-width":       {HelperCall{Action: "start", Text: "x", Name: "one\u200Btwo"}, false},
		"a tag character":  {HelperCall{Action: "start", Text: "x", Name: "one\U000E0041two"}, false},
		"a separator":      {HelperCall{Action: "start", Text: "x", Name: "one\u2028two"}, false},
		"a control":        {HelperCall{Action: "start", Text: "x", Name: "one\x07two"}, false},
		"no-break space":   {HelperCall{Action: "start", Text: "x", Name: "one\u00A0two"}, false},
		"plain spaces":     {HelperCall{Action: "start", Text: "x", Name: "one two  three"}, true},
		"accents":          {HelperCall{Action: "start", Text: "x", Name: "Tests de l'analyseur é"}, true},
		"on a message":     {HelperCall{Action: "message", Helper: 1, Text: "x", Name: "one"}, false},
		"none":             {HelperCall{Action: "start", Text: "x"}, true},
		"only spaces":      {HelperCall{Action: "start", Text: "x", Name: "   "}, true},
	} {
		if why := c.call.check(); (why == "") != c.ok {
			t.Errorf("%s: %q", name, why)
		}
	}
}

func TestTheStartToolOffersAName(t *testing.T) {
	var out bytes.Buffer
	var calls []HelperCall
	in := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"start_helper","arguments":{"task":"x","name":"Parser tests"}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"start_helper","arguments":{"task":"y"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"message_helper","arguments":{"helper":1,"message":"y","name":"z"}}}`,
	}, "\n")
	serveHelperTools("1", "", strings.NewReader(in), &out, func(c HelperCall) helperReply {
		calls = append(calls, c)
		return refused("no")
	})
	names := map[string]string{}
	for _, c := range calls {
		names[c.Text] = c.Name
	}
	if len(calls) != 2 || names["x"] != "Parser tests" || names["y"] != "" {
		t.Errorf("calls %+v", calls)
	}
	answers := map[int]string{}
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		var v struct {
			ID int `json:"id"`
		}
		if err := json.Unmarshal([]byte(line), &v); err != nil {
			t.Fatal(err)
		}
		answers[v.ID] = line
	}
	var list struct {
		Result struct {
			Tools []struct {
				Name        string `json:"name"`
				InputSchema struct {
					Properties map[string]struct {
						MaxLength int `json:"maxLength"`
					} `json:"properties"`
					Required []string `json:"required"`
				} `json:"inputSchema"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(answers[1]), &list); err != nil {
		t.Fatal(err)
	}
	for _, tool := range list.Result.Tools {
		_, has := tool.InputSchema.Properties["name"]
		if has != (tool.Name == "start_helper") {
			t.Errorf("%s: name offered %v", tool.Name, has)
		}
		if has && (tool.InputSchema.Properties["name"].MaxLength != 60 || len(tool.InputSchema.Required) != 1) {
			t.Errorf("%s: %+v", tool.Name, tool.InputSchema)
		}
	}
	if !strings.Contains(answers[4], `"error"`) {
		t.Errorf("a name on a message: %s", answers[4])
	}
}
