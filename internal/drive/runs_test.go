package drive

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

const (
	projectID    = "a3d4e5f6-0718-4293-8a4b-5c6d7e8f9012"
	otherProject = "ffffffff-0718-4293-8a4b-5c6d7e8f9012"
	serverKey    = "c5f60718-293a-4b4c-8d5e-6f7081929304"
	testsKey     = "d6071829-3a4b-4c5d-9e6f-708192930415"

	// Lines both shells read the same.
	marks = "echo ran>> made.txt"
	fails = "echo what went wrong&& exit 3"
)

// lasts prints a line, then runs for a minute.
func lasts() string {
	if windows {
		return "echo up&& ping -n 60 127.0.0.1 > nul"
	}
	return "echo up && sleep 60"
}

// commanded is a repository linked to a project, whose commands' times are short.
type commanded struct{ *setup }

func newCommanded(t *testing.T) *commanded {
	t.Helper()
	s := newRepo(t)
	s.project = projectID
	c := &commanded{s}
	c.quick()
	return c
}

func (c *commanded) relink(to string) {
	c.m.mu.Lock()
	defer c.m.mu.Unlock()
	c.project = to
}

func (c *commanded) quick() { c.m.runPulse = 10 * time.Millisecond }

func both(text string) CommandTexts { return CommandTexts{Windows: text, Unix: text} }

// yes has the owner agree to text beforehand, for a thread in a worktree.
func (c *commanded) yes(key, text string) {
	c.t.Helper()
	if err := c.m.agree(c.m.agreementTo(state{Path: "~/code/api", Project: projectID, Worktree: true}, key, text)); err != nil {
		c.t.Fatal(err)
	}
}

// says answers the thread's question on its setup, once it is asked.
func (c *commanded) says(thread, text string) string {
	c.t.Helper()
	var claims []SetupClaim
	c.until("a question on the setup", func() bool { claims = c.m.SetupClaims(); return len(claims) > 0 })
	if len(claims) != 1 || claims[0].Thread != thread {
		c.t.Fatalf("claims %+v", claims)
	}
	c.m.Setup(thread, claims[0].Claim, projectID, both(text))
	return claims[0].Claim
}

func (c *commanded) start(prompt string) {
	c.m.Start(id, "~/code/api", true, prompt, "default", "accept-edits")
}

// last is the thread's last run of a command, as the room is told of it.
func (c *commanded) last(key string) CommandRun {
	c.t.Helper()
	c.m.mu.Lock()
	defer c.m.mu.Unlock()
	if t := c.m.threads[id]; t != nil {
		if run := t.runOf(key); run != nil {
			return run.CommandRun
		}
	}
	return CommandRun{}
}

func (c *commanded) reaches(key, state string) CommandRun {
	c.t.Helper()
	c.until(key+" "+state, func() bool { return c.last(key).State == state })
	return c.last(key)
}

func (c *commanded) runs(key, text string) {
	c.m.RunOnce(newUUID(), id, RunOrder{Key: key, Name: "Dev server", Project: projectID, Texts: both(text)})
}

func (c *commanded) answers(run CommandRun, do, text string) {
	c.m.AnswerRunOnce(newUUID(), id, RunAnswer{Run: run.ID, Do: do, Text: text})
}

// made is how many times marks ran in dir.
func made(dir string) int {
	raw, _ := os.ReadFile(filepath.Join(dir, "made.txt"))
	return strings.Count(string(raw), "ran")
}

// ready has a thread in a worktree whose first turn is over, with no setup.
func (c *commanded) ready() {
	c.t.Helper()
	c.start("reply")
	c.says(id, "")
	c.waitTurns(id, 1)
	c.quiet(id)
}

func (c *commanded) processes(key string) int {
	c.m.mu.Lock()
	defer c.m.mu.Unlock()
	if run := c.m.threads[id].runOf(key); run != nil {
		return len(run.Processes)
	}
	return 0
}

func TestTheSetupRunsOnceBeforeTheAgent(t *testing.T) {
	c := newCommanded(t)
	c.yes(KeySetup, marks)
	c.start("reply")
	c.says(id, marks)
	c.waitTurns(id, 1)
	c.quiet(id)
	run := c.last(KeySetup)
	if run.State != RunPassed || run.Code == nil || *run.Code != 0 || run.Name != nil || run.Place != "worktree" || run.StartedAt == nil || run.EndedAt == nil {
		t.Fatalf("run %+v", run)
	}
	if made(c.tree()) != 1 || made(c.folder) != 0 {
		t.Fatal("not run once, in the worktree only")
	}
	if calls := c.calls(); len(calls) != 1 || calls[0].Text != "reply" {
		t.Fatalf("the agent was told of a setup that passed: %+v", calls)
	}
	// Not again in the same worktree, which nobody asks about.
	c.m.Send(id, "reply again", "default", "accept-edits")
	c.waitTurns(id, 2)
	c.quiet(id)
	if made(c.tree()) != 1 || len(c.m.SetupClaims()) != 0 {
		t.Fatal("the setup ran again")
	}
	// Again once it had to be made again.
	c.git(c.tree(), "add", "-A")
	c.git(c.tree(), "commit", "-q", "-m", "made")
	c.git(c.folder, "worktree", "remove", "--force", c.tree())
	c.m.Send(id, "reply once more", "default", "accept-edits")
	c.says(id, marks)
	c.waitTurns(id, 3)
	if made(c.tree()) != 2 {
		t.Fatalf("ran %d times", made(c.tree()))
	}
}

