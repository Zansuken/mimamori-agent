// Written by mima (decision 0080), loaded with `pi --mode rpc -e` for a thread driven from Mimamori, and nowhere else.
// Each call of a tool waits for mima's answer: mima lets it go ahead by the thread's permission mode, or asks the
// member. Anything but "allow" blocks it. Changing this file changes nothing: mima writes it again before each turn.
export default function (pi: any) {
	pi.on("tool_call", async (event: any, ctx: any) => {
		const ask = JSON.stringify({ tool: event.toolName, call: event.toolCallId, input: event.input })
		const answer = await ctx.ui.select(`mimamori:approval ${ask}`, ["allow", "deny"])
		if (answer !== "allow") return { block: true, reason: "The member did not approve this call." }
	})
}
