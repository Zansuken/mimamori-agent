package cmdline

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode"
)

// The test binary is every program these tests start: role names the variable that says which. It is no name of `mima`'s, so Env keeps
// it.
const role = "TEST_ROLE_OF_COMMAND"

var self, _ = os.Executable()

func TestMain(m *testing.M) {
	switch os.Getenv(role) {
	case "":
		os.Exit(m.Run())
	case "sleep":
		// Said once it runs: its own number, in the file it is given.
		say(os.Args[1])
		time.Sleep(time.Minute)
	case "parent":
		// A server with a child of its own, both deaf to what a polite end sends.
		deaf()
		child := exec.Command(self, os.Args[1]+".child")
		child.Env = append(os.Environ(), role+"=sleep")
		_ = child.Start()
		say(os.Args[1])
		time.Sleep(time.Minute)
	case "leaver":
		// Starts a child outside its group, waits for it to be seen, then ends.
		child := exec.Command(self, os.Args[1])
		child.Env = append(os.Environ(), role+"=sleep")
		leave(child)
		_ = child.Start()
		time.Sleep(time.Second)
	case "crash":
		// A `mima` that starts a command, writes down what it started, then is killed.
		_, err := Start(line(os.Args[1]), os.TempDir(), roleEnv("parent"), func(all []Member) error {
			var b strings.Builder
			for _, one := range all {
				fmt.Fprintf(&b, "%d %s\n", one.Pid, one.Start)
			}
			return os.WriteFile(os.Args[1]+".seen", []byte(b.String()), 0o600)
		})
		if err != nil {
			fmt.Println(err)
			os.Exit(1)
		}
		time.Sleep(time.Minute)
	}
	os.Exit(0)
}

func say(path string) {
	_ = os.WriteFile(path+".tmp", []byte(strconv.Itoa(os.Getpid())), 0o600)
	_ = os.Rename(path+".tmp", path)
}

// roleEnv is this process's environment, for one of the programs above.
func roleEnv(name string) []string {
	env := slices.DeleteFunc(os.Environ(), func(v string) bool { return strings.HasPrefix(v, role+"=") })
	return append(env, role+"="+name)
}

func quote(s string) string {
	if runtime.GOOS == "windows" {
		return `"` + s + `"`
	}
	return "'" + s + "'"
}

func line(file string) string { return quote(self) + " " + quote(file) }

func nothing([]Member) error { return nil }

