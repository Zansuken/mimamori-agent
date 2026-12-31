package serve

import (
	"context"
	"errors"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/drive"
)

// The notes Claude Code keeps for itself, for the list a member opens in Settings, Memory (MIM-254, decision 0133,
// packages/protocol claude-notes.ts): rule 5, tested against testdata/contract.

// claudeNotesWithin is how long the look takes at most: less than the server waits (the room's CLAUDE_NOTES_WITHIN).
const claudeNotesWithin = 10 * time.Second

// maxClaudeNotesLeft is how far those that are not listed are counted.
const maxClaudeNotesLeft = 10_000

// ClaudeNotesListed answers a claude-notes-list.
type ClaudeNotesListed struct {
	Type    string             `json:"type"`
	Command string             `json:"command"`
	Notes   []drive.ClaudeNote `json:"notes"`
	Left    int                `json:"left"`
}

func parseClaudeNotesCommand(text string) (Command, error) {
	var ask struct {
		Type    string `json:"type"`
		Command string `json:"command"`
	}
	if err := strict(text, &ask); err != nil {
		return Command{}, err
	}
	if !drive.ValidID(ask.Command) {
		return Command{}, errors.New("no command id")
	}
	return Command{Type: ask.Type, ID: ask.Command}, nil
}

// answerClaudeNotes reads the notes of the projects linked here. Not one, nor how many there are, is logged. Nil when the
// scan was incomplete: what was not looked at must not read as "none", and the page says that the machine didn't answer.
func answerClaudeNotes(ctx context.Context, opts Options, threads *drive.Manager, command Command) any {
	ctx, cancel := context.WithTimeout(ctx, claudeNotesWithin)
	defer cancel()
	var linked []drive.LinkedProject
	for _, link := range LoadLinks(opts.Home) {
		if folder, _, ok := linkedFolderPath(opts.Home, link.Project); ok {
			linked = append(linked, drive.LinkedProject{Project: link.Project, Dir: folder})
		}
	}
	notes, left := threads.ClaudeNotes(ctx, linked)
	if notes == nil || ctx.Err() != nil {
		return nil
	}
	return ClaudeNotesListed{Type: "claude-notes", Command: command.ID, Notes: notes, Left: min(left, maxClaudeNotesLeft)}
}