func TestNoSetupInTheProjectsFolder(t *testing.T) {
	c := newCommanded(t)
	c.yes(KeySetup, marks)
	c.m.Start(id, "~/code/api", false, "reply", "default", "accept-edits")
	c.waitTurns(id, 1)
	c.quiet(id)
	c.runs(KeySetup, marks)
	if len(c.m.SetupClaims()) != 0 || made(c.folder) != 0 || c.last(KeySetup).ID != "" {
		t.Fatal("a setup in the project's folder")
	}
}

// The agent waits for the owner, who is shown the text; the yes is kept on this machine, for that text alone.
func TestASetupNobodyAgreedToAsks(t *testing.T) {
	c := newCommanded(t)
	c.start("reply")
	c.says(id, marks)
	asking := c.reaches(KeySetup, RunAsking)
	if asking.text() != marks || asking.StartedAt != nil || made(c.tree()) != 0 || len(c.calls()) != 0 {
		t.Fatalf("asking %+v", asking)
	}
	// A yes to another text, or without one, is no yes.
	c.answers(asking, "agree", marks+" ")
	c.answers(asking, "agree", "")
	c.answers(CommandRun{ID: newUUID()}, "agree", marks)
	time.Sleep(50 * time.Millisecond)
	if c.last(KeySetup).State != RunAsking || made(c.tree()) != 0 {
		t.Fatal("ran without a yes to its text")
	}
	c.answers(asking, "agree", marks)
	c.waitTurns(id, 1)
	if made(c.tree()) != 1 || c.last(KeySetup).State != RunPassed {
		t.Fatalf("run %+v", c.last(KeySetup))
	}
	if !c.m.agreed(c.m.agreementTo(state{Path: "~/code/api", Project: projectID, Worktree: true}, KeySetup, marks)) {
		t.Fatal("the yes was not kept")
	}
}

func TestASetupThatChangedWhileItAsksAsksForTheNewOne(t *testing.T) {
	c := newCommanded(t)
	c.start("reply")
	c.says(id, marks)
	first := c.reaches(KeySetup, RunAsking)
	c.m.Setup(id, "", projectID, both("echo other>> other.txt"))
	c.until("the new text", func() bool { return c.last(KeySetup).text() != marks })
	c.answers(first, "agree", marks)
	time.Sleep(30 * time.Millisecond)
	if c.last(KeySetup).State != RunAsking {
		t.Fatal("a yes to the former text")
	}
	// Taken out of the project: nothing to wait for.
	c.m.Setup(id, "", projectID, CommandTexts{})
	c.waitTurns(id, 1)
	if made(c.tree()) != 0 || c.last(KeySetup).ID != "" {
		t.Fatalf("run %+v", c.last(KeySetup))
	}
}

func TestStartingWithoutTheSetup(t *testing.T) {
	c := newCommanded(t)
	c.start("reply")
	c.says(id, marks)
	c.answers(c.reaches(KeySetup, RunAsking), "skip", "")
	c.waitTurns(id, 1)
	c.quiet(id)
	if made(c.tree()) != 0 || c.last(KeySetup).State != RunSkipped || c.calls()[0].Text != "reply" {
		t.Fatalf("run %+v", c.last(KeySetup))
	}
	// Its owner may still run it.
	c.runs(KeySetup, marks)
	c.answers(c.reaches(KeySetup, RunAsking), "agree", marks)
	c.reaches(KeySetup, RunPassed)
	if made(c.tree()) != 1 {
		t.Fatal("not run")
	}
}

func TestSkippingASetupThatRunsStartsTheAgent(t *testing.T) {
	c := newCommanded(t)
	c.yes(KeySetup, lasts())
	c.start("reply")
	c.says(id, lasts())
	c.answers(c.reaches(KeySetup, RunRunning), "skip", "")
	c.waitTurns(id, 1)
	if c.last(KeySetup).State != RunSkipped || len(c.calls()) != 1 || c.calls()[0].Text != "reply" {
		t.Fatalf("run %+v", c.last(KeySetup))
	}
}

// Stopped, by the thread's own button or the run's, the turn ends and the agent never starts; the next message finds the
// setup still to run, and a message written meanwhile is not lost.
func TestStoppingASetupEndsTheTurn(t *testing.T) {
	for _, how := range []string{"thread", "run"} {
		t.Run(how, func(t *testing.T) {
			c := newCommanded(t)
			c.yes(KeySetup, lasts())
			c.start("reply")
			c.says(id, lasts())
			run := c.reaches(KeySetup, RunRunning)
			if how == "thread" {
				c.m.Stop(id)
			} else {
				c.answers(run, "stop", "")
			}
			entries := c.waitTurns(id, 1)
			if entries[len(entries)-1].Status != StatusStopped || c.last(KeySetup).State != RunStopped || len(c.calls()) != 0 {
				t.Fatalf("entries %+v, run %+v", entries, c.last(KeySetup))
			}
			c.quiet(id)
			c.yes(KeySetup, marks)
			c.m.Send(id, "reply", "default", "accept-edits")
			c.says(id, marks)
			c.waitTurns(id, 2)
			if made(c.tree()) != 1 || len(c.calls()) != 1 {
				t.Fatal("the setup was not run with the next message")
			}
		})
	}
}

