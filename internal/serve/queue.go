package serve

import (
	"errors"

	"github.com/Zansuken/mimamori-agent/internal/drive"
)

// What waits for a turn on a thread, told to its owner's page (MIM-245, decision 0130, packages/protocol queue.ts):
// rule 5, tested against testdata/contract.

// QueueTold answers a thread-queue: the messages that wait in order, and those a restart left unsent.
type QueueTold struct {
	Type    string             `json:"type"`
	Command string             `json:"command"`
	Waiting []drive.QueueEntry `json:"waiting"`
	Unsent  []drive.QueueEntry `json:"unsent"`
}

func parseQueueCommand(text string) (Command, error) {
	var ask struct {
		Type    string `json:"type"`
		Command string `json:"command"`
		Thread  string `json:"thread"`
	}
	if err := strict(text, &ask); err != nil {
		return Command{}, err
	}
	if !drive.ValidID(ask.Command) || !drive.ValidID(ask.Thread) {
		return Command{}, errors.New("no command id, or not a thread id")
	}
	return Command{Type: ask.Type, ID: ask.Command, Thread: ask.Thread}, nil
}

func answerQueue(threads *drive.Manager, command Command) any {
	return queueTold(command, threads.Queue(command.Thread))
}

// queueTold is the answer, with a list that is empty told as one, never as nothing.
func queueTold(command Command, report drive.QueueReport) QueueTold {
	answer := QueueTold{Type: "queue", Command: command.ID, Waiting: report.Waiting, Unsent: report.Unsent}
	if answer.Waiting == nil {
		answer.Waiting = []drive.QueueEntry{}
	}
	if answer.Unsent == nil {
		answer.Unsent = []drive.QueueEntry{}
	}
	return answer
}
