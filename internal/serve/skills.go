package serve

import (
	"context"
	"errors"
	"time"

	"github.com/Zansuken/mimamori-agent/internal/drive"
)

// The commands and skills of an agent for the composer's menu (MIM-139, decision 0111, packages/protocol skills.ts):
// rule 5, tested against testdata/contract.

// skillsWithin is how long an agent is given: less than the server waits (the room's SKILLS_WITHIN).
const skillsWithin = 10 * time.Second

// SkillsListed answers a skills-list: the list, or why not.
type SkillsListed struct {
	Type    string         `json:"type"`
	Command string         `json:"command"`
	Skills  *[]drive.Skill `json:"skills,omitempty"`
	Failure string         `json:"failure,omitempty"`
}

func parseSkillsCommand(text string) (Command, error) {
	var ask struct {
		Type    string  `json:"type"`
		Command string  `json:"command"`
		Project string  `json:"project"`
		Agent   string  `json:"agent"`
		Thread  *string `json:"thread"`
	}
	if err := strict(text, &ask); err != nil {
		return Command{}, err
	}
	switch {
	case !drive.ValidID(ask.Command):
		return Command{}, errors.New("no command id")
	case ask.Project == "" || len(ask.Project) > maxProjectID:
		return Command{}, errors.New("no project id")
	case ask.Agent != drive.AgentClaude && ask.Agent != drive.AgentCodex && ask.Agent != drive.AgentAntigravity:
		return Command{}, errors.New("no list for this agent")
	case ask.Thread != nil && !drive.ValidID(*ask.Thread):
		return Command{}, errors.New("not a thread id")
	}
	command := Command{Type: ask.Type, ID: ask.Command, Project: ask.Project, Agent: ask.Agent}
	if ask.Thread != nil {
		command.Thread = *ask.Thread
	}
	return command, nil
}

// answerSkills reads an agent's list for a linked project. A failure is a code: what went wrong stays on the machine.
func answerSkills(ctx context.Context, opts Options, threads *drive.Manager, command Command) any {
	ctx, cancel := context.WithTimeout(ctx, skillsWithin)
	defer cancel()
	answer := SkillsListed{Type: "skills", Command: command.ID}
	folder, path, linked := linkedFolderPath(opts.Home, command.Project)
	if !linked {
		answer.Failure = "not-linked"
	} else if skills, failure := threads.Skills(ctx, command.Agent, path, folder, command.Thread); failure != "" {
		answer.Failure = failure
	} else {
		answer.Skills = &skills
	}
	// Neither a name nor a description is logged.
	if answer.Failure != "" {
		opts.Log("skills: %s", answer.Failure)
	}
	return answer
}