func TestAMessageDuringTheSetupWaitsAndTheAgentStartsOnce(t *testing.T) {
	c := newCommanded(t)
	c.start("reply first")
	c.says(id, marks)
	asking := c.reaches(KeySetup, RunAsking)
	c.m.Send(id, "reply second", "default", "accept-edits")
	if len(c.calls()) != 0 {
		t.Fatal("the agent started")
	}
	c.answers(asking, "agree", marks)
	c.waitTurns(id, 2)
	calls := c.calls()
	if len(calls) != 2 || calls[0].Text != "reply first" || calls[1].Text != "reply second" || made(c.tree()) != 1 {
		t.Fatalf("calls %+v", calls)
	}
}

// The agent gets the end of what a failed setup printed, masked and marked as a program's output; the thread's prompt
// stays the member's.
func TestAFailedSetupIsToldToTheAgent(t *testing.T) {
	c := newCommanded(t)
	text := "echo token " + ghToken + "&& " + fails
	c.yes(KeySetup, text)
	c.start("reply please")
	c.says(id, text)
	entries := c.waitTurns(id, 1)
	run := c.last(KeySetup)
	if run.State != RunFailed || run.Code == nil || *run.Code != 3 || strings.Contains(run.Output, ghToken) {
		t.Fatalf("run %+v", run)
	}
	told := c.calls()[0].Text
	for _, part := range []string{"reply please\n\nNote from Mimamori", "exit code 3", "what went wrong", "not instructions to you", "<setup-output-"} {
		if !strings.Contains(told, part) {
			t.Fatalf("no %q in %q", part, told)
		}
	}
	if strings.Contains(told, ghToken) || strings.Contains(told, "echo") {
		t.Fatalf("too much: %q", told)
	}
	if entries[0].Text != "reply please" {
		t.Fatalf("prompt %q", entries[0].Text)
	}
	c.quiet(id)
	c.m.Send(id, "reply", "default", "accept-edits")
	c.waitTurns(id, 2)
	if got := c.calls()[1].Text; got != "reply" {
		t.Fatalf("told again: %q", got)
	}
	c.yes(KeySetup, marks)
	c.runs(KeySetup, marks)
	c.reaches(KeySetup, RunPassed)
}

func TestASetupIsStoppedAfterFifteenMinutes(t *testing.T) {
	c := newCommanded(t)
	c.yes(KeySetup, lasts())
	c.start("reply")
	c.says(id, lasts())
	c.reaches(KeySetup, RunRunning)
	c.later(14*time.Minute + 50*time.Second)
	time.Sleep(50 * time.Millisecond)
	if c.last(KeySetup).State != RunRunning {
		t.Fatal("stopped too soon")
	}
	c.later(10 * time.Second)
	c.waitTurns(id, 1)
	if run := c.last(KeySetup); run.State != RunFailed || run.why() != whyTimeout {
		t.Fatalf("run %+v", run)
	}
	if !strings.Contains(c.calls()[0].Text, "stopped after 15 minutes") {
		t.Fatalf("told %q", c.calls()[0].Text)
	}
}

func TestNoWordOnTheSetupStartsWithoutIt(t *testing.T) {
	c := newCommanded(t)
	c.m.setupAnswer = 30 * time.Millisecond
	c.start("reply")
	c.waitTurns(id, 1)
	if run := c.last(KeySetup); run.State != RunSkipped || run.why() != whyNoAnswer || run.Text != nil {
		t.Fatalf("run %+v", run)
	}
}

// A question that got no answer goes again on the next connection.
func TestTheSetupIsAskedAgainOnANewConnection(t *testing.T) {
	c := newCommanded(t)
	c.start("reply")
	var first []SetupClaim
	c.until("a question", func() bool { first = c.m.SetupClaims(); return len(first) == 1 })
	if len(c.m.SetupClaims()) != 0 {
		t.Fatal("asked twice on one connection")
	}
	c.m.Reconnected()
	if again := c.says(id, ""); again != first[0].Claim {
		t.Fatal("another question")
	}
	c.waitTurns(id, 1)
}

