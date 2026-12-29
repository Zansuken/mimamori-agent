package serve

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/Zansuken/mimamori-agent/internal/pathless"
	"github.com/Zansuken/mimamori-agent/internal/sandbox"
)

// sandboxed: this is a sandbox build (MIM-233, decision 0128), which reaches no service manager, whatever it is asked.
// The tests change it.
var sandboxed = sandbox.On

// Names of the service on each OS.
const (
	systemdUnit = "mimamori-serve.service"
	launchLabel = "dev.mimamori.serve"
	taskName    = "Mimamori serve"
)

// Runner runs a command and returns what it printed.
type Runner func(ctx context.Context, name string, args ...string) ([]byte, error)

// Service is `mima serve run` as a user-level background service (decision 0066): a systemd user unit on Linux, a
// launchd LaunchAgent on macOS, a Task Scheduler task run at logon on Windows. None needs administrator rights, and
// each restarts the daemon only when it fails: a daemon that stops on purpose stays stopped.
type Service struct {
	// GOOS is runtime.GOOS.
	GOOS string
	Home string
	// Exe is mima's own path.
	Exe string
	// UID is the user's id, for launchd's gui domain (macOS).
	UID int
	// User is DOMAIN\name, for the logon trigger (Windows).
	User string
	Run  Runner
}

// Path is the service's definition file.
func (s Service) Path() string {
	switch s.GOOS {
	case "linux":
		return filepath.Join(s.Home, ".config", "systemd", "user", systemdUnit)
	case "darwin":
		return filepath.Join(s.Home, "Library", "LaunchAgents", launchLabel+".plist")
	case "windows":
		return filepath.Join(s.Home, ".mimamori", "serve-task.xml")
	}
	return ""
}

// Installed tells whether the service's definition is on this machine.
func (s Service) Installed() bool {
	path := s.Path()
	if path == "" {
		return false
	}
	_, err := os.Stat(path)
	return err == nil
}

// Install writes the service's definition and (re)starts it.
func (s Service) Install(ctx context.Context) error {
	if sandboxed {
		return sandbox.ErrNoService
	}
	definition, err := s.definition()
	if err != nil {
		return err
	}
	path := s.Path()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(path, definition, 0o644); err != nil {
		return err
	}
	switch s.GOOS {
	case "linux":
		return s.steps(ctx,
			[]string{"systemctl", "--user", "daemon-reload"},
			[]string{"systemctl", "--user", "enable", systemdUnit},
			[]string{"systemctl", "--user", "restart", systemdUnit},
		)
	case "darwin":
		// A daemon already loaded goes first, so the new definition is the one that runs.
		s.try(ctx, "launchctl", "bootout", s.launchTarget())
		return s.steps(ctx, []string{"launchctl", "bootstrap", "gui/" + strconv.Itoa(s.UID), path})
	default:
		s.try(ctx, "schtasks", "/End", "/TN", taskName)
		return s.steps(ctx,
			[]string{"schtasks", "/Create", "/TN", taskName, "/XML", path, "/F"},
			[]string{"schtasks", "/Run", "/TN", taskName},
		)
	}
}

// Uninstall stops the service and removes its definition. A service never installed is left as it is.
func (s Service) Uninstall(ctx context.Context) error {
	if sandboxed {
		return sandbox.ErrNoService
	}
	if !s.Installed() {
		return nil
	}
	var err error
	switch s.GOOS {
	case "linux":
		err = s.steps(ctx, []string{"systemctl", "--user", "disable", "--now", systemdUnit})
	case "darwin":
		s.try(ctx, "launchctl", "bootout", s.launchTarget())
	case "windows":
		s.try(ctx, "schtasks", "/End", "/TN", taskName)
		err = s.steps(ctx, []string{"schtasks", "/Delete", "/TN", taskName, "/F"})
	}
	if err != nil {
		return err
	}
	if err := os.Remove(s.Path()); err != nil && !os.IsNotExist(err) {
		return err
	}
	if s.GOOS == "linux" {
		s.try(ctx, "systemctl", "--user", "daemon-reload")
	}
	return nil
}

