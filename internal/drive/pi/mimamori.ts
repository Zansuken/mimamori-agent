// Written by mima (decision 0080), loaded with `pi --mode rpc -e` for a thread driven from Mimamori, and nowhere else.
// Each call of a tool waits for mima's answer: mima lets it go ahead by the thread's permission mode, or asks the
// member, or refuses one that reaches its own files (decision 0121). Anything but "allow" blocks it. Changing this file changes nothing: mima writes it again before each turn.
// A turn whose owner lets it start helpers gets one MCP server more, for this process only (decision 0113).
// `mima` may also give it the rules by which a provider's answer says that a plan's usage limit is reached (decision 0115):
// a provider, a status, a header value and where the reset is. It says so to `mima` in a notification of one number, the
// time of the reset in milliseconds (0 when it isn't given), never a header, a body or a name. No rule today: no provider
// can be told for sure from a status and headers alone, so then it listens to nothing.
export default function (pi: any) {
	let limits: any[] = []
	try {
		const given = JSON.parse(process.env.MIMA_PI_LIMITS ?? "[]")
		if (Array.isArray(given)) limits = given
	} catch {}
	delete process.env.MIMA_PI_LIMITS
	if (limits.length > 0)
		pi.on("after_provider_response", (event: any, ctx: any) => {
			// The event names no provider: it is the model's, so a local model, which no rule names, is never a limit.
			const provider = ctx?.model?.provider
			const rule = limits.find((r: any) => r.provider === provider && r.status === event.status && event.headers?.[r.header] === r.equals)
			if (!rule) return
			const given = Number(event.headers?.[rule.reset])
			const at = Number.isFinite(given) && given > 0 ? (rule.unit === "epoch" ? given * 1000 : Date.now() + given * 1000) : 0
			ctx.ui.notify(`mimamori:limit ${Math.round(at)}`, "info")
		})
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