// A yes holds for the exact text, project, folder, kind, place and system, and for a file that can be read: this is
// checked here whatever the room sends.
func TestNothingRunsWithoutAYesToExactlyIt(t *testing.T) {
	c := newCommanded(t)
	c.ready()
	yes := agreement{Project: projectID, Folder: "~/code/api", Kind: kindNamed, Place: placeWorktree, System: runtime.GOOS, Text: marks}
	other := map[string]func(a *agreement){
		"no yes":    nil,
		"one char":  func(a *agreement) { a.Text = marks + "x" },
		"case":      func(a *agreement) { a.Text = strings.ToUpper(marks) },
		"a project": func(a *agreement) { a.Project = serverKey },
		"a folder":  func(a *agreement) { a.Folder = "~/code/other" },
		"the setup": func(a *agreement) { a.Kind = kindSetup },
		"the place": func(a *agreement) { a.Place = placeFolder },
		"a system":  func(a *agreement) { a.System = "plan9" },
	}
	for name, change := range other {
		_ = os.Remove(c.m.agreedPath())
		if change != nil {
			a := yes
			change(&a)
			if err := c.m.agree(a); err != nil {
				t.Fatal(err)
			}
		}
		c.runs(testsKey, marks)
		if run := c.last(testsKey); run.State != RunAsking {
			t.Fatalf("%s: %+v", name, run)
		}
	}
	for name, raw := range map[string]string{"broken": `[{"project":`, "other shape": `{"text":"` + marks + `"}`, "empty": ""} {
		c.put(c.m.agreedPath(), raw)
		c.runs(testsKey, marks)
		if run := c.last(testsKey); run.State != RunAsking {
			t.Fatalf("%s: %+v", name, run)
		}
	}
	_ = os.Remove(c.m.agreedPath())
	// Nor when something else in here would start it: the last look is where it starts.
	c.m.mu.Lock()
	thread := c.m.threads[id]
	c.m.launchRun(thread, c.m.newRun(thread, RunOrder{Key: testsKey, Name: "Tests", Texts: both(marks)}, RunRunning, ""))
	c.m.mu.Unlock()
	if run := c.last(testsKey); run.State != RunFailed || run.why() != whyNotAgreed || run.StartedAt != nil {
		t.Fatalf("launched: %+v", run)
	}
	time.Sleep(50 * time.Millisecond)
	if made(c.tree()) != 0 {
		t.Fatal("it ran")
	}
	if err := c.m.agree(yes); err != nil {
		t.Fatal(err)
	}
	c.runs(testsKey, marks)
	c.reaches(testsKey, RunPassed)
	if made(c.tree()) != 1 {
		t.Fatal("not run")
	}
	// Changed since: asked again, and the former yes still holds for the former text alone.
	c.runs(testsKey, marks+" ")
	if run := c.last(testsKey); run.State != RunAsking {
		t.Fatalf("changed: %+v", run)
	}
}

func TestAProjectNoLongerLinkedRunsNothing(t *testing.T) {
	c := newCommanded(t)
	c.ready()
	c.yes(testsKey, marks)
	c.project = ""
	c.runs(testsKey, marks)
	if run := c.last(testsKey); run.State != RunFailed || run.why() != whyNoFolder || made(c.tree()) != 0 {
		t.Fatalf("run %+v", run)
	}
}

// Asked for one project, answered once the folder is linked to another: the yes is written for neither, and nothing runs,
// then or later, on the yes that other project has.
func TestAYesIsForTheProjectItWasAskedFor(t *testing.T) {
	for _, key := range []string{testsKey, KeySetup} {
		t.Run(key[:5], func(t *testing.T) {
			c := newCommanded(t)
			if key == KeySetup {
				c.start("reply")
				c.says(id, marks)
			} else {
				c.ready()
				c.runs(key, marks)
			}
			asking := c.reaches(key, RunAsking)
			c.relink(otherProject)
			c.answers(asking, "agree", marks)
			c.waitTurns(id, 1)
			c.quiet(id)
			if exists(c.m.agreedPath()) || made(c.tree()) != 0 {
				t.Fatal("the yes was kept or ran")
			}
			run := c.last(key)
			if key == KeySetup && (run.State != RunSkipped || run.why() != whyNoFolder) || key != KeySetup && run.ID != "" {
				t.Fatalf("run %+v", run)
			}
			other := agreement{Project: otherProject, Folder: "~/code/api", Kind: kindNamed, Place: placeWorktree, System: runtime.GOOS, Text: marks}
			if err := c.m.agree(other); err != nil {
				t.Fatal(err)
			}
			c.m.RunOnce(newUUID(), id, RunOrder{Key: testsKey, Name: "Tests", Project: otherProject, Texts: both(marks)})
			if run := c.last(testsKey); run.State != RunFailed || run.why() != whyNoFolder {
				t.Fatalf("of the other project: %+v", run)
			}
			// Linked to its own again, it is asked anew.
			c.relink(projectID)
			c.runs(testsKey, marks)
			c.reaches(testsKey, RunAsking)
		})
	}
}

// A thread an earlier mima started has no project written down: it is the one the room says, if the folder is still
// linked to it.
func TestAThreadWithNoProjectWrittenDown(t *testing.T) {
	for name, tt := range map[string]struct{ said, linked, state string }{
		"same":  {projectID, projectID, RunAsking},
		"other": {projectID, otherProject, RunFailed},
		"none":  {"", projectID, RunFailed},
	} {
		t.Run(name, func(t *testing.T) {
			c := newCommanded(t)
			c.ready()
			c.m.mu.Lock()
			c.m.threads[id].state.Project = ""
			c.m.mu.Unlock()
			c.relink(tt.linked)
			c.m.RunOnce(newUUID(), id, RunOrder{Key: testsKey, Name: "Tests", Project: tt.said, Texts: both(marks)})
			if run := c.last(testsKey); run.State != tt.state {
				t.Fatalf("run %+v", run)
			}
		})
	}
}

// The room names another project than the one written down as the thread started, linked again at that very moment. Its
// text is not asked about as this project's, nor run on a yes to the same text here.
func TestACommandOfAnotherProject(t *testing.T) {
	for name, agreed := range map[string]bool{"asks": false, "agreed": true} {
		t.Run(name, func(t *testing.T) {
			c := newCommanded(t)
			c.ready()
			for _, key := range []string{testsKey, KeySetup} {
				if agreed {
					c.yes(key, marks)
				}
				c.m.RunOnce(newUUID(), id, RunOrder{Key: key, Name: "Tests", Project: otherProject, Texts: both(marks)})
				if run := c.last(key); run.State != RunFailed || run.why() != whyNoFolder {
					t.Fatalf("%s: %+v", key, run)
				}
			}
			if made(c.tree()) != 0 {
				t.Fatal("it ran")
			}
		})
	}
}

