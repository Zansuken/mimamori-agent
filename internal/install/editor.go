package install

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/Zansuken/mimamori-agent/internal/credentials"
	"github.com/Zansuken/mimamori-agent/plugin"
)

// The editor extension (MIM-4, decision 0026): Mimamori's side bar view and status bar item in the Grok Build editor
// (formerly Cursor). mima builds its VSIX from the embedded files and installs it with the editor's own command.
const (
	// ExtensionID is the extension's publisher.name.
	ExtensionID = "mimamori.mimamori"
	// DefaultAPI is the server the extension reads when this machine is not linked.
	DefaultAPI = "https://mimamori.dev"
)

// EditorApps are where the editor's command is looked for when it is not on the PATH (checked on 2026-12-08: the Grok
// Build app still names its command cursor, under Contents/Resources/app/bin).
func EditorApps(home, goos string) []string {
	if goos != "darwin" {
		return nil
	}
	var paths []string
	for _, root := range []string{"/Applications", filepath.Join(home, "Applications")} {
		for _, app := range []string{"Grok Build.app", "Cursor.app"} {
			paths = append(paths, filepath.Join(root, app, "Contents", "Resources", "app", "bin", "cursor"))
		}
	}
	return paths
}

// editorCLI is the editor's command: cursor on the PATH, else in one of opts.EditorApps.
func editorCLI(opts Options) string {
	if path, err := opts.LookPath("cursor"); err == nil {
		return path
	}
	for _, path := range opts.EditorApps {
		if info, err := os.Stat(path); err == nil && !info.IsDir() {
			return path
		}
	}
	return ""
}

// extensionsDir is where the editor unpacks extensions, one folder per publisher.name-version.
func (m machine) extensionsDir() string { return filepath.Join(m.opts.Home, ".cursor", "extensions") }

// installedExtensions are the folders of Mimamori's extension in the editor, any version.
func (m machine) installedExtensions() []string {
	matches, _ := filepath.Glob(filepath.Join(m.extensionsDir(), ExtensionID+"-*"))
	return matches
}

// renderEditor is the extension's files, by path within the VSIX's extension/ folder, and its version. The server is the
// machine's link, so the extension reads the same Mimamori as the hooks send to. The version is 1.0.N, N from a hash of
// the files, so the editor sees each change as a new version.
func renderEditor(home string) (map[string][]byte, string) {
	api := DefaultAPI
	if creds, err := credentials.Load(home); err == nil {
		api = creds.API
	}
	const root = "editor/extension"
	files := map[string][]byte{}
	_ = fs.WalkDir(plugin.Files, root, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		raw, err := plugin.Files.ReadFile(path)
		if err != nil {
			return err
		}
		files[strings.TrimPrefix(path, root+"/")] = bytes.ReplaceAll(raw, []byte("__API__"), []byte(api))
		return nil
	})
	paths := make([]string, 0, len(files))
	for path := range files {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	hash := sha256.New()
	for _, path := range paths {
		_, _ = fmt.Fprintf(hash, "%s\n%s\n", path, files[path])
	}
	version := fmt.Sprintf("1.0.%d", binary.BigEndian.Uint32(hash.Sum(nil))>>1)
	for path, raw := range files {
		files[path] = bytes.ReplaceAll(raw, []byte("__VERSION__"), []byte(version))
	}
	return files, version
}

