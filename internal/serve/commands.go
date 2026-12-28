package serve

import (
	"errors"

	"github.com/Zansuken/mimamori-agent/internal/drive"
)

// The channel's messages about a project's commands (MIM-166, decision 0123, packages/protocol commands.ts): rule 5,
// tested against testdata/contract/runner and testdata/contract/runner-commands. Their texts are never logged.

// SetupClaim asks the room what the setup of a thread's project is, its worktree being just made.
type SetupClaim struct {
	Type   string `json:"type"`
	Thread string `json:"thread"`
	Claim  string `json:"claim"`
}

// NewSetupClaim wraps a claim for the channel.
func NewSetupClaim(c drive.SetupClaim) SetupClaim {
	return SetupClaim{Type: "thread-setup-claim", Thread: c.Thread, Claim: c.Claim}
}

// ThreadRuns is the last run of each command of a thread, which the room acks once stored.
type ThreadRuns struct {
	Type   string             `json:"type"`
	Thread string             `json:"thread"`
	Rev    int                `json:"rev"`
	Runs   []drive.CommandRun `json:"runs"`
}

// NewThreadRuns wraps a report for the channel.
func NewThreadRuns(r drive.RunsReport) ThreadRuns {
	return ThreadRuns{Type: "thread-runs", Thread: r.Thread, Rev: r.Rev, Runs: r.Runs}
}

// sentTexts are a command's, null where a system has none: both are always there.
type sentTexts struct {
	Windows *string
	Unix    *string
}

func (s sentTexts) read() (drive.CommandTexts, error) {
	var texts drive.CommandTexts
	if s.Windows == nil && s.Unix == nil {
		return texts, errors.New("a command without a text")
	}
	for _, one := range []struct {
		from *string
		to   *string
	}{{s.Windows, &texts.Windows}, {s.Unix, &texts.Unix}} {
		if one.from == nil {
			continue
		}
		if !drive.ValidLine(*one.from) {
			return texts, errors.New("a command that is not one line shown whole")
		}
		*one.to = *one.from
	}
	return texts, nil
}

func validProject(id string) bool { return id != "" && len(id) <= maxProjectID }

func parseSetup(text string) (Command, error) {
	var v struct {
		Type   string  `json:"type"`
		Thread string  `json:"thread"`
		Claim  *string `json:"claim"`
		Setup  *struct {
			Project string  `json:"project"`
			Windows *string `json:"windows"`
			Unix    *string `json:"unix"`
		} `json:"setup"`
	}
	if err := strict(text, &v); err != nil {
		return Command{}, err
	}
	if !drive.ValidID(v.Thread) || (v.Claim != nil && !drive.ValidID(*v.Claim)) {
		return Command{}, errors.New("not a thread id or a claim id")
	}
	cmd := Command{Type: v.Type, Thread: v.Thread}
	if v.Claim != nil {
		cmd.Claim = *v.Claim
	}
	if v.Setup != nil {
		texts, err := sentTexts{v.Setup.Windows, v.Setup.Unix}.read()
		if err != nil {
			return Command{}, err
		}
		if !validProject(v.Setup.Project) {
			return Command{}, errors.New("a setup without its project")
		}
		cmd.Project, cmd.Setup = v.Setup.Project, texts
	}
	return cmd, nil
}

func parseRun(text string) (Command, error) {
	var v struct {
		Type    string  `json:"type"`
		Thread  string  `json:"thread"`
		Command string  `json:"command"`
		Project string  `json:"project"`
		Key     string  `json:"key"`
		Name    *string `json:"name"`
		Windows *string `json:"windows"`
		Unix    *string `json:"unix"`
	}
	if err := strict(text, &v); err != nil {
		return Command{}, err
	}
	if !drive.ValidID(v.Thread) || !drive.ValidID(v.Command) || !drive.ValidKey(v.Key) {
		return Command{}, errors.New("not a thread id, an order id or a command's key")
	}
	if !validProject(v.Project) {
		return Command{}, errors.New("a command without its project")
	}
	if (v.Key == drive.KeySetup) != (v.Name == nil) || (v.Name != nil && !drive.ValidName(*v.Name)) {
		return Command{}, errors.New("a name goes with any command but the setup")
	}
	texts, err := sentTexts{v.Windows, v.Unix}.read()
	if err != nil {
		return Command{}, err
	}
	order := drive.RunOrder{Key: v.Key, Project: v.Project, Texts: texts}
	if v.Name != nil {
		order.Name = *v.Name
	}
	return Command{Type: v.Type, Thread: v.Thread, ID: v.Command, Run: order}, nil
}

func parseRunAnswer(text string) (Command, error) {
	var v struct {
		Type    string  `json:"type"`
		Thread  string  `json:"thread"`
		Command string  `json:"command"`
		Run     string  `json:"run"`
		Do      string  `json:"do"`
		Text    *string `json:"text"`
	}
	if err := strict(text, &v); err != nil {
		return Command{}, err
	}
	if !drive.ValidID(v.Thread) || !drive.ValidID(v.Command) || !drive.ValidID(v.Run) {
		return Command{}, errors.New("not a thread id, an order id or a run id")
	}
	if v.Do != "agree" && v.Do != "skip" && v.Do != "stop" {
		return Command{}, errors.New("unknown answer to a run")
	}
	if (v.Do == "agree") != (v.Text != nil) || (v.Text != nil && !drive.ValidLine(*v.Text)) {
		return Command{}, errors.New("a text goes with a yes, only")
	}
	answer := drive.RunAnswer{Run: v.Run, Do: v.Do}
	if v.Text != nil {
		answer.Text = *v.Text
	}
	return Command{Type: v.Type, Thread: v.Thread, ID: v.Command, RunAnswer: answer}, nil
}

func parseRunsAck(text string) (Command, error) {
	var v struct {
		Type   string `json:"type"`
		Thread string `json:"thread"`
		Rev    int    `json:"rev"`
	}
	if err := strict(text, &v); err != nil {
		return Command{}, err
	}
	if !drive.ValidID(v.Thread) || v.Rev < 1 {
		return Command{}, errors.New("not a thread id or a rev")
	}
	return Command{Type: v.Type, Thread: v.Thread, Rev: v.Rev}, nil
}
