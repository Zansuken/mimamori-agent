// Written by mima (decision 0080), loaded with `pi --mode rpc -e` for a thread driven from Mimamori, and nowhere else.
// Each call of a tool waits for mima's answer: mima lets it go ahead by the thread's permission mode, or asks the
// member, or refuses one that reaches its own files (decision 0121). Anything but "allow" blocks it. Changing this file changes nothing: mima writes it again before each turn.
// A turn whose owner lets it start helpers gets one MCP server more, for this process only (decision 0113).
export default function (pi: any) {
	const helpers = process.env.MIMA_PI_HELPERS
	delete process.env.MIMA_PI_HELPERS
	if (helpers) {
		const { name, ...server } = JSON.parse(helpers)
		pi.registerMcpServer(name, { ...server, exposure: "direct" })
	}
	pi.on("tool_call", async (event: any, ctx: any) => {
		// A subagent runs in a process this isn't in: only the `subagent` tool that gives it mima's gate may start one.
		if (event.toolName === "subagent" && !(globalThis as any).__mimaGates)
			return { block: true, reason: "Mimamori can't check what this subagent would do, so it doesn't run." }
		const ask = JSON.stringify({ tool: event.toolName, call: event.toolCallId, input: event.input })
		const answer = await ctx.ui.select(`mimamori:approval ${ask}`, ["allow", "deny"])
		if (String(answer).startsWith("closed:")) return { block: true, reason: String(answer).slice(7) }
		if (answer !== "allow") return { block: true, reason: "The member did not approve this call." }
	})
}
