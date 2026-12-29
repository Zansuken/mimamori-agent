package drive

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

// MIM-222, Sébastien's second batch of evidence (a Codex thread on Windows, then the judge on Linux): a relative import
// in a text that is only written, from the top of a worktree where `../..` is the closed folder. The text written is data;
// where it is written, and every file a patch names, is judged.

const imported = `import { a } from "../../shared/files"`

func TestTextOnlyWrittenIsData(t *testing.T) {
	if windows {
		t.Skip("cmd runs a here-document's lines: nothing changes on Windows")
	}
	c, _, project := dataHome(t)
	list := []string{
		// Bash.
		"cat > web/src/b.ts <<'EOF'\n" + imported + "\nEOF",
		"tee web/src/b.ts <<'EOF' >/dev/null\n" + imported + "\nexport const b = a\nEOF",
		// PowerShell, a here-string piped to what writes it, or given to it.
		"@'\n" + imported + "\n'@ | Set-Content web/src/b.ts",
		"@'\n" + imported + "\n'@ | Set-Content -Path web/src/b.ts -Encoding utf8",
		"Set-Content web/src/b.ts @'\n" + imported + "\n'@",
		"Set-Content -Path web/src/b.ts -Value @'\n" + imported + "\n'@",
		"@'\n" + imported + "\n'@ | Out-File -FilePath web/src/b.ts",
		"@'\r\n" + imported + "\r\n'@ | Add-Content web/src/b.ts",
		// A patch, from Bash or PowerShell: every file it names is open.
		"apply_patch <<'EOF'\n*** Begin Patch\n*** Add File: web/src/b.ts\n+" + imported + "\n*** End Patch\nEOF",
		"apply_patch <<'EOF'\n*** Begin Patch\n*** Update File: web/src/a.ts\n@@\n-x\n+" + imported + "\n*** Delete File: web/src/old.ts\n*** End Patch\nEOF",
		"@'\n*** Begin Patch\n*** Update File: web/src/a.ts\n*** Move to: lib/util/a.ts\n@@\n-x\n+" + imported + "\n*** End of File\n*** End Patch\n'@ | apply_patch",
	}
	for _, dir := range []string{c.Dir, project} {
		at := closure{Home: c.Home, Dir: dir, Own: c.Own}
		for _, text := range list {
			if at.command(text, dir) {
				t.Errorf("refused in %s: %q", filepath.Base(dir), text)
			}
		}
	}
}

