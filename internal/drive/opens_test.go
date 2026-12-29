package drive

import (
	"os"
	"regexp"
)

// namedFile is a file as an agent is told of it (files.go).
var namedFile = regexp.MustCompile(`(?m)^- "([^"\n]+)" \([^)\n]+\)$`)

// opensFiles is what a stand-in agent does with the files its prompt names, when MIMA_FAKE_CODEX_OPENS says where to note
// it: it opens each one and writes down what it read.
func opensFiles(prompt string) {
	note := os.Getenv("MIMA_FAKE_CODEX_OPENS")
	if note == "" {
		return
	}
	var read []byte
	for _, found := range namedFile.FindAllStringSubmatch(prompt, -1) {
		raw, err := os.ReadFile(found[1])
		if err != nil {
			raw = []byte("could not open it")
		}
		read = append(read, raw...)
	}
	_ = os.WriteFile(note, read, 0o600)
}
