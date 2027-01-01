package serve

import (
	"errors"
	"fmt"

	"github.com/Zansuken/mimamori-agent/internal/drive"
)

// The channel's helper thread messages (MIM-135, decision 0113, packages/protocol helpers.ts): rule 5, tested against
// testdata/contract/runner and testdata/contract/runner-commands.

// HelperAsk is what a lead's agent asks, for the room to allow or refuse.
type HelperAsk struct {
	Type   string `json:"type"`
	Thread string `json:"thread"`
	Ask    string `json:"ask"`
	Action string `json:"action"`
	Helper int    `json:"helper,omitempty"`
	Agent  string `json:"agent,omitempty"`
	Model  string `json:"model,omitempty"`
	Mode   string `json:"mode,omitempty"`
	Text   string `json:"text,omitempty"`
	Name   string `json:"name,omitempty"`
}

// NewHelperAsk wraps an ask for the channel. The name of a start goes only to a server that has said it takes it
// (decision 0126): an older one refuses the field.
func NewHelperAsk(a drive.HelperAsk, names bool) HelperAsk {
	ask := HelperAsk{Type: "thread-helper-ask", Thread: a.Thread, Ask: a.Ask, Action: a.Action, Helper: a.Helper,
		Agent: a.Agent, Model: a.Model, Mode: a.Mode, Text: a.Text}
	if names && a.Action == "start" {
		ask.Name = a.Name
	}
	return ask
}

// HelperClaim asks the room whether an idle lead may have a turn for its helpers' results.
type HelperClaim struct {
	Type   string `json:"type"`
	Thread string `json:"thread"`
	Claim  string `json:"claim"`
}

// NewHelperClaim wraps a claim for the channel.
func NewHelperClaim(c drive.HelperClaim) HelperClaim {
	return HelperClaim{Type: "thread-helper-claim", Thread: c.Thread, Claim: c.Claim}
}

// sentRules are a team's rules as a command carries them (decision 0112).
type sentRules struct {
	Mode    *string   `json:"mode"`
	Agents  *[]string `json:"agents"`
	Helpers *bool     `json:"helpers"`
}

func (r sentRules) read() (*drive.Rules, error) {
	rules := &drive.Rules{}
	if r.Mode != nil {
		if !drive.ValidMode(*r.Mode) {
			return nil, errors.New("unknown mode in the rules")
		}
		rules.Mode = *r.Mode
	}
	if r.Agents != nil {
		// An agent this mima doesn't know is kept: a newer server's, which allows nothing here.
		if n := len(*r.Agents); n == 0 || n > drive.MaxRuleAgents {
			return nil, fmt.Errorf("%d agents in the rules", n)
		}
		rules.Agents = *r.Agents
	}
	if r.Helpers != nil {
		if *r.Helpers {
			return nil, errors.New("helpers allowed by the rules are left out")
		}
		rules.NoHelpers = true
	}
	return rules, nil
}

func parseHelperAnswer(text string) (Command, error) {
	var v struct {
		Type   string  `json:"type"`
		Thread string  `json:"thread"`
		Ask    string  `json:"ask"`
		OK     *bool   `json:"ok"`
		Why    *string `json:"why"`
	}
	if err := strict(text, &v); err != nil {
		return Command{}, err
	}
	if !drive.ValidID(v.Thread) || !drive.ValidID(v.Ask) || v.OK == nil {
		return Command{}, errors.New("not a thread id, an ask id or an answer")
	}
	if (v.Why == nil) != *v.OK {
		return Command{}, errors.New("a reason goes with a no, only")
	}
	answer := drive.HelperAnswer{Ask: v.Ask, OK: *v.OK}
	if v.Why != nil {
		if n := drive.Length(*v.Why); n == 0 || n > drive.MaxHelperWhy {
			return Command{}, errors.New("a reason empty or too long")
		}
		answer.Why = *v.Why
	}
	return Command{Type: v.Type, Thread: v.Thread, Answer: answer}, nil
}

func parseHelperGo(text string) (Command, error) {
	var v struct {
		Type   string     `json:"type"`
		Thread string     `json:"thread"`
		Claim  string     `json:"claim"`
		OK     *bool      `json:"ok"`
		Why    *string    `json:"why"`
		Model  *string    `json:"model"`
		Mode   *string    `json:"mode"`
		Rules  *sentRules `json:"rules"`
		Notes  sentNotes  `json:"notes"`
	}
	if err := strict(text, &v); err != nil {
		return Command{}, err
	}
	if !drive.ValidID(v.Thread) || !drive.ValidID(v.Claim) || v.OK == nil {
		return Command{}, errors.New("not a thread id, a claim id or an answer")
	}
	wake := drive.HelperGo{Claim: v.Claim, OK: *v.OK}
	if !wake.OK {
		if v.Why == nil || !drive.ValidHelperWait(*v.Why) || v.Model != nil || v.Mode != nil || v.Rules != nil || v.Notes != nil {
			return Command{}, errors.New("a no has its reason, and nothing else")
		}
		wake.Why = *v.Why
		return Command{Type: v.Type, Thread: v.Thread, Wake: wake}, nil
	}
	if v.Why != nil || v.Model == nil || v.Mode == nil || !drive.ValidModel(*v.Model) || !drive.ValidMode(*v.Mode) {
		return Command{}, errors.New("a yes has its model and its mode, and no reason")
	}
	wake.Model, wake.Mode, wake.Notes = *v.Model, *v.Mode, v.Notes
	if v.Rules != nil {
		rules, err := v.Rules.read()
		if err != nil {
			return Command{}, err
		}
		wake.Rules = rules
	}
	return Command{Type: v.Type, Thread: v.Thread, Wake: wake}, nil
}
