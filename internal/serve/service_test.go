package serve

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf16"
)

type ran struct{ calls []string }

func (r *ran) run(fail map[string]bool) Runner {
	return func(_ context.Context, name string, args ...string) ([]byte, error) {
		call := strings.Join(append([]string{name}, args...), " ")
		r.calls = append(r.calls, call)
		for prefix := range fail {
			if strings.HasPrefix(call, prefix) {
				return []byte("nope"), errors.New("exit status 1")
			}
		}
		return nil, nil
	}
}

func service(t *testing.T, goos string, r *ran, fail map[string]bool) Service {
	t.Helper()
	return Service{
		GOOS: goos,
		Home: t.TempDir(),
		Exe:  "/opt/mima dir/mima",
		UID:  501,
		User: `DESK\ada`,
		Run:  r.run(fail),
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestLinuxInstallsASystemdUserUnit(t *testing.T) {
	r := &ran{}
	s := service(t, "linux", r, nil)
	if err := s.Install(context.Background()); err != nil {
		t.Fatal(err)
	}
	unit := read(t, filepath.Join(s.Home, ".config", "systemd", "user", "mimamori-serve.service"))
	for _, want := range []string{`ExecStart="/opt/mima dir/mima" serve run`, "Restart=on-failure", "WantedBy=default.target"} {
		if !strings.Contains(unit, want) {
			t.Errorf("unit lacks %q:\n%s", want, unit)
		}
	}
	want := []string{
		"systemctl --user daemon-reload",
		"systemctl --user enable mimamori-serve.service",
		"systemctl --user restart mimamori-serve.service",
	}
	if strings.Join(r.calls, "\n") != strings.Join(want, "\n") {
		t.Errorf("calls:\n%s", strings.Join(r.calls, "\n"))
	}
}

func TestLinuxUninstallStopsAndRemovesTheUnit(t *testing.T) {
	r := &ran{}
	s := service(t, "linux", r, nil)
	_ = s.Install(context.Background())
	r.calls = nil
	if err := s.Uninstall(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(s.Home, ".config", "systemd", "user", "mimamori-serve.service")); !os.IsNotExist(err) {
		t.Error("the unit is still there")
	}
	want := []string{"systemctl --user disable --now mimamori-serve.service", "systemctl --user daemon-reload"}
	if strings.Join(r.calls, "\n") != strings.Join(want, "\n") {
		t.Errorf("calls:\n%s", strings.Join(r.calls, "\n"))
	}
}

func TestDarwinInstallsALaunchAgent(t *testing.T) {
	r := &ran{}
	// A first enable: there is nothing to boot out yet.
	s := service(t, "darwin", r, map[string]bool{"launchctl bootout": true})
	if err := s.Install(context.Background()); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(s.Home, "Library", "LaunchAgents", "dev.mimamori.serve.plist")
	plist := read(t, path)
	for _, want := range []string{
		"<string>dev.mimamori.serve</string>",
		"<string>/opt/mima dir/mima</string>\n\t\t<string>serve</string>\n\t\t<string>run</string>",
		"<key>RunAtLoad</key>\n\t<true/>",
		"<key>SuccessfulExit</key>\n\t\t<false/>",
	} {
		if !strings.Contains(plist, want) {
			t.Errorf("plist lacks %q:\n%s", want, plist)
		}
	}
	want := []string{"launchctl bootout gui/501/dev.mimamori.serve", "launchctl bootstrap gui/501 " + path}
	if strings.Join(r.calls, "\n") != strings.Join(want, "\n") {
		t.Errorf("calls:\n%s", strings.Join(r.calls, "\n"))
	}
}

func TestDarwinUninstallBootsOutAndRemoves(t *testing.T) {
	r := &ran{}
	s := service(t, "darwin", r, nil)
	_ = s.Install(context.Background())
	r.calls = nil
	if err := s.Uninstall(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(s.Home, "Library", "LaunchAgents", "dev.mimamori.serve.plist")); !os.IsNotExist(err) {
		t.Error("the plist is still there")
	}
	if strings.Join(r.calls, "\n") != "launchctl bootout gui/501/dev.mimamori.serve" {
		t.Errorf("calls:\n%s", strings.Join(r.calls, "\n"))
	}
}

func TestWindowsRegistersALogonTask(t *testing.T) {
	r := &ran{}
	s := service(t, "windows", r, map[string]bool{"schtasks /End": true})
	s.Exe = `C:\Users\ada\.mimamori\bin\mima.exe`
	if err := s.Install(context.Background()); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(s.Home, ".mimamori", "serve-task.xml")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if raw[0] != 0xFF || raw[1] != 0xFE {
		t.Fatal("schtasks reads the task as UTF-16 with its byte order mark")
	}
	units := make([]uint16, (len(raw)-2)/2)
	for i := range units {
		units[i] = uint16(raw[2+2*i]) | uint16(raw[3+2*i])<<8
	}
	xml := string(utf16.Decode(units))
	for _, want := range []string{
		`<?xml version="1.0" encoding="UTF-16"?>`,
		`<LogonTrigger>`,
		`<UserId>DESK\ada</UserId>`,
		`<LogonType>InteractiveToken</LogonType>`,
		`<RunLevel>LeastPrivilege</RunLevel>`,
		`<ExecutionTimeLimit>PT0S</ExecutionTimeLimit>`,
		`<RestartOnFailure>`,
		`<MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy>`,
		`<Command>conhost.exe</Command>`,
		`<Arguments>--headless &#34;C:\Users\ada\.mimamori\bin\mima.exe&#34; serve run</Arguments>`,
	} {
		if !strings.Contains(xml, want) {
			t.Errorf("task lacks %q:\n%s", want, xml)
		}
	}
	want := []string{
		`schtasks /End /TN Mimamori serve`,
		`schtasks /Create /TN Mimamori serve /XML ` + path + ` /F`,
		`schtasks /Run /TN Mimamori serve`,
	}
	if strings.Join(r.calls, "\n") != strings.Join(want, "\n") {
		t.Errorf("calls:\n%s", strings.Join(r.calls, "\n"))
	}
}

func TestWindowsUninstallEndsAndDeletesTheTask(t *testing.T) {
	r := &ran{}
	s := service(t, "windows", r, nil)
	_ = s.Install(context.Background())
	r.calls = nil
	if err := s.Uninstall(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(s.Home, ".mimamori", "serve-task.xml")); !os.IsNotExist(err) {
		t.Error("the task file is still there")
	}
	want := []string{`schtasks /End /TN Mimamori serve`, `schtasks /Delete /TN Mimamori serve /F`}
	if strings.Join(r.calls, "\n") != strings.Join(want, "\n") {
		t.Errorf("calls:\n%s", strings.Join(r.calls, "\n"))
	}
}

// A failing step of the install is the command's error, with what the tool said.
func TestInstallReportsAFailingStep(t *testing.T) {
	r := &ran{}
	s := service(t, "linux", r, map[string]bool{"systemctl --user enable": true})
	err := s.Install(context.Background())
	if err == nil || !strings.Contains(err.Error(), "systemctl --user enable") || !strings.Contains(err.Error(), "nope") {
		t.Errorf("err = %v", err)
	}
}

// Disabling a service never installed changes nothing and is no error.
func TestUninstallWhenNeverInstalled(t *testing.T) {
	for _, goos := range []string{"linux", "darwin", "windows"} {
		r := &ran{}
		s := service(t, goos, r, map[string]bool{"systemctl": true, "launchctl": true, "schtasks": true})
		if err := s.Uninstall(context.Background()); err != nil {
			t.Errorf("%s: %v", goos, err)
		}
	}
}

func TestAnotherOSIsRefused(t *testing.T) {
	s := service(t, "plan9", &ran{}, nil)
	if err := s.Install(context.Background()); err == nil {
		t.Error("installed on plan9")
	}
}