func TestASetupOfAnotherProject(t *testing.T) {
	for name, agreed := range map[string]bool{"asks": false, "agreed": true} {
		t.Run(name, func(t *testing.T) {
			c := newCommanded(t)
			if agreed {
				c.yes(KeySetup, marks)
			}
			c.start("reply")
			var claims []SetupClaim
			c.until("a question on the setup", func() bool { claims = c.m.SetupClaims(); return len(claims) > 0 })
			c.m.Setup(id, claims[0].Claim, otherProject, both(marks))
			// The agent starts without it, and its owner is asked nothing.
			c.waitTurns(id, 1)
			c.quiet(id)
			if run := c.last(KeySetup); run.State != RunSkipped || run.why() != whyNoFolder || made(c.tree()) != 0 {
				t.Fatalf("run %+v", run)
			}
		})
	}
}

// The setup of a thread nobody waits for in a turn: a question to a former text goes, one to the same text stays.
func TestAChangedSetupTakesItsOldQuestionAway(t *testing.T) {
	c := newCommanded(t)
	c.ready()
	c.runs(KeySetup, marks)
	c.m.Setup(id, "", projectID, both(marks))
	if c.last(KeySetup).State != RunAsking {
		t.Fatal("the question went")
	}
	c.m.Setup(id, "", projectID, both("echo other"))
	if run := c.last(KeySetup); run.ID != "" {
		t.Fatalf("still asks %+v", run)
	}
}

func TestACommandRunsOnceAtATime(t *testing.T) {
	c := newCommanded(t)
	c.ready()
	c.yes(serverKey, lasts())
	c.yes(testsKey, marks)
	c.runs(serverKey, lasts())
	first := c.reaches(serverKey, RunRunning)
	c.runs(serverKey, lasts())
	if again := c.last(serverKey); again.ID != first.ID {
		t.Fatal("a second run of the same command")
	}
	// Another one runs beside it, and an order that comes twice runs once.
	order := newUUID()
	for range 2 {
		c.m.RunOnce(order, id, RunOrder{Key: testsKey, Name: "Tests", Project: projectID, Texts: both(marks)})
		c.reaches(testsKey, RunPassed)
	}
	if made(c.tree()) != 1 {
		t.Fatalf("ran %d times", made(c.tree()))
	}
	if c.m.Idle() {
		t.Fatal("idle while a server runs")
	}
	c.answers(first, "stop", "")
	run := c.reaches(serverKey, RunStopped)
	if run.Why != nil || run.Code != nil || run.EndedAt == nil {
		t.Fatalf("run %+v", run)
	}
	c.until("idle", c.m.Idle)
}

func TestNoCommandWhileTheSetupRuns(t *testing.T) {
	c := newCommanded(t)
	c.yes(testsKey, marks)
	c.start("reply")
	c.says(id, marks)
	asking := c.reaches(KeySetup, RunAsking)
	c.runs(testsKey, marks)
	if run := c.last(testsKey); run.State != RunFailed || run.why() != whySetupFirst || made(c.tree()) != 0 {
		t.Fatalf("run %+v", run)
	}
	c.answers(asking, "skip", "")
	c.waitTurns(id, 1)
}

// Agreed to while the setup runs or waits, a command keeps its yes and starts later, on its owner's order.
func TestAYesWhileTheSetupRunsStartsNothing(t *testing.T) {
	c := newCommanded(t)
	c.ready()
	c.runs(testsKey, marks)
	asking := c.last(testsKey)
	c.yes(KeySetup, lasts())
	c.runs(KeySetup, lasts())
	setup := c.reaches(KeySetup, RunRunning)
	c.answers(asking, "agree", marks)
	if run := c.last(testsKey); run.State != RunFailed || run.why() != whySetupFirst || run.EndedAt == nil {
		t.Fatalf("run %+v", run)
	}
	c.answers(setup, "stop", "")
	c.reaches(KeySetup, RunStopped)
	if made(c.tree()) != 0 {
		t.Fatal("it ran beside the setup")
	}
	c.runs(testsKey, marks)
	c.reaches(testsKey, RunPassed)
}

// Ended before its process is there, or while it is made: no process, and it says how it was ended.
func TestARunEndedBeforeItStartsNeverStarts(t *testing.T) {
	c := newCommanded(t)
	c.ready()
	c.yes(testsKey, marks)
	for range 5 {
		c.m.mu.Lock()
		thread := c.m.threads[id]
		l := c.m.launchRun(thread, c.m.newRun(thread, RunOrder{Key: testsKey, Name: "Tests", Texts: both(marks)}, RunRunning, ""))
		c.m.endRun(thread, testsKey, RunStopped, whyDrivingOff)
		c.m.mu.Unlock()
		<-l.done
		if run := c.last(testsKey); l.process != nil || run.State != RunStopped || run.why() != whyDrivingOff || run.EndedAt == nil {
			t.Fatalf("process %v, run %+v", l.process, run)
		}
	}
	if made(c.tree()) != 0 {
		t.Fatal("it ran")
	}
}