// vsix packs the extension as the editor's --install-extension reads it: a manifest, the content types, and the files
// under extension/.
func vsix(files map[string][]byte, version string) ([]byte, error) {
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	add := func(name string, raw []byte) error {
		f, err := w.Create(name)
		if err != nil {
			return err
		}
		_, err = f.Write(raw)
		return err
	}
	if err := add("extension.vsixmanifest", []byte(fmt.Sprintf(vsixManifest, version))); err != nil {
		return nil, err
	}
	if err := add("[Content_Types].xml", []byte(contentTypes)); err != nil {
		return nil, err
	}
	paths := make([]string, 0, len(files))
	for path := range files {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	for _, path := range paths {
		if err := add("extension/"+path, files[path]); err != nil {
			return nil, err
		}
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

const vsixManifest = `<?xml version="1.0" encoding="utf-8"?>
<PackageManifest Version="2.0.0" xmlns="http://schemas.microsoft.com/developer/vsx-schema/2011" xmlns:d="http://schemas.microsoft.com/developer/vsx-schema-design/2011">
	<Metadata>
		<Identity Language="en-US" Id="mimamori" Version="%s" Publisher="mimamori" />
		<DisplayName>Mimamori</DisplayName>
		<Icon>extension/media/icon.png</Icon>
		<Description xml:space="preserve">Your team's coding agents, live: which work, which wait for someone.</Description>
		<Properties>
			<Property Id="Microsoft.VisualStudio.Code.Engine" Value="^1.90.0" />
		</Properties>
	</Metadata>
	<Installation>
		<InstallationTarget Id="Microsoft.VisualStudio.Code"/>
	</Installation>
	<Dependencies/>
	<Assets>
		<Asset Type="Microsoft.VisualStudio.Code.Manifest" Path="extension/package.json" Addressable="true" />
		<Asset Type="Microsoft.VisualStudio.Services.Icons.Default" Path="extension/media/icon.png" Addressable="true" />
	</Assets>
</PackageManifest>
`

const contentTypes = `<?xml version="1.0" encoding="utf-8"?>
<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension=".json" ContentType="application/json"/><Default Extension=".js" ContentType="application/javascript"/><Default Extension=".svg" ContentType="image/svg+xml"/><Default Extension=".png" ContentType="image/png"/><Default Extension=".woff" ContentType="font/woff"/><Default Extension=".vsixmanifest" ContentType="text/xml"/></Types>
`

// installEditor is the step that installs the extension when the editor's command is found and the version installed
// differs.
func (m machine) installEditor() []step {
	if m.editorCLI == "" {
		return nil
	}
	files, version := renderEditor(m.opts.Home)
	if isDir(filepath.Join(m.extensionsDir(), ExtensionID+"-"+version)) {
		return nil
	}
	verb := "Install"
	if len(m.installedExtensions()) > 0 {
		verb = "Update"
	}
	return []step{{fmt.Sprintf("%s the Mimamori extension in the editor (cursor --install-extension)", verb), func(ctx context.Context) error {
		raw, err := vsix(files, version)
		if err != nil {
			return err
		}
		dir, err := os.MkdirTemp("", "mimamori-vsix-")
		if err != nil {
			return err
		}
		defer func() { _ = os.RemoveAll(dir) }()
		path := filepath.Join(dir, "mimamori-"+version+".vsix")
		if err := os.WriteFile(path, raw, 0o644); err != nil {
			return err
		}
		return m.runEditor(ctx, "--install-extension", path, "--force")
	}}}
}

// uninstallEditor is the step that removes the extension, when it is installed and the editor's command is found.
func (m machine) uninstallEditor() []step {
	if m.editorCLI == "" || len(m.installedExtensions()) == 0 {
		return nil
	}
	return []step{{"Remove the Mimamori extension from the editor (cursor --uninstall-extension " + ExtensionID + ")", func(ctx context.Context) error {
		return m.runEditor(ctx, "--uninstall-extension", ExtensionID)
	}}}
}

func (m machine) runEditor(ctx context.Context, args ...string) error {
	out, err := m.opts.Run(ctx, m.opts.Home, m.editorCLI, args...)
	if err != nil {
		return fmt.Errorf("cursor %s failed: %v\n%s", strings.Join(args, " "), err, bytes.TrimSpace(out))
	}
	return nil
}

// checkEditor is the extension's state, for mima status.
func (m machine) checkEditor() Tool {
	tool := Tool{Name: "Editor extension", State: NotFound}
	if m.editorCLI == "" {
		return tool
	}
	tool.State = Missing
	if len(m.installedExtensions()) > 0 {
		tool.State = OutOfDate
		if _, version := renderEditor(m.opts.Home); isDir(filepath.Join(m.extensionsDir(), ExtensionID+"-"+version)) {
			tool.State = Installed
		}
	}
	return tool
}
