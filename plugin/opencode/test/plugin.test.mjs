import assert from "node:assert/strict"
import { readFileSync } from "node:fs"
import { test } from "node:test"

const source = readFileSync(new URL("../mimamori.js", import.meta.url), "utf8")

// The plugin with `mima`'s path filled in; `spawn` is replaced to see what would reach `mima hook`.
async function load(mima, stubbed = true) {
	let code = source.replace("__MIMA__", JSON.stringify(mima))
	if (stubbed) code = code.replace('import { spawn } from "node:child_process"', "const spawn = (...args) => globalThis.__spawn(...args)")
	const calls = []
	globalThis.__spawn = (command, args, options) => {
		let stdin = ""
		calls.push({ command, args, options, input: () => JSON.parse(stdin) })
		return {
			on() {},
			unref() {},
			stdin: { on() {}, end: (text) => (stdin = text) },
		}
	}
	const module = await import(`data:text/javascript,${encodeURIComponent(code)}`)
	const hooks = await module.MimamoriPlugin({ directory: "/Users/ada/code/acme-api" })
	return { hooks, calls, names: () => calls.map((call) => call.input().hook_event_name) }
}

const event = (type, properties) => ({ event: { type, properties } })
const status = (sessionID, type) => event("session.status", { sessionID, status: { type } })
const info = (id, extra = {}) => ({ sessionID: id, info: { id, title: "SECRET title", ...extra } })

test("a turn: started, working, waiting, working again, done, ended on close", async () => {
	const { hooks, calls, names } = await load("/home/ada/.mimamori/bin/mima")
	await hooks.event(event("session.created", info("ses_1")))
	await hooks["chat.message"]({ sessionID: "ses_1" }, { parts: [{ text: "SECRET prompt" }] })
	await hooks.event(status("ses_1", "busy"))
	await hooks["tool.execute.before"](
		{ sessionID: "ses_1", tool: "bash", callID: "c1" },
		{ args: { command: "SECRET" } },
	)
	await hooks.event(
		event("permission.asked", {
			id: "per_1",
			sessionID: "ses_1",
			patterns: ["SECRET"],
			metadata: { command: "SECRET" },
			tool: { callID: "c1" },
		}),
	)
	await hooks.event(event("permission.replied", { sessionID: "ses_1", requestID: "per_1", reply: "once" }))
	await hooks["tool.execute.after"]({ sessionID: "ses_1", tool: "bash", callID: "c1", args: { command: "SECRET" } })
	await hooks.event(status("ses_1", "idle"))
	await hooks.event(status("ses_1", "idle"))
	await hooks.dispose()
	assert.deepEqual(names(), [
		"SessionStart",
		"UserPromptSubmit",
		"PreToolUse",
		"PermissionRequest",
		"PostToolUse",
		"Stop",
		"SessionEnd",
	])
	for (const call of calls) {
		assert.deepEqual(call.args, ["hook", "--via", "opencode"])
		assert.deepEqual(call.options, { stdio: ["pipe", "ignore", "ignore"], detached: true, windowsHide: true })
		assert.ok(!JSON.stringify(call.input()).includes("SECRET"), JSON.stringify(call.input()))
		assert.equal(call.input().cwd, "/Users/ada/code/acme-api")
		assert.equal(call.input().session_id, "ses_1")
	}
	const times = calls.map((call) => call.input().mimamori_at)
	assert.deepEqual(times, [...new Set(times)].sort())
})

test("a question waits, and a refusal ends the wait", async () => {
	const { hooks, names } = await load("mima")
	await hooks["chat.message"]({ sessionID: "ses_1" })
	await hooks["tool.execute.before"]({ sessionID: "ses_1", tool: "question", callID: "c1" }, {})
	await hooks.event(
		event("question.asked", {
			id: "que_1",
			sessionID: "ses_1",
			questions: [{ question: "SECRET?" }],
			tool: { callID: "c1" },
		}),
	)
	await hooks.event(event("question.rejected", { sessionID: "ses_1", requestID: "que_1" }))
	await hooks.event(status("ses_1", "idle"))
	assert.deepEqual(names(), ["UserPromptSubmit", "PreToolUse", "PermissionRequest", "PostToolUse", "Stop"])
})

test("a failed tool is told as ended, once, and never after the turn", async () => {
	const { hooks, calls, names } = await load("mima")
	await hooks["chat.message"]({ sessionID: "ses_1" })
	await hooks["tool.execute.before"]({ sessionID: "ses_1", tool: "read", callID: "c1" }, {})
	const part = {
		type: "tool",
		tool: "read",
		callID: "c1",
		sessionID: "ses_1",
		state: { status: "error", error: "SECRET" },
	}
	await hooks.event(event("message.part.updated", { part }))
	await hooks.event(event("message.part.updated", { part }))
	await hooks.event(status("ses_1", "idle"))
	await hooks.event(event("message.part.updated", { part: { ...part, callID: "c2" } }))
	assert.deepEqual(names(), ["UserPromptSubmit", "PreToolUse", "PostToolUseFailure", "Stop"])
	assert.ok(!JSON.stringify(calls[2].input()).includes("SECRET"))
})

test("a child session is a subagent of its parent, never a second agent", async () => {
	const { hooks, calls, names } = await load("mima")
	await hooks["chat.message"]({ sessionID: "ses_1" })
	await hooks.event(event("session.created", info("ses_2", { parentID: "ses_1", agent: "general" })))
	await hooks["chat.message"]({ sessionID: "ses_2" })
	await hooks.event(status("ses_2", "busy"))
	await hooks.event(event("permission.asked", { id: "per_1", sessionID: "ses_2" }))
	await hooks.event(event("permission.replied", { sessionID: "ses_2", requestID: "per_1" }))
	await hooks.event(status("ses_2", "idle"))
	await hooks.event(event("session.deleted", info("ses_2", { parentID: "ses_1" })))
	assert.deepEqual(names(), ["UserPromptSubmit", "SubagentStart", "PermissionRequest", "PostToolUse", "SubagentStop"])
	for (const call of calls.slice(1)) {
		const input = call.input()
		assert.deepEqual([input.session_id, input.agent_id, input.agent_type], ["ses_1", "ses_2", "general"])
	}
})

test("a deleted session ends", async () => {
	const { hooks, names } = await load("mima")
	await hooks.event(event("session.created", info("ses_1")))
	await hooks.event(event("session.deleted", info("ses_1")))
	await hooks.dispose()
	assert.deepEqual(names(), ["SessionStart", "SessionEnd"])
})

test("a missing mima, or an event of an unexpected shape, throws and prints nothing", async (t) => {
	const printed = []
	for (const name of ["log", "error", "warn"]) t.mock.method(console, name, (...args) => printed.push(args))
	const { hooks } = await load("/nowhere/mima", false)
	await hooks.event(event("session.created", info("ses_1")))
	await hooks.event({ event: { type: "session.status" } })
	await hooks.event({})
	await hooks["chat.message"]()
	await hooks["tool.execute.before"]()
	await hooks["tool.execute.after"]()
	await hooks.dispose()
	await new Promise((done) => setTimeout(done, 200))
	assert.deepEqual(printed, [])
})

test("the file marks itself as mima's on its first line", () => {
	assert.ok(source.startsWith("// mimamori-plugin:"))
})
