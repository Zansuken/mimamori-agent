import assert from "node:assert/strict"
import { createRequire } from "node:module"
import { test } from "node:test"

const require = createRequire(import.meta.url)
const { applyMessage, sessionLine, statusText, tree } = require("../extension/view.js")

const now = Date.parse("2026-12-08T12:00:00Z")
const ago = (minutes) => new Date(now - minutes * 60_000).toISOString()
const session = (key, userId, state, since, extra = {}) => ({
	key,
	userId,
	tool: "claude-code",
	project: "acme",
	state,
	since,
	toolName: null,
	...extra,
})
const members = [
	{ userId: "u-ada", name: "Ada" },
	{ userId: "u-bob", name: "Bob" },
	{ userId: "u-me", name: "Me" },
]

test("the live feed: a snapshot replaces, a session updates, gone removes", () => {
	let sessions = applyMessage(new Map(), { type: "snapshot", sessions: [session("a", "u-ada", "working", ago(1))] })
	sessions = applyMessage(sessions, { type: "session", session: session("b", "u-bob", "waiting", ago(2)) })
	sessions = applyMessage(sessions, { type: "session", session: session("a", "u-ada", "idle", ago(0)) })
	assert.deepEqual([...sessions.keys()], ["a", "b"])
	assert.equal(sessions.get("a").state, "idle")
	sessions = applyMessage(sessions, { type: "gone", key: "a" })
	assert.deepEqual([...sessions.keys()], ["b"])
	assert.equal(applyMessage(sessions, { type: "unknown" }).size, 1)
})

test("waiting sessions come first, oldest first, then each member, the signed-in one first", () => {
	const sessions = applyMessage(new Map(), {
		type: "snapshot",
		sessions: [
			session("1", "u-bob", "working", ago(5)),
			session("2", "u-ada", "waiting", ago(1)),
			session("3", "u-me", "probably-waiting", ago(3)),
			session("4", "u-ada", "ended", ago(9)),
		],
	})
	const groups = tree(sessions, members, "u-me")
	assert.deepEqual(
		groups.map((group) => [group.label, group.sessions.map((s) => s.key)]),
		[
			["Look at now", ["3", "2"]],
			["You", ["3"]],
			["Ada", ["2"]],
			["Bob", ["1"]],
		],
	)
})

test("a session's line: the project under a member, the member too under Look at now; the tools in the tooltip", () => {
	const waiting = session("1", "u-ada", "waiting", ago(4), { tool: "grok", toolName: "Bash" })
	const underAda = sessionLine(waiting, members, "u-me", { now })
	assert.equal(underAda.label, "acme")
	assert.equal(underAda.description, "Waiting for someone · 4 min")
	assert.equal(underAda.tooltip, "acme · Ada\nWaiting for someone for 4 min\nGrok, using Bash")
	assert.equal(sessionLine(waiting, members, "u-me", { withMember: true, now }).label, "acme · Ada")
	const unknown = session("2", "u-x", "idle", ago(0), { project: null })
	assert.equal(sessionLine(unknown, members, "u-me", { withMember: true, now }).label, "No project · Someone new")
})

test("the status bar counts the sessions waiting, and hides when none do", () => {
	assert.equal(statusText(new Map()), null)
	const sessions = applyMessage(new Map(), {
		type: "snapshot",
		sessions: [
			session("1", "u-ada", "waiting", ago(1)),
			session("2", "u-bob", "probably-waiting", ago(1)),
			session("3", "u-bob", "working", ago(1)),
		],
	})
	assert.equal(statusText(sessions), "$(mimamori-mark) 2 waiting")
})
