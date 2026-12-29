package drive

import (
	"cmp"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

const (
	orderID   = "7c2b8d4e-1a63-4f5b-9e07-3d6f1c8a5b24"
	orderTwo  = "9a4c1b7e-5d28-4e6f-8c31-0b7a2e9d6f58"
	continues = "Continue where you stopped."
)

// resetsAt is the reset the fakes give: 17:00, three hours or so after the tests' clock.
var resetsAt = time.Date(2026, 12, 16, 17, 0, 0, 0, time.UTC)

// playLimit is what Claude Code says at a usage limit: the documented rate_limit_event, its own words, a failed result.
func playLimit(scenario string) int {
	say := func(v string) { fmt.Println(v) }
	event := func(info string) {
		say(`{"type":"rate_limit_event","rate_limit_info":{` + info + `},"uuid":"u","session_id":"x"}`)
	}
	// What must not leave says so.
	at := cmp.Or(os.Getenv("MIMA_FAKE_RESETS"), fmt.Sprint(resetsAt.Unix()))
	info := `"status":"rejected","rateLimitType":"SECRET_five_hour","utilization":1.01`
	reply := `{"type":"assistant","message":{"model":"claude-sonnet-5-5","content":[{"type":"text","text":"All good."}]}}`
	switch scenario {
	case "limit-unmarked":
		event(info + `,"resetsAt":` + at)
		say(`{"type":"assistant","message":{"model":"<synthetic>","content":[{"type":"text","text":"You've hit your SECRET limit, resets 6pm"}]}}`)
		say(`{"type":"result","subtype":"success","is_error":true,"result":"You've hit your SECRET limit, resets 6pm"}`)
		return 1
	case "limit-passed":
		// Rejected, and yet the turn went on, as with credits that take over. Then something else ends it.
		event(info + `,"resetsAt":` + at)
		say(reply)
		say(`{"type":"assistant","error":"server_error","message":{"model":"<synthetic>","content":[{"type":"text","text":"API Error: 500"}]}}`)
		say(`{"type":"result","subtype":"success","is_error":true,"result":"API Error: 500"}`)
		return 1
	case "limit-other":
		event(info + `,"resetsAt":` + at)
		say(`{"type":"assistant","error":"server_error","message":{"model":"<synthetic>","content":[{"type":"text","text":"API Error: 500"}]}}`)
		say(`{"type":"result","subtype":"success","is_error":true,"result":"API Error: 500"}`)
		return 1
	case "limit-late":
		// Went on, then refused after all.
		event(info + `,"resetsAt":` + at)
		say(reply)
	case "limit":
		event(info + `,"resetsAt":` + at)
	case "limit-credits":
		event(info + `,"errorCode":"credits_required","resetsAt":` + at)
	case "limit-unsaid":
		event(info)
	case "limit-odd":
		event(info + `,"resetsAt":` + at + `000`)
	case "limit-lifted":
		event(info + `,"resetsAt":` + at)
		say(`{"type":"assistant","error":"rate_limit","message":{"model":"<synthetic>","content":[{"type":"text","text":"You've hit your SECRET limit, resets 6pm"}]}}`)
		event(`"status":"allowed"`)
		say(`{"type":"assistant","message":{"model":"claude-sonnet-5-5","content":[{"type":"text","text":"All good."}]}}`)
		say(`{"type":"result","subtype":"success","is_error":false,"result":"ok"}`)
		return 0
	}
	say(`{"type":"assistant","error":"rate_limit","message":{"model":"<synthetic>","content":[{"type":"text","text":"You've hit your SECRET limit, resets 6pm"}]}}`)
	say(`{"type":"result","subtype":"success","is_error":true,"result":"You've hit your SECRET limit, resets 6pm"}`)
	return 1
}

// limited is what Codex says at a usage limit.
func (f *fakeCodex) limited(scenario string) {
	window := func(used int, at time.Time) string {
		return fmt.Sprintf(`{"usedPercent":%d,"windowDurationMins":300,"resetsAt":%d}`, used, at.Unix())
	}
	limits := func(primary, secondary string) {
		f.notify("account/rateLimits/updated", `{"rateLimits":{"limitId":"codex","planType":"SECRET","primary":`+primary+`,"secondary":`+secondary+`}}`)
	}
	limits(window(99, resetsAt.Add(-time.Hour)), "null")
	switch scenario {
	case "limit":
		limits(window(100, resetsAt), window(40, resetsAt.Add(72*time.Hour)))
	case "limit-both":
		limits(window(100, resetsAt), window(100, resetsAt.Add(72*time.Hour)))
	case "limit-open":
		limits(window(80, resetsAt), "null")
	case "limit-unsaid":
		limits(`{"usedPercent":100}`, "null")
	case "limit-91-premium", "limit-100-premium":
		// The first real limit (2026-12-29, Codex 0.180.0): the last update before the failure was another limitId's, with
		// no window at all.
		used := 91
		if scenario == "limit-100-premium" {
			used = 100
		}
		limits(window(used, resetsAt), "null")
		f.notify("account/rateLimits/updated", `{"rateLimits":{"limitId":"premium","limitName":null,"planType":"SECRET","primary":null,"secondary":null,"credits":null}}`)
	}
	f.notify("turn/completed", `{"threadId":"`+codexThreadID+`","turn":{"id":"turn-1","status":"failed","error":{"message":"You've hit your SECRET limit.","codexErrorInfo":"usageLimitExceeded"},"items":[]}}`)
}

// stoppedByLimit checks the turn that hit the limit says nothing of it, and what the room is told beside.
func (s *setup) stoppedByLimit(entries []Entry, resets time.Time) {
	s.t.Helper()
	// What its agent's other failures say too: a reader of the thread can't tell this one apart.
	s.m.mu.Lock()
	words := s.m.driver(s.m.threads[id]).noResult()
	s.m.mu.Unlock()
	failedWith(s.t, entries, words)
	s.quiet(id)
	// The prompt is the test's own words.
	raw, _ := json.Marshal(entries[1:])
	if text := string(raw); strings.Contains(text, "SECRET") || strings.Contains(text, "limit") || strings.Contains(text, "reset") {
		s.t.Errorf("the entries tell the limit: %s", text)
	}
	got := s.m.Limits()
	if len(got) != 1 || got[0].Thread != id || got[0].Rev != 1 || got[0].Turn != len(entries)-1 || !got[0].Resets.Equal(resets) || got[0].Order != "" {
		s.t.Errorf("limits %+v, want turn %d, resets %v", got, len(entries)-1, resets)
	}
}

func TestClaudeSaysItsLimit(t *testing.T) {
	for prompt, resets := range map[string]time.Time{
		"limit": resetsAt, "limit-unmarked": resetsAt, "limit-late": resetsAt,
		// Credits to buy, no time, or one that makes no sense: a limit nobody knows the reset of.
		"limit-credits": {}, "limit-unsaid": {}, "limit-odd": {},
	} {
		t.Run(prompt, func(t *testing.T) {
			s := newSetup(t)
			s.m.Start(id, "~/code/api", false, prompt, "default", "ask")
			s.stoppedByLimit(s.waitTurns(id, 1), resets)
		})
	}
}

// A limit that let the turn go on, and a refusal that is no plan's limit: today's entries.
func TestWhatIsNoLimitOfThePlan(t *testing.T) {
	s := newSetup(t)
	s.m.Start(id, "~/code/api", false, "limit-lifted", "default", "ask")
	if entries := s.waitTurns(id, 1); kinds(entries) != "prompt,text,turn" || lastOf(entries).Status != StatusDone {
		t.Errorf("entries %+v", entries)
	}
	s.m.Send(id, "limit-server", "default", "ask")
	entries := s.waitTurns(id, 2)
	if kinds(entries) != "prompt,text,turn,prompt,text,turn" {
		t.Errorf("entries %+v", entries)
	}
	failedWith(t, entries, "You've hit your SECRET limit, resets 6pm")
	s.quiet(id)
	if got := s.m.Limits(); len(got) != 0 {
		t.Errorf("limits %+v", got)
	}
}

// The limit is the failure that ended the turn, not one said earlier in it.
func TestALimitThatEndedNothing(t *testing.T) {
	for prompt, want := range map[string]string{"limit-passed": "prompt,text,text,turn", "limit-other": "prompt,text,turn"} {
		t.Run(prompt, func(t *testing.T) {
			s := newSetup(t)
			s.m.Start(id, "~/code/api", false, prompt, "default", "ask")
			entries := s.waitTurns(id, 1)
			if kinds(entries) != want {
				t.Errorf("entries %+v, want %s", entries, want)
			}
			failedWith(t, entries, "API Error: 500")
			s.quiet(id)
			if got := s.m.Limits(); len(got) != 0 {
				t.Errorf("limits %+v", got)
			}
		})
	}
}

func TestCodexSaysItsLimit(t *testing.T) {
	for prompt, resets := range map[string]time.Time{
		"limit": resetsAt,
		// Both windows used up: the later one.
		"limit-both": resetsAt.Add(72 * time.Hour),
		// No window is used up, as for a limit on credits, or no time given.
		"limit-open": {}, "limit-unsaid": {},
	} {
		t.Run(prompt, func(t *testing.T) {
			s := newCodexSetup(t)
			s.startCodex(prompt, "ask")
			s.stoppedByLimit(s.waitTurns(id, 1), resets)
		})
	}
}

// Grok says its limit, not when it resets. An agent that says nothing we can use keeps its own message: see
// TestFailedTurns, TestCodexTurnsThatFail and the other drivers' failures.
func TestGrokSaysItsLimitWithoutAReset(t *testing.T) {
	s := newGrokSetup(t)
	s.startGrok("limit", "ask")
	s.stoppedByLimit(s.waitTurns(id, 1), time.Time{})
}

// limit starts a thread that reaches the limit, and plans its resume.
func (s *setup) limit(thread, order string) {
	s.t.Helper()
	s.m.Start(thread, "~/code/api", false, "limit", "default", "ask")
	s.waitTurns(thread, 1)
	s.quiet(thread)
	s.plan(thread, order)
}

func (s *setup) plan(thread, order string) {
	s.m.ResumeOnce("", thread, ResumeOrder{Order: order, On: true})
}

func (s *setup) limitOf(thread string) *limitState {
	s.m.mu.Lock()
	defer s.m.mu.Unlock()
	return s.m.threads[thread].state.Limit
}

func (s *setup) at(when time.Time) { s.later(when.Sub(s.m.opts.Now())) }

// askedFor looks for what is due, and checks the orders the room is asked about.
func (s *setup) askedFor(want ...string) {
	s.t.Helper()
	s.m.LookResumes()
	var got []string
	for _, c := range s.m.ResumeClaims() {
		got = append(got, c.Order)
	}
	if !slices.Equal(got, want) {
		s.t.Fatalf("asked for %v, want %v (%+v)", got, want, s.m.Limits())
	}
}

func (s *setup) allow(thread, order, text string) {
	s.m.AllowResume(thread, ResumeGo{Order: order, OK: true, Text: text, Model: "default", Mode: "ask"})
}

// prompted checks the texts and marks of the thread's turns, in order.
func (s *setup) prompted(thread string, want ...string) {
	s.t.Helper()
	var got []string
	for _, e := range s.m.Pending() {
		if e.Thread == thread && e.Entry.Kind == KindPrompt {
			text := e.Entry.Text
			if e.Entry.Resume {
				text = "resumed: " + text
			}
			got = append(got, text)
		}
	}
	if !slices.Equal(got, want) {
		s.t.Errorf("prompts %q, want %q", got, want)
	}
}

func TestAThreadResumesOnceOneMinuteAfterItsReset(t *testing.T) {
	s := newSetup(t)
	s.limit(id, orderID)
	s.at(resetsAt.Add(59 * time.Second))
	s.askedFor()
	s.later(time.Second)
	s.askedFor(orderID)
	// Asked once.
	s.askedFor()
	if n := len(s.calls()); n != 1 {
		t.Fatalf("claude ran before the room's answer: %d runs", n)
	}
	// Another order's answer starts nothing.
	s.allow(id, orderTwo, continues)
	s.allow(id, orderID, "slow go")
	s.allow(id, orderID, "slow go")
	s.waitTurns(id, 2)
	s.quiet(id)
	s.prompted(id, "limit", "resumed: slow go")
	if s.limitOf(id) != nil {
		t.Error("the limit outlives the turn")
	}
	s.later(time.Hour)
	s.askedFor()
	if n := len(s.calls()); n != 2 {
		t.Errorf("%d runs, want 2", n)
	}
}

// No answer, or a no: nothing starts, and the room is asked again later.
func TestAResumeNeedsAYes(t *testing.T) {
	s := newSetup(t)
	s.limit(id, orderID)
	s.at(resetsAt.Add(resumeAfter))
	s.askedFor(orderID)
	s.later(30 * time.Second)
	s.askedFor()
	s.later(31 * time.Second)
	s.askedFor(orderID)
	s.m.AllowResume(id, ResumeGo{Order: orderID})
	s.askedFor()
	s.later(claimLost)
	s.askedFor(orderID)
	// A connection lost forgets the question.
	s.m.Reconnected()
	s.allow(id, orderID, "slow go")
	s.askedFor(orderID)
	if n := len(s.calls()); n != 1 {
		t.Errorf("claude ran without a yes: %d runs", n)
	}
	s.prompted(id, "limit")
}

// What waited is sent at the reset, in order, in the modes they had or a stricter one, and across a restart.
func TestTheWaitingMessagesAreSentAtTheReset(t *testing.T) {
	s := newSetup(t)
	s.m.Start(id, "~/code/api", false, "slow", "default", "ask")
	s.m.Send(id, "limit", "default", "ask")
	s.m.Send(id, "slow one", "default", "accept-edits")
	s.m.Send(id, "slow two", "default", "plan")
	s.waitTurns(id, 2)
	s.quiet(id)
	s.prompted(id, "slow", "limit")
	s.plan(id, orderID)
	s.m.Close()
	s.open()
	s.quiet(id)
	s.at(resetsAt.Add(time.Hour))
	s.askedFor(orderID)
	s.allow(id, orderID, continues)
	s.waitTurns(id, 4)
	s.prompted(id, "slow", "limit", "resumed: slow one", "slow two")
	if first, second := s.waitEntry(KindPrompt, 3).Mode, s.waitEntry(KindPrompt, 4).Mode; first != "ask" || second != "plan" {
		t.Errorf("modes %s, %s", first, second)
	}
}

// What was kept leaves the disk one message at a time, as its turn starts: a daemon that ends meanwhile loses none.
func TestAKeptMessageOutlivesTheDaemon(t *testing.T) {
	for name, start := range map[string]func(s *setup){
		"resumed": func(s *setup) {
			s.plan(id, orderID)
			s.at(resetsAt.Add(resumeAfter))
			s.askedFor(orderID)
			s.allow(id, orderID, continues)
		},
		"after a message": func(s *setup) { s.m.At("").SendOnce(cmdN, id, "slow mine", "default", "ask") },
	} {
		t.Run(name, func(t *testing.T) {
			s := newSetup(t)
			s.m.Start(id, "~/code/api", false, "slow", "default", "ask")
			s.m.At("").SendOnce(watchID, id, "limit", "default", "ask")
			s.m.At("").SendOnce(msgA, id, "sleep", "default", "ask")
			s.m.At("").SendOnce(msgB, id, "slow kept", "default", "accept-edits")
			s.waitTurns(id, 2)
			s.quiet(id)
			start(s)
			s.until("the first one kept runs", func() bool { return len(s.calls()) == 3 })
			// Its owner is stricter while it waits: so is what is kept.
			s.m.Mode(id, "plan")
			s.m.Close()
			s.open()
			s.waitTurns(id, 3)
			s.quiet(id)
			// Come again, it runs once, and what waited goes before a new message.
			s.m.At("").SendOnce(msgB, id, "slow kept", "default", "accept-edits")
			s.quiet(id)
			s.m.At("").SendOnce(otherID, id, "slow next", "default", "ask")
			s.waitTurns(id, 5)
			s.quiet(id)
			first := "sleep"
			if name == "resumed" {
				first = "resumed: sleep"
			}
			s.prompted(id, "slow", "limit", first, "slow kept", "slow next")
			if got := s.waitEntry(KindPrompt, 4).Mode; got != "plan" {
				t.Errorf("kept in the mode %s", got)
			}
			s.m.mu.Lock()
			defer s.m.mu.Unlock()
			if left := s.m.threads[id].state.Parked; len(left) != 0 {
				t.Errorf("still kept: %+v", left)
			}
		})
	}
}

// Dropped by a stop, the kept ones do not come back.
func TestAStopDropsWhatIsKept(t *testing.T) {
	s := newSetup(t)
	s.m.Start(id, "~/code/api", false, "slow", "default", "ask")
	s.m.Send(id, "limit", "default", "ask")
	s.m.Send(id, "sleep", "default", "ask")
	s.m.Send(id, "slow kept", "default", "ask")
	s.waitTurns(id, 2)
	s.quiet(id)
	s.m.Send(id, "slow mine", "default", "ask")
	s.until("the first one kept runs", func() bool { return len(s.calls()) == 3 })
	s.m.Stop(id)
	s.waitTurns(id, 3)
	s.m.Close()
	s.open()
	s.quiet(id)
	s.m.Send(id, "slow after", "default", "ask")
	s.waitTurns(id, 4)
	s.quiet(id)
	s.prompted(id, "slow", "limit", "sleep", "slow after")
}

// The limit reached again by the first one kept: the others are kept still, once.
func TestALimitReachedAgainKeepsTheRest(t *testing.T) {
	s := newSetup(t)
	s.m.Start(id, "~/code/api", false, "slow", "default", "ask")
	for _, text := range []string{"limit", "limit two", "slow three", "slow four"} {
		s.m.Send(id, text, "default", "ask")
	}
	s.waitTurns(id, 2)
	s.quiet(id)
	s.m.Send(id, "slow five", "default", "ask")
	s.waitTurns(id, 3)
	s.quiet(id)
	var texts []string
	s.m.mu.Lock()
	for _, p := range s.m.threads[id].state.Parked {
		texts = append(texts, p.Text)
	}
	s.m.mu.Unlock()
	if want := []string{"slow three", "slow four", "slow five"}; !slices.Equal(texts, want) {
		t.Errorf("kept %q, want %q", texts, want)
	}
}

// A message sent now that could not go in is kept with the others, first among them, and its page still knows it by its id.
func TestAMessageSentNowIsKeptOverTheLimit(t *testing.T) {
	s := newSetup(t)
	const now = "/compact"
	s.m.Start(id, "~/code/api", false, "limit-paused", "sonnet", "ask")
	s.waitFor(id, KindTool)
	s.m.At("").SendOnce(msgB, id, "slow later", "sonnet", "ask")
	s.steer(msgA, id, now)
	if err := os.WriteFile(os.Getenv("MIMA_FAKE_CLAUDE")+".end", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	s.waitTurns(id, 1)
	s.quiet(id)
	s.plan(id, orderID)
	s.m.Close()
	s.open()
	s.quiet(id)
	// Come again after the restart, they are taken already.
	s.m.At("").SendOnce(msgB, id, "slow later", "sonnet", "ask")
	s.steer(msgA, id, now)
	s.at(resetsAt.Add(resumeAfter))
	s.askedFor(orderID)
	s.allow(id, orderID, continues)
	s.waitTurns(id, 3)
	s.prompted(id, "limit-paused", "resumed: "+now, "slow later")
	if got := s.waitEntry(KindPrompt, 2).Message; got != msgA {
		t.Errorf("the message sent now is known by %q", got)
	}
	if got := s.waitEntry(KindPrompt, 3).Message; got != "" {
		t.Errorf("the waiting message is known by %q", got)
	}
}

// A message the agent took in its last words meets the same limit: one turn, said once, and nothing of the limit.
func TestAMessageTakenAtTheLimitEndsWithIt(t *testing.T) {
	s := newSetup(t)
	s.m.Start(id, "~/code/api", false, "limited-steered", "sonnet", "ask")
	s.waitFor(id, KindTool)
	s.steer(msgA, id, "and this")
	entries := s.waitTurns(id, 1)
	s.quiet(id)
	if got, want := shape(entries), "prompt(limited-steered) tool tool-result prompt:during(and this) turn:failed"; got != want {
		t.Fatalf("entries %s\nwant %s", got, want)
	}
	s.stoppedByLimit(entries, resetsAt)
}

// A turn that runs, or a message on its way in, keeps a yes from starting anything.
func TestAResumeWaitsForWhatRuns(t *testing.T) {
	s := newSetup(t)
	s.limit(id, orderID)
	s.at(resetsAt.Add(resumeAfter))
	s.askedFor(orderID)
	s.m.At("").SteerOnce(msgA, id, "slow mine", "default", "ask")
	s.allow(id, orderID, continues)
	s.waitTurns(id, 2)
	s.quiet(id)
	s.prompted(id, "limit", "slow mine")
	s.askedFor()
}

// Without a known reset nothing can be planned, and what waits is tried as before.
func TestAnUnknownResetPlansNothing(t *testing.T) {
	s := newSetup(t)
	s.m.Start(id, "~/code/api", false, "slow", "default", "ask")
	s.m.Send(id, "limit-unsaid", "default", "ask")
	s.m.Send(id, "limit-unsaid again", "default", "ask")
	s.waitTurns(id, 3)
	s.quiet(id)
	s.prompted(id, "slow", "limit-unsaid", "limit-unsaid again")
	s.plan(id, orderID)
	if got := s.m.Limits(); len(got) != 1 || got[0].Order != orderID || got[0].Why != resumeLost {
		t.Errorf("limits %+v", got)
	}
	s.later(24 * time.Hour)
	s.askedFor()
}

func TestSeveralThreadsResumeOneAfterTheOther(t *testing.T) {
	s := newSetup(t)
	// Stopped in this order, whatever their ids.
	threads := []string{otherID, id, thirdID}
	orders := []string{orderTwo, orderID, watchID}
	for i := range threads {
		s.limit(threads[i], orders[i])
		s.later(time.Minute)
	}
	s.at(resetsAt.Add(resumeAfter))
	s.askedFor(orders[0])
	s.allow(threads[0], orders[0], "sleep")
	s.until("the first runs", func() bool { return len(s.calls()) == 4 })
	s.later(10 * time.Minute)
	s.askedFor()
	s.m.Stop(threads[0])
	s.waitTurns(threads[0], 2)
	s.quiet(threads[0])
	s.askedFor(orders[1])
	// One that waits for its owner lets the next one go.
	s.allow(threads[1], orders[1], "ask")
	s.waitEntry(KindApproval, 1)
	s.askedFor(orders[2])
	s.allow(threads[2], orders[2], "slow go")
	s.waitTurns(threads[2], 2)
}

// The limit comes back: the ones that were due stop, with the new reset, and can be planned again.
func TestALimitThatComesBackStopsTheOthers(t *testing.T) {
	s := newSetup(t)
	s.limit(id, orderID)
	s.later(time.Minute)
	s.limit(otherID, orderTwo)
	s.at(resetsAt.Add(resumeAfter))
	s.askedFor(orderID)
	next := resetsAt.Add(5 * time.Hour)
	t.Setenv("MIMA_FAKE_RESETS", fmt.Sprint(next.Unix()))
	s.allow(id, orderID, "limit again")
	s.waitTurns(id, 2)
	s.quiet(id)
	var back LimitReport
	for _, r := range s.m.Limits() {
		if r.Thread == otherID {
			back = r
		}
	}
	if back.Order != orderTwo || back.Why != resumeBack || !back.Resets.Equal(next) || back.Turn != 1 || back.Rev != 2 {
		t.Errorf("the other thread's report %+v", back)
	}
	s.later(10 * time.Minute)
	s.askedFor()
	s.plan(otherID, watchID)
	s.askedFor()
	s.at(next.Add(resumeAfter))
	s.askedFor(watchID)
}

func TestAMachineThatWasOffResumesWithinTwelveHours(t *testing.T) {
	for name, off := range map[string]time.Duration{"in time": resumeWithin - time.Second, "too late": resumeWithin} {
		t.Run(name, func(t *testing.T) {
			s := newSetup(t)
			s.limit(id, orderID)
			s.m.Close()
			s.at(resetsAt.Add(off))
			s.open()
			s.quiet(id)
			if name == "in time" {
				s.askedFor(orderID)
				return
			}
			s.askedFor()
			if got := s.m.Limits(); len(got) != 1 || got[0].Order != orderID || got[0].Why != resumeExpired {
				t.Errorf("limits %+v", got)
			}
			s.askedFor()
		})
	}
}

// Whatever ends an order on the machine: nothing is asked, and nothing starts, even with the room's yes on its way.
func TestWhatEndsAnOrder(t *testing.T) {
	cancel := func(s *setup) { s.m.ResumeOnce("", id, ResumeOrder{Order: orderID}) }
	for name, end := range map[string]func(s *setup){
		"cancelled":          cancel,
		"cancelled in claim": func(s *setup) { s.askedFor(orderID); cancel(s) },
		"stopped":            func(s *setup) { s.m.Stop(id) },
		"archived":           func(s *setup) { s.m.Rest(id, false) },
		"deleted":            func(s *setup) { s.m.Rest(id, true) },
		"driving off":        func(s *setup) { s.m.StopAll() },
		"a team rule":        func(s *setup) { s.m.Rule(id, &Rules{Agents: []string{AgentCodex}}) },
	} {
		t.Run(name, func(t *testing.T) {
			s := newSetup(t)
			s.limit(id, orderID)
			s.at(resetsAt.Add(resumeAfter))
			end(s)
			s.askedFor()
			s.allow(id, orderID, continues)
			s.quiet(id)
			if n := len(s.calls()); n != 1 {
				t.Errorf("claude ran: %d runs", n)
			}
		})
	}
}

// The end of an older order leaves the one that replaced it, and a command sent again changes nothing.
func TestAnOlderOrdersEndChangesNothing(t *testing.T) {
	s := newSetup(t)
	s.limit(id, orderID)
	s.m.ResumeOnce(watchID, id, ResumeOrder{Order: orderTwo, On: true})
	s.m.ResumeOnce("", id, ResumeOrder{Order: orderID})
	s.at(resetsAt.Add(resumeAfter))
	s.askedFor(orderTwo)
	s.m.ResumeOnce("", id, ResumeOrder{Order: orderTwo})
	s.m.ResumeOnce(watchID, id, ResumeOrder{Order: orderTwo, On: true})
	s.askedFor()
}

// The owner's own message ends the order, and goes after what waited.
func TestTheOwnersMessageEndsTheOrder(t *testing.T) {
	s := newSetup(t)
	s.m.Start(id, "~/code/api", false, "slow", "default", "ask")
	s.m.Send(id, "limit", "default", "ask")
	s.m.Send(id, "slow one", "default", "ask")
	s.waitTurns(id, 2)
	s.quiet(id)
	s.plan(id, orderID)
	s.m.Send(id, "slow mine", "default", "ask")
	s.waitTurns(id, 4)
	s.quiet(id)
	s.prompted(id, "slow", "limit", "slow one", "slow mine")
	s.at(resetsAt.Add(resumeAfter))
	s.askedFor()
}

func TestAnOrderForAThreadThatIsNotHere(t *testing.T) {
	s := newSetup(t)
	s.plan(id, orderID)
	got := s.m.Limits()
	if len(got) != 1 || got[0].Order != orderID || got[0].Why != resumeLost || got[0].Rev < 2 {
		t.Fatalf("limits %+v", got)
	}
	s.m.AckLimit(id, got[0].Rev-1, "")
	if len(s.m.Limits()) != 1 {
		t.Error("an older ack ended the report")
	}
	s.m.AckLimit(id, got[0].Rev, "")
	if len(s.m.Limits()) != 0 {
		t.Error("the report outlives its ack")
	}
}

// The rules that come with the yes are the thread's from then on: what they forbid runs nothing.
func TestAResumeIsJudged(t *testing.T) {
	s := newSetup(t)
	s.limit(id, orderID)
	s.at(resetsAt.Add(resumeAfter))
	s.askedFor(orderID)
	s.m.AllowResume(id, ResumeGo{Order: orderID, OK: true, Text: continues, Model: "default", Mode: "ask", Rules: &Rules{Agents: []string{AgentCodex}}})
	failedWith(t, s.waitTurns(id, 2), agentForbidden)
	if n := len(s.calls()); n != 1 {
		t.Errorf("claude ran: %d runs", n)
	}
}

// Nothing else mima starts by itself begins before the limit resets, nor before a planned resume.
func TestAWatchWaitsForTheReset(t *testing.T) {
	s := newSetup(t)
	s.limit(id, orderID)
	held := func() bool {
		s.m.mu.Lock()
		defer s.m.mu.Unlock()
		return s.m.held(s.m.threads[id])
	}
	s.m.mu.Lock()
	th := s.m.threads[id]
	th.state.Watch = &watchState{ID: watchID}
	th.claim = &claimed{step: stepTurnClaim, key: "checks"}
	s.m.mu.Unlock()
	s.m.Allow(id, WatchGo{Watch: watchID, Step: stepTurnClaim, OK: true, Text: "slow go", Model: "default", Mode: "ask"})
	s.quiet(id)
	s.prompted(id, "limit")
	s.at(resetsAt.Add(resumeAfter))
	if !held() {
		t.Error("a watch goes before the resume")
	}
	s.m.ResumeOnce("", id, ResumeOrder{Order: orderID})
	if held() {
		t.Error("a watch is held after the reset")
	}
}

// The log says nothing of the limit.
func TestALimitIsNotLogged(t *testing.T) {
	s := newSetup(t)
	var log strings.Builder
	s.m.opts.Log = func(format string, args ...any) { fmt.Fprintf(&log, format+"\n", args...) }
	s.limit(id, orderID)
	s.at(resetsAt.Add(resumeWithin))
	s.askedFor()
	s.m.Close()
	text := log.String()
	if text == "" {
		t.Error("nothing was logged")
	}
	for _, word := range []string{"limit", "reset", "resum", "17:00", "SECRET"} {
		if strings.Contains(text, word) {
			t.Errorf("the log says %q: %s", word, text)
		}
	}
}

// Codex's first real limit (MIM-246, decision 0115): the last update before the failure was "premium", with no window.
// An update with no window erases nothing, and two limitIds are never mixed.
func TestCodexKeepsEachLimitsWindows(t *testing.T) {
	window := func(used int, at time.Time) string {
		return fmt.Sprintf(`{"rateLimits":{"limitId":"codex","planType":"SECRET","primary":{"usedPercent":%d,"windowDurationMins":300,"resetsAt":%d},"secondary":null}}`, used, at.Unix())
	}
	read := func(used int) string {
		return fmt.Sprintf(`{"rateLimits":{"limitId":"codex","primary":{"usedPercent":%d,"resetsAt":%d},"secondary":null},"rateLimitsByLimitId":null}`, used, resetsAt.Unix())
	}
	for _, c := range []struct {
		name, prompt, read string
		resets             time.Time
		asks               bool
	}{
		// At 100% before "premium": known, and nothing is asked.
		{"100 then premium", "limit-100-premium", "", resetsAt, false},
		// At 91%: asked, and no clear answer leaves it unknown.
		{"91 then premium, refused", "limit-91-premium", "", time.Time{}, true},
		{"91 then premium, silent", "limit-91-premium", "silent", time.Time{}, true},
		{"91 then premium, still 91", "limit-91-premium", read(91), time.Time{}, true},
		{"91 then premium, not json", "limit-91-premium", `"later"`, time.Time{}, true},
		// The read says 100%: its reset.
		{"91 then premium, read 100", "limit-91-premium", read(100), resetsAt, true},
		{"91 then premium, read by limitId", "limit-91-premium",
			fmt.Sprintf(`{"rateLimits":{"limitId":"premium","primary":null,"secondary":null},"rateLimitsByLimitId":{"codex":{"limitId":"codex","primary":{"usedPercent":100,"resetsAt":%d},"secondary":null}}}`, resetsAt.Unix()),
			resetsAt, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("MIMA_FAKE_CODEX_READ", c.read)
			s := newCodexSetup(t)
			s.startCodex(c.prompt, "ask")
			s.stoppedByLimit(s.waitTurns(id, 1), c.resets)
			raw, _ := os.ReadFile(s.record)
			if asked := strings.Contains(string(raw), `"account/rateLimits/read"`); asked != c.asks {
				t.Errorf("asked %v, want %v", asked, c.asks)
			}
		})
	}
	// The windows themselves: an empty update keeps what was known, and another limitId's is its own.
	var p codexTurn
	p.Notification("account/rateLimits/updated", json.RawMessage(window(100, resetsAt)))
	p.Notification("account/rateLimits/updated", json.RawMessage(`{"rateLimits":{"limitId":"premium","primary":null,"secondary":null}}`))
	p.Notification("account/rateLimits/updated", json.RawMessage(`{"rateLimits":{"limitId":"codex","primary":null,"secondary":null}}`))
	if got := p.limits.resets(); !got.Equal(resetsAt) {
		t.Errorf("resets %v, want %v", got, resetsAt)
	}
	p.Notification("account/rateLimits/updated", json.RawMessage(`{"rateLimits":{"limitId":"premium","primary":{"usedPercent":100,"resetsAt":0},"secondary":null}}`))
	if got := p.limits.resets(); !got.IsZero() {
		t.Errorf("a window at 100%% with no time is unknown: %v", got)
	}
	var q codexTurn
	// An update with no limitId is Codex's own, as older ones are.
	q.Notification("account/rateLimits/updated", json.RawMessage(fmt.Sprintf(`{"rateLimits":{"primary":{"usedPercent":100,"resetsAt":%d},"secondary":null}}`, resetsAt.Unix())))
	q.Notification("account/rateLimits/updated", json.RawMessage(fmt.Sprintf(`{"rateLimits":{"secondary":{"usedPercent":50,"resetsAt":%d}}}`, resetsAt.Add(time.Hour).Unix())))
	if got := q.limits.resets(); !got.Equal(resetsAt) {
		t.Errorf("one window given replaces that one only: %v", got)
	}
}