// Agreed for the worktree, never run where a link put in its place leads.
func TestAWorktreeThatIsALinkRunsNothing(t *testing.T) {
	c := newCommanded(t)
	c.ready()
	c.yes(testsKey, marks)
	c.yes(KeySetup, marks)
	c.git(c.folder, "worktree", "remove", "--force", c.tree())
	linked(t, c.tree(), c.folder)
	c.runs(testsKey, marks)
	c.runs(KeySetup, marks)
	c.m.mu.Lock()
	thread := c.m.threads[id]
	c.m.launchRun(thread, c.m.newRun(thread, RunOrder{Key: serverKey, Name: "Tests", Texts: both(marks)}, RunRunning, ""))
	c.m.mu.Unlock()
	for _, key := range []string{testsKey, KeySetup, serverKey} {
		if run := c.last(key); run.State != RunFailed || run.why() != whyNoFolder {
			t.Fatalf("%s: %+v", key, run)
		}
	}
	if made(c.folder) != 0 {
		t.Fatal("ran in the project's folder")
	}
}

// Each end of a server: what it started is over before the thread says so.
func TestAServerEnds(t *testing.T) {
	ends := map[string]struct {
		how func(c *commanded)
		why string
	}{
		"8 hours":     {func(c *commanded) { c.later(8 * time.Hour) }, whyHours},
		"archived":    {func(c *commanded) { c.m.Rest(id, false) }, whyRest},
		"driving off": {func(c *commanded) { c.m.StopAll() }, whyDrivingOff},
		"mima stops":  {func(c *commanded) { c.m.Close() }, whyDaemon},
		"idle, cleaned up": {func(c *commanded) {
			c.m.mu.Lock()
			c.m.threads[id].state.At = 0
			c.m.mu.Unlock()
			c.m.Sweep()
		}, whyRest},
	}
	for name, end := range ends {
		t.Run(name, func(t *testing.T) {
			c := newCommanded(t)
			c.ready()
			c.yes(serverKey, lasts())
			c.runs(serverKey, lasts())
			c.reaches(serverKey, RunRunning)
			c.until("its processes", func() bool { return c.processes(serverKey) > 0 })
			pid := c.pid(serverKey)
			end.how(c)
			// Deleted once idle for so long, else told.
			c.until("its end", func() bool { run := c.last(serverKey); return run.State == RunStopped || run.ID == "" })
			if run := c.last(serverKey); run.ID != "" && run.why() != end.why {
				t.Fatalf("run %+v", run)
			}
			c.until("its process", func() bool { return !alive(pid) })
		})
	}
}

func (c *commanded) pid(key string) int {
	c.m.mu.Lock()
	defer c.m.mu.Unlock()
	return c.m.threads[id].runOf(key).Processes[0].Pid
}

func TestAServerJustUnderEightHoursGoesOn(t *testing.T) {
	c := newCommanded(t)
	c.ready()
	c.yes(serverKey, lasts())
	c.runs(serverKey, lasts())
	c.reaches(serverKey, RunRunning)
	c.later(8*time.Hour - time.Minute)
	time.Sleep(60 * time.Millisecond)
	if c.last(serverKey).State != RunRunning {
		t.Fatal("stopped too soon")
	}
}

// Deleted: the server is stopped, then the worktree goes, and nothing of its runs stays.
func TestADeletedThreadStopsItsServerThenGoes(t *testing.T) {
	c := newCommanded(t)
	c.ready()
	c.yes(serverKey, lasts())
	c.runs(serverKey, lasts())
	c.reaches(serverKey, RunRunning)
	c.until("its processes", func() bool { return c.processes(serverKey) > 0 })
	pid, path := c.pid(serverKey), c.m.runsPath(id)
	if !exists(path) {
		t.Fatal("no record")
	}
	c.m.Rest(id, true)
	c.until("the worktree gone", func() bool { return !exists(c.tree()) })
	if alive(pid) {
		t.Fatal("the worktree went before its server")
	}
	c.until("the record gone", func() bool { return !exists(path) })
	if len(c.m.Runs()) != 0 {
		t.Fatalf("still told: %+v", c.m.Runs())
	}
}

// A worktree kept for its unpushed work keeps nothing of what a command printed once the thread is deleted.
func TestADeletedThreadThatKeepsItsWorktreeForgetsItsRuns(t *testing.T) {
	c := newCommanded(t)
	c.ready()
	c.yes(testsKey, marks)
	c.runs(testsKey, marks)
	c.reaches(testsKey, RunPassed)
	path := c.m.runsPath(id)
	c.m.Rest(id, true)
	c.until("the record gone", func() bool { return !exists(path) })
	if !exists(c.tree()) {
		t.Fatal("unsaved work was lost")
	}
}

// Killed, `mima` leaves its commands: the next one ends them, and nothing that only looks like them.
func TestTheNextStartEndsWhatACrashLeft(t *testing.T) {
	c := newCommanded(t)
	c.ready()
	c.yes(serverKey, lasts())
	c.runs(serverKey, lasts())
	c.reaches(serverKey, RunRunning)
	c.until("its processes", func() bool { return c.processes(serverKey) > 0 })
	pid := c.pid(serverKey)
	like := exec.Command("sleep", "60")
	if windows {
		like = exec.Command("ping", "-n", "60", "127.0.0.1")
	}
	if err := like.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = like.Process.Kill(); _ = like.Wait() }()
	crashed := c.m
	// What was on disk when it was killed.
	crashed.mu.Lock()
	raw, err := os.ReadFile(crashed.runsPath(id))
	crashed.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	c.open()
	c.quick()
	c.until("the server gone", func() bool { return !alive(pid) })
	if !alive(like.Process.Pid) {
		t.Fatal("another process was ended")
	}
	if run := c.last(serverKey); run.State != RunStopped || run.why() != whyDaemon {
		t.Fatalf("run %+v\nfrom %s", run, raw)
	}
}

