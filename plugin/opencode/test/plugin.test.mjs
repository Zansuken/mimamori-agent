import assert from "node:assert/strict"
import { readFileSync } from "node:fs"
import { test } from "node:test"

const source = readFileSync(new URL("../mimamori.js", import.meta.url), "utf8")

// The plugin with `mima`'s path filled in; `spawn` is replaced to see what would reach `mima hook`. Each stand-in
// exits at once unless `exits` is false: then the test ends it, with `calls[i].exit()`.
let loads = 0
async function load(mima, stubbed = true, { exits = true } = {}) {
	let code = source.replace("__MIMA__", JSON.stringify(mima))
	if (stubbed) code = code.replace('import { spawn } from "node:child_process"', "const spawn = (...args) => globalThis.__spawn(...args)")
	const calls = []
	globalThis.__spawn = (command, args, options) => {
		let stdin = ""
		const listeners = {}
		const call = {
			command,
			args,
			options,
			killed: false,
			input: () => JSON.parse(stdin),
			exit: () => listeners.exit?.(),
		}
		calls.push(call)
		return {
			on: (name, listener) => (listeners[name] = listener),
			unref() {},
			kill: () => {
				call.killed = true
				listeners.exit?.()
			},
			stdin: {
				on() {},
				end: (text) => {
					stdin = text
					if (exits) listeners.exit?.()
				},
			},
		}
	}
	const module = await import(`data:text/javascript,${encodeURIComponent(code)}#${++loads}`)
	const hooks = await module.MimamoriPlugin({ directory: "/Users/ada/code/acme-api" })
	const told = () => calls.map((call) => call.input())
	return { hooks, calls, names: () => told().map((input) => input.hook_event_name), told }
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

// Two subagents of one turn, both running.
async function parallel() {
	const loaded = await load("mima")
	const { hooks } = loaded
	await hooks["chat.message"]({ sessionID: "ses_1" })
	await hooks["tool.execute.before"]({ sessionID: "ses_1", tool: "task", callID: "t1" })
	await hooks["tool.execute.before"]({ sessionID: "ses_1", tool: "task", callID: "t2" })
	for (const id of ["ses_2", "ses_3"]) {
		await hooks.event(event("session.created", info(id, { parentID: "ses_1", agent: "general" })))
		await hooks.event(status(id, "busy"))
	}
	loaded.calls.length = 0
	return loaded
}
const ask = (hooks, id, sessionID, callID) =>
	hooks.event(event("permission.asked", { id, sessionID, tool: { callID } }))
const reply = (hooks, requestID, sessionID) =>
	hooks.event(event("permission.replied", { sessionID, requestID, reply: "once" }))
const short = (told) => told.map((one) => [one.hook_event_name, one.agent_id ?? "root"].join(" "))
const inOrder = (told) => {
	const times = told.map((one) => one.mimamori_at)
	assert.deepEqual(times, [...new Set(times)].sort())
}

test("while one subagent waits, what runs beside it does not end the wait", async () => {
	const { hooks, told } = await parallel()
	await ask(hooks, "per_1", "ses_2", "c1")
	await hooks["tool.execute.before"]({ sessionID: "ses_3", tool: "read", callID: "c2" })
	await hooks["tool.execute.after"]({ sessionID: "ses_3", tool: "read", callID: "c2" })
	await hooks.event(status("ses_3", "idle"))
	// The root's own call ends meanwhile: told once the wait is over, so that its open calls stay right.
	await hooks["tool.execute.after"]({ sessionID: "ses_1", tool: "task", callID: "t2" })
	assert.deepEqual(short(told()), ["PermissionRequest ses_2", "SubagentStop ses_3"])
	await reply(hooks, "per_1", "ses_2")
	assert.deepEqual(short(told()).slice(2), ["PostToolUse ses_2", "PostToolUse root"])
	inOrder(told())
})

test("with two requests open, the agent goes on only once the last one is answered", async () => {
	const { hooks, names, told } = await parallel()
	await ask(hooks, "per_1", "ses_2", "c1")
	await ask(hooks, "per_2", "ses_3", "c2")
	await reply(hooks, "per_1", "ses_2")
	await hooks["tool.execute.after"]({ sessionID: "ses_2", tool: "bash", callID: "c1" })
	assert.deepEqual(names(), ["PermissionRequest", "PermissionRequest"])
	await reply(hooks, "per_2", "ses_3")
	assert.deepEqual(short(told()).slice(2), ["PostToolUse ses_3"])
	await hooks["tool.execute.after"]({ sessionID: "ses_3", tool: "bash", callID: "c2" })
	assert.equal(names().length, 3)
})

test("a turn stopped with a request open ends, and nothing stays held", async () => {
	const { hooks, names } = await load("mima")
	await hooks["chat.message"]({ sessionID: "ses_1" })
	await hooks["tool.execute.before"]({ sessionID: "ses_1", tool: "bash", callID: "c1" })
	await ask(hooks, "per_1", "ses_1", "c1")
	// As seen on OpenCode 1.19.6: no reply, an error, then idle.
	await hooks.event(event("session.error", { sessionID: "ses_1" }))
	await hooks.event(status("ses_1", "idle"))
	await hooks["chat.message"]({ sessionID: "ses_1" })
	await hooks["tool.execute.before"]({ sessionID: "ses_1", tool: "read", callID: "c2" })
	assert.deepEqual(names(), [
		"UserPromptSubmit",
		"PreToolUse",
		"PermissionRequest",
		"Stop",
		"UserPromptSubmit",
		"PreToolUse",
	])
})

test("a subagent that stops or is deleted with its request open no longer holds the wait", async () => {
	for (const gone of [status("ses_2", "idle"), event("session.deleted", info("ses_2", { parentID: "ses_1" }))]) {
		const { hooks, told } = await parallel()
		await ask(hooks, "per_1", "ses_2", "c1")
		await hooks["tool.execute.after"]({ sessionID: "ses_1", tool: "task", callID: "t2" })
		await hooks.event(gone)
		assert.deepEqual(short(told()).slice(0, 3), ["PermissionRequest ses_2", "PostToolUse ses_2", "PostToolUse root"])
	}
})

test("a slower mima hook is waited for, so the next does not overtake it", async (t) => {
	t.mock.timers.enable({ apis: ["setTimeout"] })
	const { hooks, calls, names } = await load("mima", true, { exits: false })
	await hooks["chat.message"]({ sessionID: "ses_1" })
	await hooks["tool.execute.before"]({ sessionID: "ses_1", tool: "read", callID: "c1" })
	await hooks["tool.execute.after"]({ sessionID: "ses_1", tool: "read", callID: "c1" })
	t.mock.timers.tick(900)
	assert.equal(calls.length, 1)
	calls[0].exit()
	assert.equal(calls.length, 2)
	calls[1].exit()
	assert.deepEqual(names(), ["UserPromptSubmit", "PreToolUse", "PostToolUse"])
})

test("a mima that hangs holds the next back for a second, is stopped after ten, and does not pile up", async (t) => {
	t.mock.timers.enable({ apis: ["setTimeout"] })
	const { hooks, calls } = await load("mima", true, { exits: false })
	for (let i = 0; i < 500; i++) await hooks["tool.execute.before"]({ sessionID: "ses_1", tool: "read" })
	for (let second = 0; second < 30; second++) t.mock.timers.tick(1000)
	assert.equal(calls.length, 31)
	assert.ok(calls.filter((call) => !call.killed).length <= 11)
	await hooks.dispose()
	// Fifty waiting at most, and the end of the session.
	assert.ok(calls.length <= 31 + 51, String(calls.length))
})

test("a missing mima holds nothing back", async () => {
	const { hooks } = await load("/nowhere/mima", false)
	const started = Date.now()
	for (let i = 0; i < 20; i++) await hooks["tool.execute.before"]({ sessionID: "ses_1", tool: "read" })
	await hooks.dispose()
	assert.ok(Date.now() - started < 1000)
})

test("closing starts at once everything left, in order, the end included", async () => {
	const { hooks, calls, names, told } = await load("mima", true, { exits: false })
	await hooks["chat.message"]({ sessionID: "ses_1" })
	await hooks["tool.execute.before"]({ sessionID: "ses_1", tool: "read", callID: "c1" })
	await hooks["tool.execute.after"]({ sessionID: "ses_1", tool: "read", callID: "c1" })
	await hooks.event(status("ses_1", "idle"))
	assert.equal(calls.length, 1)
	await hooks.dispose()
	assert.deepEqual(names(), ["UserPromptSubmit", "PreToolUse", "PostToolUse", "Stop", "SessionEnd"])
	inOrder(told())
})
