package mask

import (
	"strings"
	"testing"
)

// Fake secrets, built so no scanner takes this file for a real leak.
var (
	ghp    = "ghp_" + strings.Repeat("a1B2", 9)
	pat    = "github_pat_11ABCDEFG0" + strings.Repeat("x9", 20)
	ant    = "sk-ant-api03-" + strings.Repeat("Zx9_", 10)
	openai = "sk-proj-" + strings.Repeat("Ab3d", 10)
	stripe = "sk_live_" + strings.Repeat("4eC3", 6)
	slack  = "xoxb-1234567890-" + strings.Repeat("abcD", 5)
	google = "AIza" + strings.Repeat("SyB1", 8) + "x_-"
	jwt    = "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.dozjgNryP4J3jVmNHl0w5N_XgL0n3I9PlFUP0THsR8U"
	mima   = "mima_" + strings.Repeat("Q1w2E3r4", 5) + "abc"
	mimr   = "mimr_" + strings.Repeat("Z9y8X7w6", 5) + "abc"
	aws    = "AKIA" + "IOSFODNN7EXAMPLE"
	pem    = "-----BEGIN OPENSSH PRIVATE KEY-----\nb3BlbnNzaC1rZXktdjEAAAAABG5vbmUAAAAEbm9uZQ\nAAAAAAABAAAAMwAAAAtzc2gtZW\n-----END OPENSSH PRIVATE KEY-----"
)

func TestTextMasksKnownSecrets(t *testing.T) {
	for _, tc := range []struct{ name, in, want string }{
		{"github", "token " + ghp + " here", "token [masked] here"},
		{"github pat", pat, "[masked]"},
		{"anthropic", "key=" + ant, "key=[masked]"},
		{"openai", "use " + openai, "use [masked]"},
		{"stripe", "stripe " + stripe, "stripe [masked]"},
		{"stripe test", "sk_test_" + strings.Repeat("9", 24), "[masked]"},
		{"slack", "slack " + slack, "slack [masked]"},
		{"google", "g " + google + " end", "g [masked] end"},
		{"jwt", "Cookie " + jwt, "Cookie [masked]"},
		{"mimamori machine", mima, "[masked]"},
		{"mimamori runner", mimr, "[masked]"},
		{"aws", "id " + aws, "id [masked]"},
		{"pem", "before\n" + pem + "\nafter", "before\n[masked]\nafter"},
		{"pem cut short", "x\n-----BEGIN RSA PRIVATE KEY-----\nMIIEpAIBAAKCAQEA", "x\n[masked]"},
		{"env line", "DATABASE_PASSWORD=hunter2", "DATABASE_PASSWORD=[masked]"},
		{"api key", "API_KEY=abc123def", "API_KEY=[masked]"},
		{"yaml secret", "client_secret: s3cr3tValue", "client_secret: [masked]"},
		{"json token", `{"accessToken": "abc.def", "name": "x"}`, `{"accessToken": "[masked]", "name": "x"}`},
		{"quoted", `password = 'correct horse'`, `password = '[masked]'`},
		{"auth header", "Authorization: Bearer abcdef0123456789", "Authorization: Bearer [masked]"},
		{"pwd", "PGPWD=pa55", "PGPWD=[masked]"},
		{"credentials", "aws_credentials: k9k9k9", "aws_credentials: [masked]"},
		{"private", "PRIVATE_DATA=p1p2", "PRIVATE_DATA=[masked]"},
		{"url password", "postgres://app:pa55word@db:5432/x", "postgres://app:[masked]@db:5432/x"},
	} {
		if got := Text(tc.in); got != tc.want {
			t.Errorf("%s: Text(%q) = %q, want %q", tc.name, tc.in, got, tc.want)
		}
	}
}

func TestTextLeavesOrdinaryTextAlone(t *testing.T) {
	for _, in := range []string{
		"The test passes now.",
		"Set your API key in the settings, then press the keyboard shortcut.",
		"keyboard: us\nlayout: qwerty",
		"name: api\nversion: 2\nauthor: Jane",
		"primary_key: true\ntimeout: 30",
		"const token = req.headers.authorization",
		"token: string",
		"func (s *Store) Token() string { return s.token }",
		"if token == \"\" {",
		"/home/me/.ssh/id_rsa and C:\\Users\\me\\code",
		"src/auth/session.ts",
		"pnpm test --filter auth",
		"sk-learn is a library; ask-me-anything",
		"git commit -m \"fix: token refresh\"",
		"",
	} {
		if got := Text(in); got != in {
			t.Errorf("Text(%q) = %q, want it unchanged", in, got)
		}
	}
}

func TestEnvFileMasksEveryValue(t *testing.T) {
	in := "# Local settings\nexport DATABASE_URL=postgres://x\nPORT=3000\n\nNAME=\"my app\"\n"
	want := "# Local settings\nexport DATABASE_URL=[masked]\nPORT=[masked]\n\nNAME=[masked]\n"
	if got := EnvFile(in); got != want {
		t.Errorf("EnvFile = %q, want %q", got, want)
	}
	// Claude Code's Read numbers each line.
	numbered := "     1\t# db\n     2\tDB_HOST=localhost\n     3→SECRET=x\n     4\tcontinued line"
	wantNumbered := "     1\t# db\n     2\tDB_HOST=[masked]\n     3→SECRET=[masked]\n     4\t[masked]"
	if got := EnvFile(numbered); got != wantNumbered {
		t.Errorf("EnvFile = %q, want %q", got, wantNumbered)
	}
	if got := EnvFile("EMPTY=\n"); got != "EMPTY=\n" {
		t.Errorf("an empty value stays empty: %q", got)
	}
}

func TestMaskerMasksAgainWhatItMaskedOnce(t *testing.T) {
	var m Masker
	if got := m.EnvFile("1\tSECRET_TOKEN=supersecretvalue123\n2\tDEBUG=1"); strings.Contains(got, "supersecretvalue123") {
		t.Fatalf("env value kept: %q", got)
	}
	_ = m.Text(`password = "hunter2hunter2"`)
	_ = m.Text("export GITHUB_TOKEN=" + ghp)
	reply := "SECRET_TOKEN is supersecretvalue123, the password hunter2hunter2, the token " + ghp[:len(ghp)-1] + "."
	got := m.Text(reply)
	if strings.Contains(got, "supersecretvalue123") || strings.Contains(got, "hunter2hunter2") {
		t.Fatalf("a value masked before went through in prose: %q", got)
	}
	// Short values (a flag, a port, a mode) are not remembered: masking them everywhere would hide ordinary words.
	_ = m.EnvFile("PORT=1\nMODE=dev")
	if got := m.Text("dev mode on port 1"); got != "dev mode on port 1" {
		t.Fatalf("a short value was masked in prose: %q", got)
	}
	// Another thread's masker knows nothing of it.
	var other Masker
	if got := other.Text(reply); !strings.Contains(got, "supersecretvalue123") {
		t.Fatalf("another masker masked it: %q", got)
	}
}