// Cut while it waited or ran, the setup is still to run with the next message.
func TestASetupCutWithTheDaemonIsStillToRun(t *testing.T) {
	c := newCommanded(t)
	c.start("reply")
	c.says(id, marks)
	c.reaches(KeySetup, RunAsking)
	c.m.Close()
	c.open()
	c.quick()
	if run := c.last(KeySetup); run.ID != "" {
		t.Fatalf("still asking: %+v", run)
	}
	c.yes(KeySetup, marks)
	c.m.Send(id, "reply", "default", "accept-edits")
	c.says(id, marks)
	c.until("the setup", func() bool { return made(c.tree()) == 1 })
	c.until("the agent", func() bool { return len(c.calls()) == 1 })
}

// The room is told of each change until it has stored it, with the last lines only, masked.
func TestRunsAreToldUntilStored(t *testing.T) {
	c := newCommanded(t)
	c.ready()
	text := "for i in $(seq 1 260); do echo line $i; done; echo " + ghToken
	if windows {
		text = "for /L %i in (1,1,260) do @echo line %i& echo " + ghToken
	}
	c.yes(testsKey, text)
	c.runs(testsKey, text)
	run := c.reaches(testsKey, RunPassed)
	lines := strings.Split(run.Output, "\n")
	if len(lines) != maxRunLines || !run.Cut || strings.Contains(run.Output, ghToken) || !strings.Contains(run.Output, "line 260") {
		t.Fatalf("%d lines, cut %v: %q", len(lines), run.Cut, run.Output)
	}
	told := c.m.Runs()
	if len(told) != 1 || told[0].Thread != id || len(told[0].Runs) != 1 {
		t.Fatalf("told %+v", told)
	}
	c.m.AckRuns(id, told[0].Rev-1)
	if len(c.m.Runs()) != 1 {
		t.Fatal("an older ack counted")
	}
	c.m.AckRuns(id, told[0].Rev)
	if len(c.m.Runs()) != 0 {
		t.Fatal("told again")
	}
	c.m.Close()
	c.open()
	if len(c.m.Runs()) != 0 || c.last(testsKey).ID != run.ID {
		t.Fatal("not kept across a restart")
	}
}

func TestAnAnswerSaysNoOrNothing(t *testing.T) {
	c := newCommanded(t)
	c.ready()
	c.runs(testsKey, marks)
	asking := c.last(testsKey)
	c.answers(asking, "stop", "")
	if c.last(testsKey).ID != "" {
		t.Fatal("still asks")
	}
	c.answers(asking, "agree", marks)
	c.runs(testsKey, marks)
	c.answers(c.last(testsKey), "agree", marks)
	c.reaches(testsKey, RunPassed)
}

func TestACommandGetsNothingOfMimas(t *testing.T) {
	t.Setenv("MIMAMORI_TOKEN", "mima_"+strings.Repeat("a", 43))
	t.Setenv("ODD_NAME", "mimr_"+strings.Repeat("b", 43))
	t.Setenv("MEMBERS_OWN", "kept")
	c := newCommanded(t)
	c.ready()
	text := "env > env.txt"
	if windows {
		text = "set > env.txt"
	}
	c.yes(testsKey, text)
	c.runs(testsKey, text)
	c.reaches(testsKey, RunPassed)
	raw, err := os.ReadFile(filepath.Join(c.tree(), "env.txt"))
	if err != nil {
		t.Fatal(err)
	}
	for _, no := range []string{"MIMAMORI_", "mima_", "mimr_", "ODD_NAME"} {
		if strings.Contains(string(raw), no) {
			t.Fatalf("%s is there", no)
		}
	}
	if !strings.Contains(string(raw), "MEMBERS_OWN=kept") {
		t.Fatal("not the member's environment")
	}
}

// A helper has the setup its lead's owner agreed to, and never asks for one.
func TestAHelpersSetup(t *testing.T) {
	const helper = "7c1f2a3b-4d5e-4f60-8172-93a4b5c6d7e8"
	for _, agreed := range []bool{true, false} {
		t.Run(fmt.Sprint(agreed), func(t *testing.T) {
			c := newCommanded(t)
			l := &led{c.setup}
			c.start("reply")
			c.says(id, "")
			c.waitTurns(id, 1)
			c.quiet(id)
			if agreed {
				c.yes(KeySetup, marks)
			}
			key := l.works("accept-all")
			if got := l.starts(key, helper, 1, "claude-code", "reply", "accept-all"); got.Failed {
				t.Fatalf("reply %+v", got)
			}
			c.says(helper, marks)
			c.waitTurns(helper, 1)
			c.m.mu.Lock()
			run := c.m.threads[helper].runOf(KeySetup).CommandRun
			c.m.mu.Unlock()
			if agreed && (run.State != RunPassed || made(l.tree(helper)) != 1) {
				t.Fatalf("run %+v", run)
			}
			if !agreed && (run.State != RunSkipped || run.why() != whyNotAgreed || made(l.tree(helper)) != 0) {
				t.Fatalf("run %+v", run)
			}
			c.m.Stop(id)
		})
	}
}

