// What the editor extension shows, as pure functions of the team's live sessions (MIM-4, decision 0026). Kept apart from
// extension.js so it runs without the editor: agent/plugin/editor/test/view.test.mjs.
"use strict"

/** The states that mean someone is expected: the Team page's "Look at now" (spec MIM-14). */
const WAITING_STATES = ["waiting", "probably-waiting"]

const STATE_LABELS = {
	working: "Working",
	waiting: "Waiting for someone",
	"probably-waiting": "Probably waiting",
	"your-turn": "Your turn",
	idle: "Idle",
	ended: "Ended",
}

const TOOL_LABELS = { "claude-code": "Claude Code", cursor: "Cursor", grok: "Grok" }

/** The editor's built-in icon and theme colour for each state. */
const STATE_ICONS = {
	working: ["sync", "charts.blue"],
	waiting: ["bell", "charts.orange"],
	"probably-waiting": ["watch", "charts.yellow"],
	"your-turn": ["check", "charts.green"],
	idle: ["circle-outline", "disabledForeground"],
	ended: ["circle-slash", "disabledForeground"],
}

function isWaiting(state) {
	return WAITING_STATES.includes(state)
}

function stateLabel(state) {
	return STATE_LABELS[state] ?? state
}

function toolLabel(tool) {
	return TOOL_LABELS[tool] ?? tool
}

/** How long since `iso`: "under a minute", "4 min", "2 h 5 min", "3 days", as on the Team page. */
function durationLabel(iso, now = Date.now()) {
	const minutes = Math.floor(Math.max(0, now - Date.parse(iso)) / 60_000)
	if (minutes < 1) return "under a minute"
	if (minutes < 60) return `${minutes} min`
	const hours = Math.floor(minutes / 60)
	if (hours < 24) return minutes % 60 === 0 ? `${hours} h` : `${hours} h ${minutes % 60} min`
	const days = Math.floor(hours / 24)
	return days === 1 ? "1 day" : `${days} days`
}

/** Applies one message of the live feed to the sessions by key, and returns the new map. */
function applyMessage(sessions, message) {
	if (message?.type === "snapshot" && Array.isArray(message.sessions)) {
		return new Map(message.sessions.map((session) => [session.key, session]))
	}
	const next = new Map(sessions)
	if (message?.type === "session" && message.session) next.set(message.session.key, message.session)
	if (message?.type === "gone" && typeof message.key === "string") next.delete(message.key)
	return next
}

/**
 * The tree: "Look at now" first when something waits (oldest first), then one group per member with sessions, the
 * signed-in member first, then by name. Ended sessions are left out, as on the Team page's summary.
 */
function tree(sessions, members, me) {
	const live = [...sessions.values()].filter((session) => session.state !== "ended")
	const names = new Map(members.map((member) => [member.userId, member.name]))
	const byName = new Intl.Collator("en", { sensitivity: "base" })
	const groups = []
	const waiting = live.filter((session) => isWaiting(session.state)).sort((a, b) => a.since.localeCompare(b.since))
	if (waiting.length > 0) groups.push({ id: "waiting", label: "Look at now", sessions: waiting })
	const people = [...new Set(live.map((session) => session.userId))].sort((a, b) => {
		if (a === me) return -1
		if (b === me) return 1
		return byName.compare(names.get(a) ?? "", names.get(b) ?? "")
	})
	for (const userId of people) {
		const own = live
			.filter((session) => session.userId === userId)
			.sort((a, b) => (a.project ?? "￿").localeCompare(b.project ?? "￿") || a.key.localeCompare(b.key))
		const name = userId === me ? "You" : (names.get(userId) ?? "Someone new")
		groups.push({ id: `member:${userId}`, label: name, sessions: own })
	}
	return groups
}

/**
 * One session's line. Under a member, the project only; under "Look at now", the project and the member. Then the state
 * and how long, short enough for a narrow side bar; the tool and the agent's current tool go to the tooltip.
 */
function sessionLine(session, members, me, { withMember = false, now = Date.now() } = {}) {
	const who = session.userId === me ? "You" : (members.find((m) => m.userId === session.userId)?.name ?? "Someone new")
	const project = session.project ?? "No project"
	const using = session.toolName ? `, using ${session.toolName}` : ""
	return {
		label: withMember ? `${project} · ${who}` : project,
		description: `${stateLabel(session.state)} · ${durationLabel(session.since, now)}`,
		tooltip: `${project} · ${who}\n${stateLabel(session.state)} for ${durationLabel(session.since, now)}\n${toolLabel(session.tool)}${using}`,
		icon: STATE_ICONS[session.state] ?? STATE_ICONS.idle,
	}
}

/** The status bar's text, or null to hide it: the number of sessions waiting. */
function statusText(sessions) {
	const count = [...sessions.values()].filter((session) => isWaiting(session.state)).length
	return count === 0 ? null : `$(mimamori-mark) ${count} waiting`
}

module.exports = { applyMessage, durationLabel, isWaiting, sessionLine, stateLabel, statusText, toolLabel, tree }
