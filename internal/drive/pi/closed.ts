// Written by mima (decision 0121) and loaded in the `pi` process of a subagent, which mima's own extension isn't in.
// Each of its calls is judged by `mima closed-gate`, which refuses one that reaches mima's own files; a call that can't
// be judged doesn't run either. Changing this file changes nothing: mima writes it again before each turn.
import { spawnSync } from "node:child_process"

const UNCHECKED = "Mimamori couldn't check this call, so it doesn't run."

export default function (pi: any) {
	let gate: { program: string; word: string } | null = null
	try {
		gate = JSON.parse(process.env.MIMA_PI_GATE ?? "null")
	} catch {
		// Then nothing runs: see below.
	}
	pi.on("tool_call", (event: any, ctx: any) => {
		// A subagent of a subagent would start without this.
		if (!gate || event.toolName === "subagent") return { block: true, reason: UNCHECKED }
		const input = JSON.stringify({ tool_name: event.toolName, tool_input: event.input, cwd: ctx.cwd })
		const run = spawnSync(gate.program, ["closed-gate", gate.word], { input, encoding: "utf8", timeout: 20_000, windowsHide: true })
		if (run.status !== 0) return { block: true, reason: UNCHECKED }
		if (run.stdout.trim() === "") return
		try {
			return { block: true, reason: JSON.parse(run.stdout).hookSpecificOutput.permissionDecisionReason }
		} catch {
			return { block: true, reason: UNCHECKED }
		}
	})
}
