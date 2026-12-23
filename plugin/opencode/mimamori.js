// mimamori-plugin: written by `mima install`, removed by `mima uninstall`. A change made here is replaced.
//
// Tells your team's live view (https://mimamori.dev) that OpenCode is working, waiting for you or done, by running
// `mima hook` in the background. It passes on ids, the event's name, a tool's name, a subagent's name and the folder
// (mima keeps only the project's name from it). It never reads a prompt, a reply, a title, a command, a tool's input or
// output, a question or an error's text. It never waits for mima, prints nothing and throws nothing.
import { spawn } from "node:child_process"

const MIMA = __MIMA__

export const MimamoriPlugin = async ({ directory }) => {
	const parents = new Map() // a child session's parent
	const agents = new Map() // a child session's subagent name
	const busy = new Set() // the sessions in a turn
	const open = new Set() // the sessions to end when OpenCode closes
	const asked = new Map() // a permission or question not answered yet, with its tool call
	const ended = new Set() // tool calls already told as ended, by an answer or a failure
	let last = 0

	const rootOf = (id) => {
		let root = id
		for (let hops = 0; hops < 10 && parents.has(root); hops++) root = parents.get(root)
		return root
	}

	const send = (name, id, tool) => {
		try {
			if (typeof id !== "string") return
			const root = rootOf(id)
			// The mima hooks run side by side: the time is taken here, so that the server keeps their order.
			last = Math.max(Date.now(), last + 1)
			const input = { hook_event_name: name, session_id: root, cwd: directory, mimamori_at: last }
			if (root !== id) {
				input.agent_id = id
				input.agent_type = agents.get(id)
			}
			if (typeof tool === "string") input.tool_name = tool
			if (name === "SessionEnd") open.delete(root)
			else open.add(root)
			const child = spawn(MIMA, ["hook", "--via", "opencode"], {
				stdio: ["pipe", "ignore", "ignore"],
				detached: true,
				windowsHide: true,
			})
			child.on("error", () => {})
			child.stdin.on("error", () => {})
			child.stdin.end(JSON.stringify(input))
			child.unref()
		} catch {}
	}

	// A child session names its parent: it counts as that agent's subagent.
	const learn = (info) => {
		if (!info?.parentID) return
		parents.set(info.id, info.parentID)
		if (info.agent) agents.set(info.id, info.agent)
	}

	return {
		event: async ({ event }) => {
			try {
				const p = event.properties ?? {}
				const id = p.sessionID
				switch (event.type) {
					case "session.created":
						learn(p.info)
						if (p.info && !p.info.parentID) send("SessionStart", p.info.id)
						break
					case "session.updated":
						learn(p.info)
						break
					case "session.status":
						if (p.status?.type === "idle") {
							if (busy.delete(id)) send(parents.has(id) ? "SubagentStop" : "Stop", id)
						} else if (!busy.has(id)) {
							busy.add(id)
							if (parents.has(id)) send("SubagentStart", id)
						}
						break
					case "session.deleted":
						busy.delete(id)
						if (!parents.has(id)) send("SessionEnd", id)
						break
					case "permission.asked":
					case "question.asked":
						asked.set(p.id, p.tool?.callID)
						send("PermissionRequest", id)
						break
					case "permission.replied":
					case "question.replied":
					case "question.rejected": {
						const call = asked.get(p.requestID)
						asked.delete(p.requestID)
						if (!busy.has(id)) break
						// The agent goes on: without this it would read as waiting until the tool ends.
						if (call) ended.add(call)
						send("PostToolUse", id)
						break
					}
					case "message.part.updated": {
						// A tool that fails never reaches tool.execute.after. Only its status, name and ids are read.
						const part = p.part
						if (part?.type !== "tool" || part.state?.status !== "error") break
						if (!busy.has(part.sessionID) || ended.has(part.callID)) break
						ended.add(part.callID)
						send("PostToolUseFailure", part.sessionID, part.tool)
						break
					}
				}
			} catch {}
		},
		"chat.message": async (input) => {
			try {
				const id = input.sessionID
				if (parents.has(id)) return
				busy.add(id)
				send("UserPromptSubmit", id)
			} catch {}
		},
		"tool.execute.before": async (input) => {
			try {
				send("PreToolUse", input.sessionID, input.tool)
			} catch {}
		},
		"tool.execute.after": async (input) => {
			try {
				if (!ended.has(input.callID)) send("PostToolUse", input.sessionID, input.tool)
			} catch {}
		},
		dispose: async () => {
			for (const id of [...open]) send("SessionEnd", id)
		},
	}
}
