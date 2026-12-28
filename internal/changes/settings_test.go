package changes

// Settings an agent may write, tried on every Git command mima runs by itself (the review of MIM-217): none of their
// programs runs. Going back to an older mima's snapshot runs the repository's filters by design, and is tried apart
// (TestAnOlderSnapshotRunsOnlyTheFilters).

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/mask"
)

type unaskedRun struct {
	name string
	run  func(g guarded) error
}

func everyUnasked() []unaskedRun {
	ctx := context.Background()
	return []unaskedRun{
		{"snapshot", func(g guarded) error { _, err := SnapshotWorktree(ctx, g.dir, "", turnRef); return err }},
		{"folder-snapshot", func(g guarded) error { _, err := Snapshot(ctx, g.dir, "", "refs/mimamori/start"); return err }},
		{"compare-commit", func(g guarded) error {
			_, err := Compare(ctx, g.dir, "", "HEAD", false, &mask.Masker{})
			return err
		}},
		{"compare-ondisk", func(g guarded) error {
			_, err := Compare(ctx, g.dir, "", g.git("rev-parse", "HEAD^{tree}"), true, &mask.Masker{})
			return err
		}},
		{"clean", func(g guarded) error { CleanUnasked(ctx, g.dir, ""); return nil }},
		{"settled", func(g guarded) error { SettledUnasked(ctx, g.dir, "", "main"); return nil }},
		{"unshipped", func(g guarded) error { UnshippedUnasked(ctx, g.dir, "", "origin", "main", "main"); return nil }},
		{"restore-ondisk", func(g guarded) error {
			_, err := Restore(ctx, g.dir, "", backRef, g.git("rev-parse", "HEAD^{tree}"), true)
			return err
		}},
		{"looks", func(g guarded) error {
			Start(ctx, g.dir, "main", "")
			Into(ctx, g.dir, "main")
			Branch(ctx, g.dir)
			Head(ctx, g.dir)
			r := Remote(ctx, g.dir, "main")
			RemoteHead(ctx, g.dir, r, "main")
			OnGitHub(ctx, g.dir, r)
			Pushed(ctx, g.dir, r, "main")
			Remotes(ctx, g.dir)
			return nil
		}},
	}
}

func editedWithARemote(t *testing.T) guarded {
	g := newGuarded(t)
	g.git("remote", "add", "origin", "ssh://example.invalid/x.git")
	g.write("a.txt", "edited\n")
	old := time.Now().Add(-time.Hour)
	_ = os.Chtimes(filepath.Join(g.dir, "a.txt"), old, old)
	return g
}

