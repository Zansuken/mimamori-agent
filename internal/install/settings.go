package install

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// object is a JSON object that keeps its keys in order, so that editing a person's settings.json moves nothing but
// the entries Mimamori adds or removes.
type object struct {
	keys   []string
	values map[string]json.RawMessage
}

func (o *object) UnmarshalJSON(data []byte) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return errors.New("not a JSON object")
	}
	o.keys, o.values = nil, map[string]json.RawMessage{}
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		key, _ := tok.(string)
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return err
		}
		if _, seen := o.values[key]; !seen {
			o.keys = append(o.keys, key)
		}
		o.values[key] = raw
	}
	if _, err := dec.Token(); err != nil {
		return err
	}
	if dec.More() {
		return errors.New("text after the JSON object")
	}
	return nil
}

func (o object) MarshalJSON() ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteByte('{')
	for i, key := range o.keys {
		if i > 0 {
			buf.WriteByte(',')
		}
		k, _ := json.Marshal(key)
		buf.Write(k)
		buf.WriteByte(':')
		buf.Write(o.values[key])
	}
	buf.WriteByte('}')
	return buf.Bytes(), nil
}

func (o *object) get(key string) (json.RawMessage, bool) {
	raw, ok := o.values[key]
	return raw, ok
}

func (o *object) set(key string, raw json.RawMessage) {
	if o.values == nil {
		o.values = map[string]json.RawMessage{}
	}
	if _, ok := o.values[key]; !ok {
		o.keys = append(o.keys, key)
	}
	o.values[key] = raw
}

func (o *object) remove(key string) {
	if _, ok := o.values[key]; !ok {
		return
	}
	delete(o.values, key)
	for i, k := range o.keys {
		if k == key {
			o.keys = append(o.keys[:i], o.keys[i+1:]...)
			break
		}
	}
}

// child reads a nested object; a missing or non-object value reads as empty.
func (o *object) child(key string) *object {
	var c object
	if raw, ok := o.get(key); ok && json.Unmarshal(raw, &c) == nil {
		return &c
	}
	return &object{values: map[string]json.RawMessage{}}
}

// setChild writes a nested object back, or removes its key once it is empty.
func (o *object) setChild(key string, c *object) {
	if len(c.keys) == 0 {
		o.remove(key)
		return
	}
	raw, _ := c.MarshalJSON()
	o.set(key, raw)
}

// settings is Claude Code's user settings file.
type settings struct {
	path    string
	doc     object
	existed bool
}

func readSettings(path string) (*settings, error) {
	s := &settings{path: path, doc: object{values: map[string]json.RawMessage{}}}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	s.existed = true
	if len(bytes.TrimSpace(raw)) == 0 {
		return s, nil
	}
	if err := json.Unmarshal(raw, &s.doc); err != nil {
		return nil, fmt.Errorf("%s is not valid JSON (%v): fix it, then run mima install again", path, err)
	}
	return s, nil
}

// marketplacePath is where the settings say the mimamori marketplace is, and whether they name it at all.
func (s *settings) marketplacePath() (path string, listed bool) {
	raw, listed := s.doc.child("extraKnownMarketplaces").get(MarketplaceName)
	var entry struct {
		Source struct{ Source, Path string }
	}
	if listed && json.Unmarshal(raw, &entry) == nil && entry.Source.Source == "directory" {
		return entry.Source.Path, true
	}
	return "", listed
}

// pluginEnabled is true when enabledPlugins turns Mimamori's plugin on; listed when it names it at all.
func (s *settings) pluginEnabled() (enabled, listed bool) {
	raw, listed := s.doc.child("enabledPlugins").get(PluginID)
	return listed && string(bytes.TrimSpace(raw)) == "true", listed
}

func (s *settings) addPlugin(marketplace string) {
	markets := s.doc.child("extraKnownMarketplaces")
	entry, _ := json.Marshal(map[string]any{"source": map[string]string{"source": "directory", "path": marketplace}})
	markets.set(MarketplaceName, entry)
	s.doc.setChild("extraKnownMarketplaces", markets)
	plugins := s.doc.child("enabledPlugins")
	plugins.set(PluginID, json.RawMessage("true"))
	s.doc.setChild("enabledPlugins", plugins)
}

func (s *settings) removePlugin() {
	markets := s.doc.child("extraKnownMarketplaces")
	markets.remove(MarketplaceName)
	s.doc.setChild("extraKnownMarketplaces", markets)
	plugins := s.doc.child("enabledPlugins")
	plugins.remove(PluginID)
	s.doc.setChild("enabledPlugins", plugins)
}

// save backs the file up next to itself, then writes it through a temporary file.
func (s *settings) save(now time.Time) error {
	mode := os.FileMode(0o644)
	if s.existed {
		info, err := os.Stat(s.path)
		if err != nil {
			return err
		}
		mode = info.Mode().Perm()
		original, err := os.ReadFile(s.path)
		if err != nil {
			return err
		}
		backup := s.path + ".mimamori-" + now.Format("20060102-150405") + ".bak"
		if err := os.WriteFile(backup, original, mode); err != nil {
			return fmt.Errorf("could not back up %s: %w", s.path, err)
		}
	}
	compact, _ := s.doc.MarshalJSON()
	var out bytes.Buffer
	if err := json.Indent(&out, compact, "", "  "); err != nil {
		return err
	}
	out.WriteByte('\n')
	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return err
	}
	return writeAtomic(s.path, out.Bytes(), mode)
}

// knownMarketplace reads Claude Code's own record of marketplaces. Versions before 2.1 kept a marketplace added with
// the claude command there only, not in settings.json.
func knownMarketplace(claudeDir string) (path string, listed bool) {
	raw, err := os.ReadFile(filepath.Join(claudeDir, "plugins", "known_marketplaces.json"))
	if err != nil {
		return "", false
	}
	var record map[string]struct {
		Source struct{ Source, Path string }
	}
	if json.Unmarshal(raw, &record) != nil {
		return "", false
	}
	entry, listed := record[MarketplaceName]
	if listed && entry.Source.Source == "directory" {
		return entry.Source.Path, true
	}
	return "", listed
}

// installedPlugin tells whether Claude Code's own record lists Mimamori's plugin.
func installedPlugin(claudeDir string) bool {
	raw, err := os.ReadFile(filepath.Join(claudeDir, "plugins", "installed_plugins.json"))
	if err != nil {
		return false
	}
	var record struct {
		Plugins map[string]json.RawMessage `json:"plugins"`
	}
	if json.Unmarshal(raw, &record) != nil {
		return false
	}
	_, ok := record.Plugins[PluginID]
	return ok
}
