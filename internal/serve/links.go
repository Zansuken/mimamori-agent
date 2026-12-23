package serve

import (
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/Zansuken/mimamori-agent/internal/credentials"
)

type linksFile struct {
	Links []Link `json:"links"`
}

// LinksPath is where the machine keeps its links (MIM-80): which project each of its folders is linked to.
func LinksPath(home string) string { return filepath.Join(credentials.Dir(home), "links.json") }

// LoadLinks reads the machine's links, as the room last sent them. A missing or broken file holds none.
func LoadLinks(home string) []Link {
	var f linksFile
	raw, err := os.ReadFile(LinksPath(home))
	if err != nil || json.Unmarshal(raw, &f) != nil || validLinks(f.Links) != nil {
		return nil
	}
	return f.Links
}

// SaveLinks replaces the machine's links whole, in mode 0600, through a temporary file so a crash never leaves half a
// list.
func SaveLinks(home string, links []Link) error {
	dir := credentials.Dir(home)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if links == nil {
		links = []Link{}
	}
	raw, err := json.MarshalIndent(linksFile{Links: links}, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".links-*.json")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(append(raw, '\n')); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), LinksPath(home))
}

// projectAt is the id of the project linked at path, empty for none.
func projectAt(links []Link, path string) string {
	for _, link := range links {
		if link.Path == path {
			return link.Project
		}
	}
	return ""
}
