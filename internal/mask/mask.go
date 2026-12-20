// Package mask hides the secrets it recognizes in what a driven agent reads or prints, before it leaves the machine
// (MIM-79, decision 0065). Best effort: a secret it does not recognize goes through.
package mask

import (
	"regexp"
	"sort"
	"strings"
	"sync"
)

// Masked stands where a secret was.
const Masked = "[masked]"

// tokens are secrets recognized by their own shape, wherever they are.
var tokens = []*regexp.Regexp{
	// Private key blocks, and one cut before its end.
	regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----[\s\S]*?-----END [A-Z0-9 ]*PRIVATE KEY-----`),
	regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----[\s\S]*`),
	regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`),
	regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{36,}\b`),
	regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{22,}`),
	regexp.MustCompile(`\bsk-ant-[A-Za-z0-9_\-]{20,}`),
	regexp.MustCompile(`\bsk-(?:proj-|svcacct-|admin-)?[A-Za-z0-9_\-]{20,}`),
	regexp.MustCompile(`\b[sr]k_(?:live|test)_[A-Za-z0-9]{10,}`),
	regexp.MustCompile(`\bxox[abpors]-[A-Za-z0-9\-]{10,}`),
	regexp.MustCompile(`\bAIza[0-9A-Za-z_\-]{35}`),
	regexp.MustCompile(`\beyJ[A-Za-z0-9_\-]{5,}\.[A-Za-z0-9_\-]{5,}\.[A-Za-z0-9_\-]{5,}`),
	regexp.MustCompile(`\bmim[arv]_[A-Za-z0-9_\-]{20,}`),
}

var (
	// bearer is an Authorization value: its scheme stays, its credential (with a digit, so not a word) goes.
	bearer = regexp.MustCompile(`(?i)\b(bearer|basic)(\s+)([A-Za-z0-9._~+/\-]{8,}=*)`)
	digit  = regexp.MustCompile(`[0-9]`)
	// userinfo is the password of a URL: scheme://user:password@host.
	userinfo = regexp.MustCompile(`(://[^/\s:@]+:)[^/\s@]+@`)
	// assignment is NAME=value, NAME: value or "name": "value". Its groups: name, separator, value.
	assignment = regexp.MustCompile(`["']?([A-Za-z_][A-Za-z0-9_.\-]*)["']?([ \t]*(?::=|[:=])[ \t]*)("(?:[^"\\\n]|\\.)*"|'[^'\n]*'|[^\s,;}\]"'=][^\s,;}\]]*)`)
	// plain is a value that reads as code or a word, not a secret: an identifier or a dotted path, without digits.
	plain     = regexp.MustCompile(`^[A-Za-z_][A-Za-z_.]*$`)
	number    = regexp.MustCompile(`^-?[0-9]+(?:\.[0-9]+)?$`)
	wordSplit = regexp.MustCompile(`[^A-Za-z0-9]+|([a-z0-9])([A-Z])`)
)

// Text replaces the secrets it recognizes in s with [masked]: tokens by their shape (private keys, AWS, GitHub,
// Anthropic, OpenAI, Stripe, Slack, Google, JWTs, Mimamori's own), and the value of a name that says secret, token,
// key, password, credential, auth or private.
func Text(s string) string {
	var m Masker
	return m.Text(s)
}

// EnvFile masks every value of a .env-style file (see Masker.EnvFile).
func EnvFile(s string) string {
	var m Masker
	return m.EnvFile(s)
}

// MinRemembered is the shortest value a Masker remembers: shorter ones (a flag, a port, a mode) are ordinary words.
const MinRemembered = 8

// Masker masks as Text and EnvFile do, and remembers each value it masked, so that the same value is masked again
// wherever it shows up later, such as in the agent's reply quoting a .env file it read. One per driven thread; its
// memory never leaves the process. The zero value is ready to use, by several goroutines at once: a thread's turn and the
// comparison of its folder share one.
type Masker struct {
	mu sync.Mutex
	// known is replaced, never changed in place: Text reads it without the lock.
	known []string
}

