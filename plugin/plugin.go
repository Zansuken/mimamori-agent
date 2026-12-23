// Package plugin holds the Claude Code, Cursor and OpenCode plugins that `mima install` writes (decision 0017). They are
// embedded in mima, so the plugin always matches the binary and installing needs no download.
//
// In every file, __MIMA__ stands for the installed binary's path and __VERSION__ for the plugin's version, both
// filled in by internal/install.
package plugin

import "embed"

// Files: claude/ is a local Claude Code marketplace holding the plugin mimamori, written to ~/.mimamori/plugin;
// cursor/ is the Cursor plugin, written to ~/.cursor/plugins/local/mimamori in the layout tested in MIM-16.
//
// opencode/mimamori.js is OpenCode's plugin (MIM-114), written to its global plugins folder; opencode/test is not
// shipped.
//
// editor/extension is the editor extension (MIM-4), packed into a VSIX by internal/install; editor/test is not shipped.
//
//go:embed all:claude all:cursor editor/extension opencode/mimamori.js
var Files embed.FS
