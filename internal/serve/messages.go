package serve

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/Zansuken/mimamori-agent/internal/gitfolders"
)

// The channel's Git folders messages (MIM-80, packages/protocol RunnerGitFolders and RunnerCommand): rule 5, tested
// against testdata/contract/runner and testdata/contract/runner-commands.

// GitFolders is the daemon's report of its Git folders, after each hello and on each `scan`.
type GitFolders struct {
	Type   string            `json:"type"`
	Report gitfolders.Report `json:"report"`
}

// NewGitFolders wraps a report for the channel.
func NewGitFolders(report gitfolders.Report) GitFolders {
	return GitFolders{Type: "git-folders", Report: report}
}

// Link is one of the machine's links: a project's id and the home-relative folder it is linked to.
type Link struct {
	Project string `json:"project"`
	Path    string `json:"path"`
}

// Command is a message from the room: `scan`, or `links` with the machine's whole list.
type Command struct {
	Type  string
	Links []Link
}

// maxProjectID bounds a project's id, as the server does.
const maxProjectID = 64

// ErrUnknownCommand is a message of a type this mima does not know: a newer server's, ignored.
var ErrUnknownCommand = errors.New("unknown command")

// ParseCommand reads a message from the room as strictly as packages/protocol writes it.
func ParseCommand(text string) (Command, error) {
	var head struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal([]byte(text), &head); err != nil {
		return Command{}, err
	}
	switch head.Type {
	case "scan":
		var scan struct {
			Type string `json:"type"`
		}
		if err := strict(text, &scan); err != nil {
			return Command{}, err
		}
		return Command{Type: "scan"}, nil
	case "links":
		var links struct {
			Type  string `json:"type"`
			Links []Link `json:"links"`
		}
		if err := strict(text, &links); err != nil {
			return Command{}, err
		}
		if err := validLinks(links.Links); err != nil {
			return Command{}, err
		}
		return Command{Type: "links", Links: links.Links}, nil
	}
	return Command{}, ErrUnknownCommand
}

func strict(text string, v any) error {
	decoder := json.NewDecoder(bytes.NewReader([]byte(text)))
	decoder.DisallowUnknownFields()
	return decoder.Decode(v)
}

func validLinks(links []Link) error {
	if links == nil {
		return errors.New("no link list")
	}
	if len(links) > gitfolders.MaxFolders {
		return fmt.Errorf("%d links", len(links))
	}
	seen := make(map[string]bool, len(links))
	for _, link := range links {
		if link.Project == "" || len(link.Project) > maxProjectID {
			return errors.New("a link without a project")
		}
		if !gitfolders.ValidPath(link.Path) || seen[link.Path] {
			return errors.New("a link's path is not a home-relative folder, or is there twice")
		}
		seen[link.Path] = true
	}
	return nil
}
