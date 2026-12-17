package serve

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/Zansuken/mimamori-agent/internal/logo"
)

// The channel's logo messages (MIM-87, decision 0077; packages/protocol logos.ts): rule 5, tested against
// testdata/contract/runner and testdata/contract/runner-commands.

// ProjectLogo answers a `logo` command. Logo is a LogoFile, "same" when the room's copy is still right, or nil when the
// repository has none.
type ProjectLogo struct {
	Type    string `json:"type"`
	Project string `json:"project"`
	Logo    any    `json:"logo"`
}

// LogoFile is the image: its place in the repository and its bytes, in base64.
type LogoFile struct {
	Path string `json:"path"`
	Data []byte `json:"data"`
}

var logoHash = regexp.MustCompile(`^[0-9a-f]{64}$`)

func parseLogoAsk(text string) (Command, error) {
	// Project and hash are both required; the hash may be null.
	var ask struct {
		Type    string   `json:"type"`
		Project string   `json:"project"`
		Hash    nullable `json:"hash"`
	}
	if err := strict(text, &ask); err != nil {
		return Command{}, err
	}
	if ask.Project == "" || len(ask.Project) > maxProjectID {
		return Command{}, errors.New("a logo without a project")
	}
	if !ask.Hash.given || (ask.Hash.value != "" && !logoHash.MatchString(ask.Hash.value)) {
		return Command{}, errors.New("not a hash")
	}
	return Command{Type: "logo", Project: ask.Project, Hash: ask.Hash.value}, nil
}

// nullable is a string that may be null, and tells one left out.
type nullable struct {
	given bool
	value string
}

func (n *nullable) UnmarshalJSON(raw []byte) error {
	text := string(raw)
	n.given = true
	if text == "null" {
		return nil
	}
	if len(text) < 3 || !strings.HasPrefix(text, `"`) {
		return errors.New("not a string")
	}
	n.value = strings.Trim(text, `"`)
	return nil
}

// logoOf reads the logo of a project linked on this machine. It only looks in that project's linked folder: the room
// names a project, never a path. An error means there is nothing to say: no such link, or a folder that can't be read,
// which is not a repository without a logo.
func logoOf(home string, ask Command) (ProjectLogo, error) {
	for _, link := range LoadLinks(home) {
		if link.Project != ask.Project {
			continue
		}
		found, err := logo.Find(filepath.Join(home, filepath.FromSlash(strings.TrimPrefix(link.Path, "~"))))
		if err != nil {
			return ProjectLogo{}, errors.New("its folder can't be opened")
		}
		answer := ProjectLogo{Type: "logo", Project: ask.Project}
		if found == nil {
			return answer, nil
		}
		hash := sha256.Sum256(found.Data)
		if hex.EncodeToString(hash[:]) == ask.Hash {
			answer.Logo = "same"
		} else {
			answer.Logo = LogoFile{Path: found.Path, Data: found.Data}
		}
		return answer, nil
	}
	return ProjectLogo{}, errors.New("not linked on this machine")
}