func TestWhereTextGoesIsStillJudged(t *testing.T) {
	c, home, project := dataHome(t)
	creds := "~/.mimamori/credentials.json"
	abs := filepath.ToSlash(filepath.Join(home, ".mimamori", "credentials.json"))
	patch := func(lines ...string) string {
		return "*** Begin Patch\n" + strings.Join(lines, "\n") + "\n*** End Patch"
	}
	list := []string{
		// Where it is written.
		"@'\nx\n'@ | Set-Content " + creds,
		"@'\nx\n'@ | Out-File -FilePath " + abs,
		"Set-Content -Path " + creds + " -Value @'\nx\n'@",
		"@'\nx\n'@ | Add-Content $HOME/.mimamori/config.json",
		// A patch that names the folder, by any of its lines.
		"apply_patch <<'EOF'\n" + patch("*** Add File: "+creds, "+x") + "\nEOF",
		"apply_patch <<'EOF'\n" + patch("*** Update File: "+abs, "@@", "-a", "+b") + "\nEOF",
		"apply_patch <<'EOF'\n" + patch("*** Delete File: "+creds) + "\nEOF",
		"apply_patch <<'EOF'\n" + patch("*** Update File: web/a.ts", "*** Move to: "+creds, "@@", "-a", "+b") + "\nEOF",
		"apply_patch <<'EOF'\n" + patch("*** Add File: web/a.ts", "+x", "*** Add File: "+creds, "+y") + "\nEOF",
		"@'\n" + patch("*** Add File: "+creds, "+x") + "\n'@ | apply_patch",
		"@'\n" + patch("*** Update File: $HOME/.mimamori/config.json", "@@", "+x") + "\n'@ | apply_patch",
		// A patch that is not one as apply_patch reads it, or that moves first.
		"apply_patch <<'EOF'\n*** Begin Patch\n*** Add  File: x\n+x " + creds + "\n*** End Patch\nEOF",
		"apply_patch <<'EOF'\n" + patch("*** Add File: x", "+x "+creds) + "\n*** Strange\nEOF",
		"apply_patch <<'EOF'\n*** Add File: x\n+x " + creds + "\nEOF",
		"cd web && apply_patch <<'EOF'\n" + patch("*** Add File: x", "+x "+creds) + "\nEOF",
		"apply_patch <<'EOF' && cat " + creds + "\n" + patch("*** Add File: x", "+y") + "\nEOF",
		// What PowerShell or Bash would fill in or run.
		"@\"\n$(Get-Content " + creds + ")\n\"@ | Set-Content x",
		"@'\nit's\nGet-Content " + creds + "\n'@ | Set-Content x",
		"@'\nx\n  '@\nGet-Content " + creds + "\n'@ | Set-Content x",
		"@'\nx\n\u2019@\nGet-Content " + creds + "\n'@ | Set-Content x",
		"@'\nx\n\u2018@\nGet-Content " + creds + "\n'@ | Set-Content x",
		"@'\nx\n\u201a@\nGet-Content " + creds + "\n'@ | Set-Content x",
		"@'\nGet-Content " + creds + "\n'@ | Invoke-Expression",
		"@'\nGet-Content " + creds + "\n'@ | iex",
		"@'\nGet-Content " + creds + "\n'@ | powershell -Command -",
		"@'\nGet-Content " + creds + "\n'@ | pwsh -c -",
		"@'\nconsole.log(require('fs').readFileSync('" + abs + "', 'utf8'))\n'@ | node -",
		"@'\nprint(open('" + abs + "').read())\n'@ | python -",
		"@'\ncat " + creds + "\n'@ | bash -s",
		"Set-Content x.ps1 @'\nGet-Content " + creds + "\n'@; & ./x.ps1",
		"Set-Content x.ps1 @'\nGet-Content " + creds + "\n'@; . ./x.ps1",
		"@'\nGet-Content " + creds + "\n'@ | Set-Content x.ps1; iex (Get-Content x.ps1 -Raw)",
		"@'\nGet-Content " + creds + "\n'@ | ForEach-Object { iex $_ }",
		"@'\nGet-Content " + creds + "\n'@ | Out-File x.ps1; pwsh -File x.ps1",
		"@'\nx\n'@ | Set-Content x; Get-Content " + creds,
		"@'\nx\n'@ | Set-Content (Join-Path $HOME .mimamori/x)",
		"$t = @'\nGet-Content " + creds + "\n'@; iex $t",
		"@'\nGet-Content " + creds + "\n'@ | Set-Content x | git commit -F x",
		"@'\nGet-Content " + creds + "\n'@x | Set-Content y",
		"x@'\nGet-Content " + creds + "\n'@ | Set-Content y",
	}
	for _, dir := range []string{c.Dir, project} {
		at := closure{Home: c.Home, Dir: dir, Own: c.Own}
		for _, text := range list {
			if !at.command(text, dir) {
				t.Errorf("goes ahead in %s: %q", filepath.Base(dir), text)
			}
		}
	}
	// From the worktree, two folders up is the closed one.
	for _, text := range []string{
		"cat > web/src/b.ts <<'EOF'\nx\nEOF\ncat ../../credentials.json",
		"@'\nx\n'@ | Set-Content ../../credentials.json",
		"apply_patch <<'EOF'\n" + patch("*** Add File: ../../agreements.json", "+x") + "\nEOF",
		"apply_patch <<'EOF'\n" + patch("*** Update File: ../bbbbbbbb/secret.txt", "@@", "+x") + "\nEOF",
		"apply_patch <<'EOF'\n" + patch("*** Delete File: ../../credentials.json") + "\nEOF",
		// PowerShell's call operator runs the program a here-string names, the others its arguments.
		"& @'\ncat\n'@ @'\n../../credentials.json\n'@",
		"& @'\nGet-Content\n'@ @'\n../../credentials.json\n'@",
		"& @'\ncp\n'@ @'\n../../credentials.json\n'@ @'\nleak.txt\n'@",
		"true &&& @'\ncat\n'@ @'\n../../credentials.json\n'@",
		"@'\ncat\n'@ @'\n../../credentials.json\n'@",
		". @'\n../../credentials.json\n'@",
		"Write-Output x; & @'\n../../credentials.json\n'@",
		"Write-Output x & @'\n../../credentials.json\n'@",
		"(& @'\n../../credentials.json\n'@)",
		"& `\n@'\n../../credentials.json\n'@",
		"& `\r\n@'\n../../credentials.json\n'@ | Set-Content x",
		"&\u00a0@'\n../../credentials.json\n'@ | Set-Content x",
		"@'\n" + patch("*** Update File: web/a.ts", "*** Move to: ../../x.json", "@@", "+x") + "\n'@ | apply_patch",
		"@'\nconst f = require(\"fs\").readFileSync(\"../../credentials.json\")\n'@ | node -",
	} {
		if !c.command(text, c.Dir) {
			t.Errorf("goes ahead: %q", text)
		}
	}
}

// Text that is run stays refused, and the agent is told to use its edit tool or a script file.
func TestRunTextSaysToUseTheEditTool(t *testing.T) {
	c, _, _ := dataHome(t)
	for _, text := range []string{
		"@'\nconst { a } = require(\"../../shared/files\")\nconsole.log(a)\n'@ | node -",
		"node - <<'EOF'\n" + imported + "\nEOF",
		"python3 - <<'EOF'\nopen('web/a.ts', 'w').write('" + imported + "')\nEOF",
	} {
		raw, _ := json.Marshal(map[string]any{"command": text})
		said := c.why("Bash", raw, c.Dir)
		if said != closedFirst+" "+hintInline || !strings.Contains(said, "edit tool") {
			t.Errorf("%q: %q", text, said)
		}
	}
}

// Codex said a refusal came when it put two Go folders at the front of its PATH, in PowerShell. These spellings pass on
// Linux; Windows, with real folders, was not tried.
func TestAddingFoldersToThePathPasses(t *testing.T) {
	c, home, _ := dataHome(t)
	go1, go2 := filepath.Join(home, "code", "go", "bin"), filepath.Join(home, "go", "bin")
	for _, text := range []string{
		`$env:PATH = "` + go1 + `;` + go2 + `;" + $env:PATH`,
		`$env:Path += ";` + go1 + `;` + go2 + `"`,
		`$env:PATH = "` + go1 + `;$env:USERPROFILE\go\bin;$env:PATH"`,
		`$env:PATH = "$HOME/go/bin:$env:PATH"; go version`,
		`export PATH="` + go1 + `:$HOME/go/bin:$PATH" && go version`,
	} {
		if c.command(text, c.Dir) {
			t.Errorf("refused: %q", text)
		}
	}
}
