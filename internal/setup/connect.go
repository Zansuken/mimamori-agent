package setup

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/credentials"
	"github.com/Zansuken/mimamori-agent/internal/screen"
	"github.com/Zansuken/mimamori-agent/internal/serve"
)

// What follows a yes: link, hooks, driving, and the screen that ticks them.

// job is the work of a yes.
type job struct {
	opts   Options
	answer answer
	name   string
	// tools are the coding tools found, by name.
	tools []string
	// creds is the link, once made.
	creds credentials.Credentials
}

// failure is the step that did not work: what, why, and what to run next.
type failure struct{ step, why, next string }

// steps is how many the job has: the link, one per tool, and driving.
func (j *job) steps() int { return len(j.tools) + 2 }

// after adds what is left to run to the command that repairs a step.
func (j *job) after(command string) string {
	if j.answer == yes {
		return command + ", then mima serve enable"
	}
	return command
}

// tell reports a step after the yes, with the machine token. Best effort: the work does not depend on the page.
func (j *job) tell(ctx context.Context, step report) {
	step.Code = j.opts.Code
	telling, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer stop()
	_ = send(telling, j.opts.Client, j.opts.API, j.creds.Token, step, nil)
}

// run does the work, and calls done with the number of steps finished as it goes.
func (j *job) run(ctx context.Context, done func(int)) *failure {
	opts := j.opts
	var made linked
	err := send(ctx, opts.Client, opts.API, "", report{
		Code: opts.Code, Step: string(j.answer), Machine: &machine{Name: j.name, OS: opts.OS},
	}, &made)
	if err == nil && made.Token == "" {
		err = errors.New("no token came back from Mimamori")
	}
	if err != nil {
		next := "Run the command again; if it says the code was used, copy a new one from your Welcome page."
		var refused refusal
		if errors.As(err, &refused) {
			next = newCommand
		}
		return &failure{"link this computer", err.Error(), next}
	}

	// A service left by an earlier link holds a token that link's machine lost: it goes before the new link is saved.
	leftOver := opts.Serve.Service.Installed()
	j.creds = credentials.Credentials{
		API: opts.API, Token: made.Token, MachineID: made.Machine.ID, Name: made.Machine.Name, Team: made.Team,
	}
	if err := credentials.Save(opts.Home, j.creds); err != nil {
		j.tell(ctx, report{Step: "failed", Failed: "save"})
		return &failure{"save the link", err.Error(),
			"Check that ~/.mimamori can be written, then run: " + j.after("mima login, then mima install")}
	}
	done(1)

	err = ctx.Err()
	if err == nil {
		err = addHooks(ctx, opts.Install)
	}
	if err == nil {
		err = ctx.Err()
	}
	if err != nil {
		j.tell(ctx, report{Step: "failed", Failed: "hooks"})
		return &failure{"add the hooks", err.Error(), "Run: " + j.after("mima install")}
	}
	done(1 + len(j.tools))
	codes := make([]string, 0, len(j.tools))
	for _, tool := range j.tools {
		codes = append(codes, toolCodes[tool])
	}
	j.tell(ctx, report{Step: "tools", Tools: &codes})

	switch {
	case j.answer == yes:
		err = serve.Enable(ctx, quietServe(opts.Serve))
	case leftOver:
		err = serve.Disable(ctx, quietServe(opts.Serve))
	}
	if err != nil {
		j.tell(ctx, report{Step: "failed", Failed: "driving"})
		if j.answer != yes {
			return &failure{"remove the old background service", err.Error(), "Run: mima serve disable"}
		}
		return &failure{"turn on starting agents from the app", err.Error(),
			"The computer is linked and its hooks are added. Run: mima serve enable"}
	}
	done(j.steps())
	j.tell(ctx, report{Step: "connected"})
	return nil
}

var spinner = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

func stepTexts(j *job, team string, shown int, t float64) func(int) []screen.Text {
	return func(int) []screen.Text {
		type row struct{ label, value string }
		rows := []row{{"Computer connected", j.name}}
		for _, tool := range j.tools {
			rows = append(rows, row{tool, "added"})
		}
		driving := "off"
		if j.answer == yes {
			driving = "on"
		}
		rows = append(rows, row{"Start agents from the app", driving})

		all := shown >= len(rows)
		title := "Connecting to " + team
		if all {
			title = "You're connected to " + team
		}
		texts := []screen.Text{{Row: 0, Text: title, Style: screen.Title}}
		for i, r := range rows[:min(shown+1, len(rows))] {
			mark := spinner[int(t*11)%len(spinner)]
			if i < shown {
				mark = "✓"
				texts = append(texts, screen.Text{Row: 2 + i, Col: 33, Text: r.value, Style: screen.Dim})
			}
			texts = append(texts,
				screen.Text{Row: 2 + i, Text: mark, Style: screen.Accent},
				screen.Text{Row: 2 + i, Col: 3, Text: r.label})
		}
		if all {
			texts = append(texts, screen.Text{Row: 3 + len(rows), Text: " Go back to your browser ", Style: screen.Selected})
		}
		return texts
	}
}

// connect runs the job while the screen ticks its steps, one at a time, then stays a moment.
func (d *display) connect(ctx context.Context, timing Timing, j *job, team string) *failure {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	d.said = time.Now()
	d.look.State = screen.Only
	if j.answer == yes {
		d.look.State = screen.Yes
	}
	d.look.Total = j.steps()

	progress := make(chan int, 8)
	ended := make(chan *failure, 1)
	go func() {
		var failed *failure
		// A panic here would end mima with the terminal still in raw mode.
		defer func() {
			if p := recover(); p != nil {
				failed = &failure{"finish the setup", fmt.Sprint(p), "Run: mima status"}
			}
			ended <- failed
		}()
		failed = j.run(ctx, func(n int) { progress <- n })
	}()

	ticker := time.NewTicker(timing.Frame)
	defer ticker.Stop()
	input := d.input
	finished, shown, done := 0, 0, false
	next := time.Now().Add(timing.Step)
	var leave <-chan time.Time
	for {
		select {
		case finished = <-progress:
		case failed := <-ended:
			if failed != nil {
				return failed
			}
			done, finished = true, j.steps()
		case <-leave:
			return nil
		case <-ticker.C:
		case chunk, open := <-input:
			if !open {
				input = nil
				cancel()
				continue
			}
			for _, key := range d.keys.feed(chunk) {
				if key == "\x03" {
					cancel()
				}
				if done && leave != nil {
					return nil
				}
			}
		}
		if shown < finished && !time.Now().Before(next) {
			shown++
			next = time.Now().Add(timing.Step)
		}
		if done && shown >= j.steps() && leave == nil {
			leave = time.After(timing.Done)
		}
		d.look.Done = shown
		d.draw(stepTexts(j, team, shown, time.Since(d.born).Seconds()))
	}
}

// declined shows the screen going dark after a chosen no.
func (d *display) declined(ctx context.Context, timing Timing) {
	d.said = time.Now()
	d.look.State = screen.Declined
	ticker := time.NewTicker(timing.Frame)
	defer ticker.Stop()
	end := time.After(timing.Declined)
	texts := func(int) []screen.Text {
		return []screen.Text{
			{Row: 0, Text: "Nothing was connected", Style: screen.Title},
			{Row: 1, Text: "This computer stays as it was.", Style: screen.Dim},
		}
	}
	for {
		d.draw(texts)
		select {
		case <-ctx.Done():
			return
		case <-end:
			return
		case <-ticker.C:
		}
	}
}