func (m *Masker) remember(value string) {
	value = strings.TrimSpace(value)
	if len(value) >= 2 && (value[0] == '"' || value[0] == '\'') && value[len(value)-1] == value[0] {
		value = value[1 : len(value)-1]
	}
	if len(value) < MinRemembered || strings.Contains(value, Masked) {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, known := range m.known {
		if known == value {
			return
		}
	}
	all := append(append(make([]string, 0, len(m.known)+1), m.known...), value)
	// Longest first, so a value that contains another is masked whole.
	sort.Slice(all, func(i, j int) bool { return len(all[i]) > len(all[j]) })
	m.known = all
}

// Text masks s as the package's Text does, after masking every value this Masker masked before.
func (m *Masker) Text(s string) string {
	m.mu.Lock()
	all := m.known
	m.mu.Unlock()
	for _, known := range all {
		s = strings.ReplaceAll(s, known, Masked)
	}
	for _, re := range tokens {
		s = re.ReplaceAllStringFunc(s, func(match string) string {
			m.remember(match)
			return Masked
		})
	}
	s = bearer.ReplaceAllStringFunc(s, func(match string) string {
		parts := bearer.FindStringSubmatch(match)
		if !digit.MatchString(parts[3]) {
			return match
		}
		m.remember(parts[3])
		return parts[1] + parts[2] + Masked
	})
	s = userinfo.ReplaceAllStringFunc(s, func(match string) string {
		parts := userinfo.FindStringSubmatch(match)
		m.remember(match[len(parts[1]) : len(match)-1])
		return parts[1] + Masked + "@"
	})
	return m.replaceAssignments(s)
}

func (masker *Masker) replaceAssignments(s string) string {
	matches := assignment.FindAllStringSubmatchIndex(s, -1)
	if matches == nil {
		return s
	}
	var b strings.Builder
	last := 0
	for _, m := range matches {
		name, value := s[m[2]:m[3]], s[m[6]:m[7]]
		if !secretName(name) || !secretValue(value) {
			continue
		}
		masker.remember(value)
		b.WriteString(s[last:m[6]])
		switch value[0] {
		case '"', '\'':
			b.WriteByte(value[0])
			b.WriteString(Masked)
			b.WriteByte(value[0])
		default:
			b.WriteString(Masked)
		}
		last = m[7]
	}
	b.WriteString(s[last:])
	return b.String()
}

// secretName tells whether a variable's name says it holds a secret: API_KEY, clientSecret, PGPWD; not keyboard or
// author.
func secretName(name string) bool {
	for _, word := range words(name) {
		switch {
		case strings.Contains(word, "secret"), strings.Contains(word, "token") && !strings.HasPrefix(word, "tokeniz"),
			strings.Contains(word, "passw"), strings.Contains(word, "pwd"), strings.Contains(word, "credential"),
			strings.Contains(word, "private"), strings.Contains(word, "passphrase"):
			return true
		case strings.Contains(word, "auth") && !strings.HasPrefix(word, "author") || strings.HasPrefix(word, "authoriz"):
			return true
		case word == "key" || word == "keys" || strings.HasSuffix(word, "key") && keyPrefixed(word):
			return true
		}
	}
	return false
}

// keyPrefixed is a one-word key name: apikey, secretkey, accesskey.
func keyPrefixed(word string) bool {
	for _, prefix := range []string{"api", "access", "secret", "private", "signing", "encryption", "master", "ssh", "license", "client", "server", "auth", "session"} {
		if word == prefix+"key" {
			return true
		}
	}
	return false
}

// words splits a name at separators and camelCase, lowercased.
func words(name string) []string {
	spaced := wordSplit.ReplaceAllString(name, "$1 $2")
	return strings.Fields(strings.ToLower(spaced))
}

// secretValue leaves out what cannot be a secret: empty, booleans, numbers, code.
func secretValue(value string) bool {
	if value[0] == '"' || value[0] == '\'' {
		inner := value[1 : len(value)-1]
		return inner != "" && inner != Masked
	}
	switch strings.ToLower(value) {
	case "true", "false", "null", "nil", "none", "undefined":
		return false
	}
	// The value stops before a `]`: an already masked one reads `[masked`.
	return !strings.Contains(value, Masked[:len(Masked)-1]) && !number.MatchString(value) && !plain.MatchString(value) &&
		!strings.ContainsAny(value, "()")
}

// envLine is a line of a .env file, after Claude Code's line number if any: the number, an `export`, the name, the
// separator, the value.
var (
	lineNumber = regexp.MustCompile(`^\s*[0-9]+(?:\t|→)`)
	envLine    = regexp.MustCompile(`^(\s*(?:export\s+)?[A-Za-z_][A-Za-z0-9_.\-]*\s*=\s*)(.*)$`)
)

// EnvFile masks every value of a .env-style file: each NAME=value keeps its name; comments and blank lines stay; any
// other line, such as a multi-line value's, is masked whole. Used on the agent's reads of a file named .env*.
func (m *Masker) EnvFile(s string) string {
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		prefix := lineNumber.FindString(line)
		rest := line[len(prefix):]
		trimmed := strings.TrimSpace(rest)
		switch {
		case trimmed == "" || strings.HasPrefix(trimmed, "#"):
			continue
		case envLine.MatchString(rest):
			parts := envLine.FindStringSubmatch(rest)
			if strings.TrimSpace(parts[2]) == "" {
				continue
			}
			m.remember(parts[2])
			lines[i] = prefix + parts[1] + Masked
		default:
			m.remember(rest)
			lines[i] = prefix + Masked
		}
	}
	return strings.Join(lines, "\n")
}