func (s Service) launchTarget() string { return "gui/" + strconv.Itoa(s.UID) + "/" + launchLabel }

// steps runs each command in turn and stops at the first that fails, with what it said.
func (s Service) steps(ctx context.Context, commands ...[]string) error {
	if sandboxed {
		return sandbox.ErrNoService
	}
	for _, command := range commands {
		if out, err := s.Run(ctx, command[0], command[1:]...); err != nil {
			said := strings.TrimSpace(string(out))
			if said != "" {
				said = ": " + said
			}
			return fmt.Errorf("%s failed (%v)%s", strings.Join(command, " "), pathless.Bare(err), said)
		}
	}
	return nil
}

// try runs a command whose failure is expected and harmless (nothing to stop).
func (s Service) try(ctx context.Context, name string, args ...string) {
	if sandboxed {
		return
	}
	_, _ = s.Run(ctx, name, args...)
}

func (s Service) definition() ([]byte, error) {
	switch s.GOOS {
	case "linux":
		return []byte(fmt.Sprintf(`[Unit]
Description=Mimamori: lets Mimamori drive this machine's agents (mima serve)
After=network-online.target

[Service]
ExecStart=%s serve run
Restart=on-failure
RestartSec=10

[Install]
WantedBy=default.target
`, strconv.Quote(s.Exe))), nil
	case "darwin":
		return []byte(fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>%s</string>
	<key>ProgramArguments</key>
	<array>
		<string>%s</string>
		<string>serve</string>
		<string>run</string>
	</array>
	<key>RunAtLoad</key>
	<true/>
	<key>KeepAlive</key>
	<dict>
		<key>SuccessfulExit</key>
		<false/>
	</dict>
	<key>ProcessType</key>
	<string>Background</string>
</dict>
</plist>
`, launchLabel, escape(s.Exe))), nil
	case "windows":
		task := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-16"?>
<Task version="1.2" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">
  <RegistrationInfo>
    <Description>Lets Mimamori drive this machine's agents (mima serve). Remove it with mima serve disable.</Description>
  </RegistrationInfo>
  <Triggers>
    <LogonTrigger>
      <Enabled>true</Enabled>
      <UserId>%[1]s</UserId>
    </LogonTrigger>
  </Triggers>
  <Principals>
    <Principal id="Author">
      <UserId>%[1]s</UserId>
      <LogonType>InteractiveToken</LogonType>
      <RunLevel>LeastPrivilege</RunLevel>
    </Principal>
  </Principals>
  <Settings>
    <MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy>
    <DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>
    <StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>
    <StartWhenAvailable>true</StartWhenAvailable>
    <ExecutionTimeLimit>PT0S</ExecutionTimeLimit>
    <RestartOnFailure>
      <Interval>PT1M</Interval>
      <Count>999</Count>
    </RestartOnFailure>
  </Settings>
  <Actions Context="Author">
    <Exec>
      <Command>conhost.exe</Command>
      <Arguments>--headless %[2]s serve run</Arguments>
    </Exec>
  </Actions>
</Task>
`, escape(s.User), escape(`"`+s.Exe+`"`))
		return utf16LE(strings.ReplaceAll(task, "\n", "\r\n")), nil
	}
	return nil, errors.New("mima serve runs on Linux, macOS and Windows only")
}

// escape makes text safe inside an XML element.
func escape(text string) string {
	var buf bytes.Buffer
	_ = xml.EscapeText(&buf, []byte(text))
	return buf.String()
}

// utf16LE is text in UTF-16, little endian, with its byte order mark: what schtasks reads.
func utf16LE(text string) []byte {
	units := utf16.Encode([]rune(text))
	out := make([]byte, 2, 2+2*len(units))
	out[0], out[1] = 0xFF, 0xFE
	for _, unit := range units {
		out = binary.LittleEndian.AppendUint16(out, unit)
	}
	return out
}