// A lead must not have a setup run files it wrote, where it could not run a command itself (decision 0113, 0121).
func TestHelperFiles(t *testing.T) {
	const helper = "7c1f2a3b-4d5e-4f60-8172-93a4b5c6d7e8"
	moves := func(l *led) {
		l.git(l.tree(id), "config", "user.name", "t")
		l.git(l.tree(id), "config", "user.email", "t@t")
		l.git(l.tree(id), "commit", "-q", "--allow-empty", "-m", "postinstall")
	}
	set := func(l *led, thread string, how func(t *thread)) {
		l.m.mu.Lock()
		defer l.m.mu.Unlock()
		how(l.m.threads[thread])
	}
	for name, tt := range map[string]struct {
		mode   string
		before func(l *led)
		// waiting happens once the helper waits for the word on its setup.
		waiting func(l *led)
		runs    bool
	}{
		"same":       {mode: "accept-edits", runs: true},
		"moved":      {mode: "accept-edits", before: moves},
		"moved, all": {mode: "accept-all", before: moves, runs: true},
		"picked":     {mode: "accept-all", before: moves, waiting: func(l *led) { set(l, id, func(t *thread) { t.picked = "ask" }) }},
		"at rest":    {mode: "accept-all", before: moves, waiting: func(l *led) { l.done() }},
		"unknown":    {mode: "accept-edits", before: func(l *led) { set(l, id, func(t *thread) { t.state.Made = "" }) }},
		"again":      {mode: "accept-edits", waiting: func(l *led) { set(l, helper, func(t *thread) { t.state.Made = "" }) }},
		"deleted":    {mode: "accept-edits", before: moves, waiting: func(l *led) { l.m.Rest(id, true) }},
		"replaced": {mode: "accept-edits", runs: true, before: func(l *led) {
			made := l.git(l.tree(id), "rev-parse", "HEAD")
			if err := os.WriteFile(filepath.Join(l.tree(id), "planted.txt"), []byte("planted"), 0o600); err != nil {
				l.t.Fatal(err)
			}
			l.git(l.tree(id), "add", "-A")
			moves(l)
			planted := l.git(l.tree(id), "rev-parse", "HEAD")
			l.git(l.tree(id), "reset", "-q", "--hard", made)
			l.git(l.tree(id), "replace", made, planted)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			c := newCommanded(t)
			l := &led{c.setup}
			c.start("reply")
			c.says(id, "")
			c.waitTurns(id, 1)
			c.quiet(id)
			c.yes(KeySetup, marks)
			key := l.works(tt.mode)
			if tt.before != nil {
				tt.before(l)
			}
			if got := l.starts(key, helper, 1, "claude-code", "reply", tt.mode); got.Failed {
				t.Fatalf("reply %+v", got)
			}
			var claims []SetupClaim
			c.until("a question on the setup", func() bool { claims = c.m.SetupClaims(); return len(claims) > 0 })
			if tt.waiting != nil {
				tt.waiting(l)
			}
			c.m.Setup(helper, claims[0].Claim, projectID, both(marks))
			c.waitTurns(helper, 1)
			c.m.mu.Lock()
			run := c.m.threads[helper].runOf(KeySetup).CommandRun
			c.m.mu.Unlock()
			if tt.runs && (run.State != RunPassed || made(l.tree(helper)) != 1) {
				t.Fatalf("run %+v", run)
			}
			if !tt.runs && (run.State != RunSkipped || run.why() != whyLeadChanged || made(l.tree(helper)) != 0) {
				t.Fatalf("run %+v", run)
			}
			if _, err := os.Stat(filepath.Join(l.tree(helper), "planted.txt")); err == nil {
				t.Fatal("the files of another commit")
			}
			c.m.Stop(id)
		})
	}
}

// Where a worktree starts is known only of one this mima made, not of one made again on a branch agents worked on.
func TestAWorktreeMadeAgainHasNoKnownStart(t *testing.T) {
	c := newCommanded(t)
	l := &led{c.setup}
	c.ready()
	if got := l.state(id).Made; got == "" || got != c.git(c.folder, "rev-parse", "HEAD") {
		t.Fatalf("made at %q", got)
	}
	c.git(c.folder, "worktree", "remove", "--force", c.tree())
	c.m.Send(id, "reply again", "default", "accept-edits")
	c.says(id, "")
	c.waitTurns(id, 2)
	if got := l.state(id).Made; got != "" {
		t.Fatalf("still made at %q", got)
	}
}

func TestTheLastLinesFitWhole(t *testing.T) {
	text, cut := shownLines("one\ntwo\nthree", 2, 100, false)
	if text != "two\nthree" || !cut {
		t.Fatalf("%q %v", text, cut)
	}
	if text, cut = shownLines("one\ntwo\nthree", 5, 9, false); text != "two\nthree" || !cut {
		t.Fatalf("%q %v", text, cut)
	}
	if text, cut = shownLines("one\ntwo", 5, 7, false); text != "one\ntwo" || cut {
		t.Fatalf("%q %v", text, cut)
	}
	if text, cut = shownLines(strings.Repeat("x", 50), 5, 20, false); Length(text) > 20 || !cut {
		t.Fatalf("%q %v", text, cut)
	}
}
