package drive

// Helper threads (MIM-135, decision 0113). A driven thread whose owner allows it, the lead, asks this daemon to start
// others, its helpers, to write to them, list, read and stop them. Nothing happens without the room's yes to each ask,
// and a lead names its helpers by their number: it has no way to name another thread.

const (
	// MaxHelpers is how many a lead may start in all (packages/protocol MAX_HELPERS).
	MaxHelpers = 10
	// MaxHelperWhy bounds the room's reason (packages/protocol MAX_HELPER_WHY).
	MaxHelperWhy = 500

	// FromHelper and FromLead are who wrote a prompt its owner did not (packages/protocol PromptEntry.from).
	FromHelper = "helper"
	FromLead   = "lead"
)

// What a lead may ask (packages/protocol HelperAction).
const (
	helperStart   = "start"
	helperMessage = "message"
	helperList    = "list"
	helperRead    = "read"
	helperStop    = "stop"
)

// Why the room says a lead may not have its results yet (packages/protocol HelperWait).
const (
	waitOff   = "off"
	waitLimit = "limit"
	waitLater = "later"
)

// ValidHelperWait checks that reason.
func ValidHelperWait(why string) bool { return why == waitOff || why == waitLimit || why == waitLater }

// HelperOf says which thread a helper helps, and its number there.
type HelperOf struct {
	Lead   string
	Number int
}

// HelperAsk is packages/protocol RunnerHelperAsk: what a lead's agent asks, its text masked.
type HelperAsk struct {
	Thread, Ask, Action string
	Helper              int
	Agent, Model, Mode  string
	Text                string
}

// HelperAnswer is the room's to an ask it gives no thread command for: packages/protocol RunnerHelperAnswer.
type HelperAnswer struct {
	Ask string
	OK  bool
	Why string
}

// HelperClaim asks the room for an idle lead's turn on its helpers' results.
type HelperClaim struct{ Thread, Claim string }

// HelperGo is the room's answer to it: packages/protocol RunnerHelperGo.
type HelperGo struct {
	Claim       string
	OK          bool
	Why         string
	Model, Mode string
	Rules       *Rules
}