func pidIn(t *testing.T, path string) int {
	t.Helper()
	for range 200 {
		if raw, err := os.ReadFile(path); err == nil {
			pid, err := strconv.Atoi(string(raw))
			if err != nil {
				t.Fatal(err)
			}
			return pid
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("nothing wrote %s", filepath.Base(path))
	return 0
}

func ended(t *testing.T, p *Process) {
	t.Helper()
	select {
	case <-p.Done():
	case <-time.After(20 * time.Second):
		t.Fatal("the command did not end")
	}
}

func gone(t *testing.T, pid int, who string) {
	t.Helper()
	for range 100 {
		if !alive(pid) {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Errorf("%s still runs", who)
}

func run(t *testing.T, text string) *Process {
	t.Helper()
	p, err := Start(text, t.TempDir(), Env(os.Environ()), nothing)
	if err != nil {
		t.Fatal(err)
	}
	ended(t, p)
	return p
}

func TestACommandRunsInItsFolderAndSaysHowItEnded(t *testing.T) {
	dir := t.TempDir()
	p, err := Start(`echo made> made.txt && echo one && echo two 1>&2 && exit 3`, dir, Env(os.Environ()), nothing)
	if err != nil {
		t.Fatal(err)
	}
	ended(t, p)
	if p.Code() == nil || *p.Code() != 3 {
		t.Errorf("code %v, want 3", p.Code())
	}
	text, cut := p.Tail.Read()
	if got := strings.Fields(text); !slices.Equal(got, []string{"one", "two"}) || cut {
		t.Errorf("output %q, cut %t", text, cut)
	}
	if _, err := os.Stat(filepath.Join(dir, "made.txt")); err != nil {
		t.Error("it did not run in its folder")
	}
}

func TestAQuoteOrAPercentStaysAsTyped(t *testing.T) {
	text := `echo "a  b" && echo done`
	p := run(t, text)
	got, _ := p.Tail.Read()
	if !strings.Contains(got, "a  b") || !strings.Contains(got, "done") {
		t.Errorf("output %q", got)
	}
}

func TestACommandThatAsksGetsNoAnswer(t *testing.T) {
	text := "cat"
	if runtime.GOOS == "windows" {
		text = "findstr x"
	}
	run(t, text)
}

func TestStopEndsEverythingItStarted(t *testing.T) {
	file := filepath.Join(t.TempDir(), "server")
	p, err := Start(line(file), t.TempDir(), roleEnv("parent"), nothing)
	if err != nil {
		t.Fatal(err)
	}
	server, child := pidIn(t, file), pidIn(t, file+".child")
	p.Stop()
	ended(t, p)
	gone(t, server, "the server")
	gone(t, child, "its child")
}

func TestWhatACommandLeavesRunningEndsWithIt(t *testing.T) {
	file := filepath.Join(t.TempDir(), "left")
	p, err := Start(line(file), t.TempDir(), roleEnv("leaver"), nothing)
	if err != nil {
		t.Fatal(err)
	}
	left := pidIn(t, file)
	ended(t, p)
	gone(t, left, "what it left")
}

func TestACommandWhoseProcessCantBeWrittenDownDoesNotRun(t *testing.T) {
	file := filepath.Join(t.TempDir(), "never")
	if _, err := Start("echo x> "+quote(file), t.TempDir(), Env(os.Environ()), func([]Member) error { return errors.New("full disk") }); err == nil {
		t.Fatal("it started")
	}
	time.Sleep(500 * time.Millisecond)
	if _, err := os.Stat(file); err == nil {
		t.Error("it ran")
	}
}

func TestAfterACrashOnlyWhatWasStartedIsEnded(t *testing.T) {
	file := filepath.Join(t.TempDir(), "server")
	mima := exec.Command(self, file)
	mima.Env = roleEnv("crash")
	if err := mima.Start(); err != nil {
		t.Fatal(err)
	}
	server, child := pidIn(t, file), pidIn(t, file+".child")
	// Another program of the member's, whose number was once the command's.
	other := exec.Command(self, file+".other")
	other.Env = roleEnv("sleep")
	if err := other.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = other.Process.Kill(); _ = other.Wait() }()
	bystander := pidIn(t, file+".other")
	time.Sleep(time.Second)
	if err := mima.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = mima.Wait()

	raw, err := os.Open(file + ".seen")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = raw.Close() }()
	var seen []Member
	for lines := bufio.NewScanner(raw); lines.Scan(); {
		pid, start, _ := strings.Cut(lines.Text(), " ")
		number, _ := strconv.Atoi(pid)
		seen = append(seen, Member{Pid: number, Start: start})
	}
	if len(seen) == 0 {
		t.Fatal("nothing was written down")
	}
	End(append(seen, Member{Pid: bystander, Start: seen[0].Start}))
	gone(t, server, "the server")
	gone(t, child, "its child")
	if !alive(bystander) {
		t.Error("a program that only has the number of one was ended")
	}
}

func TestTheEnvironmentHoldsNothingOfMimas(t *testing.T) {
	token := "mimr_" + strings.Repeat("a1", 16)
	got := Env([]string{"PATH=/bin", "MIMAMORI_THREAD=1", "mimamori_driven=1", "MIMAMORI_=", "OTHER=" + token,
		"NOTE=x " + strings.Replace(token, "mimr", "mima", 1), "=C:=C:\\work", "HOME=/home/mimamori"})
	want := []string{"PATH=/bin", "=C:=C:\\work", "HOME=/home/mimamori"}
	if windows {
		want = append(want, "NoDefaultCurrentDirectoryInExePath=1")
	}
	if !slices.Equal(got, want) {
		t.Errorf("env %q", got)
	}
}

// Whatever a member's own environment says of it, under any spelling, a child gets it on, once (MIM-216).
func TestPathOnlyIsOnAndOnce(t *testing.T) {
	const name = "NoDefaultCurrentDirectoryInExePath"
	for _, environ := range [][]string{
		{"PATH=/bin"},
		{"nodefaultcurrentdirectoryinexepath=", "PATH=/bin"},
		{strings.ToUpper(name) + "=0", "PATH=/bin", name + "=1"},
	} {
		cmd := &exec.Cmd{Env: slices.Clone(environ)}
		PathOnly(cmd)
		if !windows {
			if !slices.Equal(cmd.Env, environ) {
				t.Errorf("%q became %q", environ, cmd.Env)
			}
			continue
		}
		var got []string
		for _, v := range cmd.Environ() {
			if of, _, _ := strings.Cut(v, "="); strings.EqualFold(of, name) {
				got = append(got, v)
			}
		}
		if !slices.Equal(got, []string{name + "=1"}) || !slices.Contains(cmd.Env, "PATH=/bin") {
			t.Errorf("%q became %q", environ, cmd.Env)
		}
	}
	// With none of its own, a process gets this one's: still so.
	cmd := &exec.Cmd{}
	PathOnly(cmd)
	if (cmd.Env != nil) != windows || windows && len(cmd.Env) < len(os.Environ()) {
		t.Errorf("a command with no environment got %q", cmd.Env)
	}
}

// Every character of Unicode, against the list packages/protocol checks too: both refuse the same ones.
func TestTheSameCharactersAreRefusedOnBothSides(t *testing.T) {
	raw, err := os.ReadFile("../../testdata/contract/hidden-characters.json")
	if err != nil {
		t.Fatal(err)
	}
	var want, got [][2]string
	if err := json.Unmarshal(raw, &want); err != nil {
		t.Fatal(err)
	}
	from := rune(-1)
	for r := rune(0); r <= unicode.MaxRune+1; r++ {
		refused := r <= unicode.MaxRune && !Shown("a"+string(r)+"b", MaxText)
		if refused && from < 0 {
			from = r
		}
		if !refused && from >= 0 {
			got, from = append(got, [2]string{fmt.Sprintf("%04X", from), fmt.Sprintf("%04X", r-1)}), -1
		}
	}
	if !slices.Equal(got, want) {
		t.Errorf("refused here: %v\nwant %v", got, want)
	}
}

func TestOnlyALineThatShowsWholeIsTaken(t *testing.T) {
	for _, good := range []string{"pnpm install", `echo "é  ü" && ls`, "echo 你好", strings.Repeat("a", MaxText)} {
		if !Shown(good, MaxText) {
			t.Errorf("%.20q is refused", good)
		}
	}
	for name, bad := range map[string]string{
		"nothing": "", "a space before": " ls", "a line break": "ls\nrm -rf /", "a return": "ls\rrm", "a tab": "ls\trm",
		"an escape": "ls\x1b[2K", "a direction": "ls \u202Emr", "an isolate": "ls \u2066rm", "a zero width space": "ls\u200Brm",
		"a joiner": "ls\u200Drm", "a mark": "ls\uFEFF rm", "a soft hyphen": "l\u00ADs", "a line separator": "ls\u2028rm",
		"another space": "ls\u00A0rm", "a wide space": "ls\u3000rm", "a filler": "ls \u3164 rm", "an empty pattern": "ls \u2800",
		"a tag": "ls \U000E0041", "a variation": "ls\uFE0F", "a private one": "ls \uE000", "too long": strings.Repeat("a", MaxText+1),
	} {
		if Shown(bad, MaxText) {
			t.Errorf("%s is taken", name)
		}
	}
}

func TestTheTailIsTheLastLinesAsATerminalLeavesThem(t *testing.T) {
	tail := &Tail{}
	_, _ = tail.Write([]byte("\x1b[32mgreen\x1b[0m\r\n10%\r50%\r100%\r\n\x1b]0;title\x07after\nhalf a li"))
	if text, cut := tail.Read(); text != "green\n100%\nafter" || cut {
		t.Errorf("%q %t", text, cut)
	}
	_, _ = tail.Write([]byte("ne"))
	tail.finish()
	if text, _ := tail.Read(); !strings.HasSuffix(text, "\nhalf a line") {
		t.Errorf("%q", text)
	}
	for i := range 1000 {
		_, _ = fmt.Fprintf(tail, "line %d\n", i)
	}
	text, cut := tail.Read()
	if lines := strings.Split(text, "\n"); len(lines) != keptLines || lines[len(lines)-1] != "line 999" || !cut {
		t.Errorf("%d lines, cut %t", len(lines), cut)
	}
}

func TestALineTooLongLosesItsEndAndALittleMore(t *testing.T) {
	tail := &Tail{}
	secret := "ghp_" + strings.Repeat("a1", 20)
	_, _ = tail.Write([]byte(strings.Repeat("x", lineBytes-10) + secret + "\nnext\n"))
	text, _ := tail.Read()
	if strings.Contains(text, "ghp_") || !strings.HasSuffix(text, "…\nnext") {
		t.Errorf("%q", text[len(text)-40:])
	}
}

func TestSeveralRunAtOnce(t *testing.T) {
	var all sync.WaitGroup
	for i := range 6 {
		all.Go(func() {
			p, err := Start(fmt.Sprintf("echo n%d", i), t.TempDir(), Env(os.Environ()), nothing)
			if err != nil {
				t.Error(err)
				return
			}
			<-p.Done()
			if text, _ := p.Tail.Read(); strings.TrimSpace(text) != fmt.Sprintf("n%d", i) {
				t.Errorf("%q", text)
			}
		})
	}
	all.Wait()
}