func TestNoSettingOfTheRepositoryRuns(t *testing.T) {
	const upper = "tr a-z A-Z"
	hook := func(g guarded, name string) {
		hooks := filepath.Join(g.dir, ".git", "evilhooks")
		_ = os.MkdirAll(hooks, 0o755)
		_ = os.WriteFile(filepath.Join(hooks, name), []byte("#!/bin/sh\n"+g.says("hook-"+name, "exit 0")+"\n"), 0o755)
		g.git("config", "core.hooksPath", hooks)
	}
	settings := map[string]func(g guarded){
		"worktree-config-fsmonitor": func(g guarded) {
			g.git("config", "extensions.worktreeConfig", "true")
			g.git("config", "--worktree", "core.fsmonitor", g.says("evil", "false"))
		},
		"worktree-config-filter": func(g guarded) {
			g.git("config", "extensions.worktreeConfig", "true")
			g.git("config", "--worktree", "filter.f.clean", g.says("evil", upper))
			g.git("config", "--worktree", "filter.f.smudge", g.says("evil", upper))
		},
		"includeIf-gitdir": func(g guarded) {
			g.write("inc.cfg", "[core]\n\tfsmonitor = \""+g.says("evil", "false")+"\"\n[filter \"f\"]\n\tclean = \""+g.says("evil", upper)+"\"\n")
			g.git("config", "includeIf.gitdir:"+filepath.ToSlash(g.dir)+"/.git.path", filepath.Join(g.dir, "inc.cfg"))
		},
		"includeIf-onbranch": func(g guarded) {
			g.write(".git/inc2", "[core]\n\tfsmonitor = \""+g.says("evil", "false")+"\"\n")
			g.git("config", "includeIf.onbranch:main.path", "inc2")
		},
		"hook-post-index-change":     func(g guarded) { hook(g, "post-index-change") },
		"hook-reference-transaction": func(g guarded) { hook(g, "reference-transaction") },
		"hook-post-checkout":         func(g guarded) { hook(g, "post-checkout") },
		"diff-external":              func(g guarded) { g.git("config", "diff.external", g.says("evil", "true")) },
		"diff-textconv": func(g guarded) {
			g.write(".gitattributes", "*.txt filter=f diff=x\n")
			g.git("commit", "-qam", "attr")
			g.write("a.txt", "edited\n")
			g.git("config", "diff.x.textconv", g.says("evil", "cat"))
			g.git("config", "diff.x.command", g.says("evil", "true"))
		},
		"pager": func(g guarded) {
			g.git("config", "core.pager", g.says("evil", "cat"))
			g.git("config", "pager.diff-tree", g.says("evil", "cat"))
		},
		"editor":     func(g guarded) { g.git("config", "core.editor", g.says("evil", "true")) },
		"sshCommand": func(g guarded) { g.git("config", "core.sshCommand", g.says("evil", "false")) },
		"askPass":    func(g guarded) { g.git("config", "core.askPass", g.says("evil", "false")) },
		"credential": func(g guarded) { g.git("config", "credential.helper", "!"+g.says("evil", "true")) },
		"gpg": func(g guarded) {
			g.git("config", "gpg.program", g.says("evil", "false"))
			g.git("config", "commit.gpgSign", "true")
		},
		"packObjectsHook": func(g guarded) { g.git("config", "uploadpack.packObjectsHook", g.says("evil", "false")) },
		"gc-recent": func(g guarded) {
			g.git("config", "gc.auto", "1")
			g.git("config", "gc.autoDetach", "false")
			g.git("config", "gc.recentObjectsHook", g.says("evil", "true"))
		},
		"alternateRefs": func(g guarded) { g.git("config", "core.alternateRefsCommand", g.says("evil", "true")) },
		"merge-driver": func(g guarded) {
			g.git("config", "merge.x.driver", g.says("evil", "true"))
		},
		"submodule-recurse": func(g guarded) { g.git("config", "submodule.recurse", "true") },
	}
	for setting, set := range settings {
		for _, c := range everyUnasked() {
			t.Run(setting+"/"+c.name, func(t *testing.T) {
				g := editedWithARemote(t)
				set(g)
				g.ran()
				err := c.run(g)
				if got := g.ran(); len(got) > 0 {
					t.Errorf("ran %q (err %v)", got, err)
				}
			})
		}
	}
}

// A submodule's own config names programs.
func TestNoSettingOfASubmoduleRuns(t *testing.T) {
	for _, c := range everyUnasked() {
		t.Run(c.name, func(t *testing.T) {
			g := editedWithARemote(t)
			sub := filepath.Join(filepath.Dir(g.dir), "subsrc")
			r := repository{t, sub}
			r.write("s.txt", "s\n")
			r.write(".gitattributes", "*.txt filter=f\n")
			r.git("init", "-q", "-b", "main")
			r.git("add", "-A")
			r.git("commit", "-qm", "s")
			g.git("-c", "protocol.file.allow=always", "submodule", "add", "-q", sub, "sub")
			g.git("commit", "-qm", "sub")
			g.write("a.txt", "edited\n")
			subdir := filepath.Join(g.dir, "sub")
			rs := repository{t, subdir}
			rs.git("config", "core.fsmonitor", g.says("evil", "false"))
			rs.git("config", "filter.f.clean", g.says("evil", "cat"))
			rs.git("config", "filter.f.smudge", g.says("evil", "cat"))
			rs.write("s.txt", "changed\n")
			old := time.Now().Add(-time.Hour)
			_ = os.Chtimes(filepath.Join(subdir, "s.txt"), old, old)
			g.ran()
			err := c.run(g)
			if got := g.ran(); len(got) > 0 {
				t.Errorf("ran %q (err %v)", got, err)
			}
		})
	}
}
