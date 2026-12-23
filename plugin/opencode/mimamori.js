// mimamori-plugin: written by `mima install`, removed by `mima uninstall`. A change made here is replaced.
//
// Tells your team's live view (https://mimamori.dev) that OpenCode is working, waiting for you or done, by running
// `mima hook` in the background. It passes on ids, the event's name, a tool's name, a subagent's name and the folder
// (mima keeps only the project's name from it). It never reads a prompt, a reply, a title, a command, a tool's input or
// output, a question or an error's text. OpenCode never waits for mima; this prints nothing and throws nothing.
import { spawn } from "node:child_process"

const MIMA = __MIMA__

const NEXT_AFTER = 1000 // a mima hook still running then no longer holds the next one back
const GIVE_UP_AFTER = 10000 // and is stopped then
const MOST = 50 // calls kept waiting; past that, the oldest is dropped
// What would tell the view that the agent goes on: not told while a request of its own waits for an answer.
const ENDS_A_WAIT = new Set(["UserPromptSubmit", "PreToolUse", "PostToolUse", "PostToolUseFailure"])

export const MimamoriPlugin = async ({ directory }) => {
	const parents = new Map() // a child session's parent
	const agents = new Map() // a child session's subagent name
	const busy = new Set() // the sessions in a turn
	const open = new Set() // the sessions to end when OpenCode closes
	const asked = new Map() // a permission or question not answered yet, with its session and tool call
	const held = new Map() // a root's own events, told once its requests are answered
	const queue = [] // the inputs waiting for the mima hook before them
	let running = false
	let closing = false
	const ended = new Set() // tool calls already told as ended, by an answer or a failure
	let last = 0

	const rootOf = (id) => {
		let root = id
		for (let hops = 0; hops < 10 && parents.has(root); hops++) root = parents.get(root)
		return root
	}

	const start = (input, done) => {
		try {
			const child = spawn(MIMA, ["hook", "--via", "opencode"], {
				stdio: ["pipe", "ignore", "ignore"],
				detached: true,
				windowsHide: true,
			})
			const stop = setTimeout(() => child.kill(), GIVE_UP_AFTER)
			stop.unref?.()
			const over = () => {
				clearTimeout(stop)
				done()
			}
			child.on("error", over)
			child.on("exit", over)
			child.stdin.on("error", () => {})
			child.stdin.end(input)
			child.unref()
		} catch {
			done()
		}
	}

	// One mima hook after the other, so that the events reach its queue in order. Nothing here is awaited.
	const next = () => {
		if (running || !queue.length) return
		running = true
		let moved = false
		let limit
		const move = () => {
			if (moved) return
			moved = true
			clearTimeout(limit)
			running = false
			next()
		}
		limit = setTimeout(move, NEXT_AFTER)
		limit.unref?.()
		start(queue.shift(), move)
	}

	const waits = (root) => [...asked.values()].some((request) => rootOf(request.session) === root)

	const send = (name, id, tool) => {
		try {
			if (typeof id !== "string") return
			const root = rootOf(id)
			if (ENDS_A_WAIT.has(name) && waits(root)) {
				// A subagent's events change nothing but the state: only the root's own count its open calls.
				const list = held.get(root) ?? []
				if (id === root && name !== "UserPromptSubmit" && list.length < MOST) {
					held.set(root, [...list, [name, id, tool]])
				}
				return
			}
			// Taken here, not when mima starts: the server orders a session's events by it.
			last = Math.max(Date.now(), last + 1)
			const input = { hook_event_name: name, session_id: root, cwd: directory, mimamori_at: last }
			if (root !== id) {
				input.agent_id = id
				input.agent_type = agents.get(id)
			}
			if (typeof tool === "string") input.tool_name = tool
			if (name === "SessionEnd") open.delete(root)
			else open.add(root)
			if (closing) return start(JSON.stringify(input), () => {})
			queue.push(JSON.stringify(input))
			if (queue.length > MOST) queue.shift()
			next()
		} catch {}
	}

	// The last request is answered: what was held is told.
	const resume = (root) => {
		const list = held.get(root) ?? []
		held.delete(root)
		for (const one of list) send(...one)
	}

	// A session's requests are over without a reply: it was stopped, failed or deleted.
	const drop = (id) => {
		const root = rootOf(id)
		let dropped = false
		for (const [key, request] of asked) {
			if (id === root ? rootOf(request.session) !== root : request.session !== id) continue
			asked.delete(key)
			dropped = true
		}
		// The root's turn is over, or starts again: nothing of it is left to tell.
		if (id === root) return held.delete(root)
		if (dropped && !waits(root)) {
			send("PostToolUse", id)
			resume(root)
		}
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
							drop(id)
							if (busy.delete(id)) send(parents.has(id) ? "SubagentStop" : "Stop", id)
						} else if (!busy.has(id)) {
							busy.add(id)
							if (parents.has(id)) send("SubagentStart", id)
						}
						break
					case "session.deleted":
						drop(id)
						busy.delete(id)
						if (!parents.has(id)) send("SessionEnd", id)
						break
					case "permission.asked":
					case "question.asked":
						asked.set(p.id, { session: id, call: p.tool?.callID })
						send("PermissionRequest", id)
						break
					case "permission.replied":
					case "question.replied":
					case "question.rejected": {
						const call = asked.get(p.requestID)?.call
						asked.delete(p.requestID)
						// Another request still waits: this call's end comes from its own hook.
						if (!busy.has(id) || waits(rootOf(id))) break
						// The agent goes on: without this it would read as waiting until the tool ends.
						if (call) ended.add(call)
						send("PostToolUse", id)
						resume(rootOf(id))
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
				if (!busy.has(id)) drop(id)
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
		// OpenCode closes: everything left starts now, in order, so that the end is not lost.
		dispose: async () => {
			closing = true
			while (queue.length) start(queue.shift(), () => {})
			for (const id of [...open]) send("SessionEnd", id)
		},
	}
}
