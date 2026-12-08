// Mimamori in the editor (MIM-4, decision 0026): the team's agents, live, in a side bar view and the status bar.
// Written by `mima install`. It signs in on its own through the device flow and gets a token that can only read the
// team's live view; the token stays in the editor's secret storage.
"use strict"

const os = require("node:os")
const vscode = require("vscode")
const view = require("./view.js")

const CLIENT_ID = "mimamori-editor"
const TOKEN_KEY = "mimamori.token"
const DEVICE_GRANT = "urn:ietf:params:oauth:grant-type:device_code"
/** The live feed's close codes (apps/app/src/shared/live.ts): the member left the team, or the token was revoked. */
const CLOSE_REMOVED = 4001
const CLOSE_REVOKED = 4003
const PING_EVERY = 25_000
const REFRESH_EVERY = 30_000

function server() {
	const configured = vscode.workspace.getConfiguration("mimamori").get("server")
	return (configured || "https://mimamori.dev").replace(/\/+$/, "")
}

function osCode() {
	return process.platform === "win32" ? "windows" : process.platform === "darwin" ? "darwin" : "linux"
}

async function postJson(url, body, bearer) {
	const headers = { "content-type": "application/json" }
	if (bearer) headers.authorization = `Bearer ${bearer}`
	const response = await fetch(url, { method: "POST", headers, body: JSON.stringify(body) })
	return { status: response.status, json: await response.json().catch(() => null) }
}

const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms))

/** The side bar's tree: groups, then sessions. */
class TeamTree {
	constructor() {
		this.changed = new vscode.EventEmitter()
		this.onDidChangeTreeData = this.changed.event
		this.sessions = new Map()
		this.members = []
		this.me = null
	}

	refresh() {
		this.changed.fire(undefined)
	}

	getChildren(element) {
		if (!element) return view.tree(this.sessions, this.members, this.me).map((group) => ({ group }))
		if (element.group) return element.group.sessions.map((session) => ({ session, parent: element.group.id }))
		return []
	}

	getTreeItem(element) {
		if (element.group) {
			const item = new vscode.TreeItem(element.group.label, vscode.TreeItemCollapsibleState.Expanded)
			item.id = element.group.id
			item.description = String(element.group.sessions.length)
			return item
		}
		const line = view.sessionLine(element.session, this.members, this.me, { withMember: element.parent === "waiting" })
		const item = new vscode.TreeItem(line.label, vscode.TreeItemCollapsibleState.None)
		item.id = `${element.parent}/${element.session.key}`
		item.description = line.description
		item.tooltip = line.tooltip
		item.iconPath = new vscode.ThemeIcon(line.icon[0], new vscode.ThemeColor(line.icon[1]))
		item.command = { command: "mimamori.openTeam", title: "Open the Team page" }
		return item
	}
}

/** The feed: the team's names once, then the live WebSocket, reconnecting until signed out or revoked. */
class Feed {
	constructor(context, tree, status) {
		this.context = context
		this.tree = tree
		this.status = status
		this.socket = null
		this.stopped = true
		this.retry = 1_000
	}

	async start() {
		const token = await this.context.secrets.get(TOKEN_KEY)
		await vscode.commands.executeCommand("setContext", "mimamori.signedIn", Boolean(token))
		if (!token) return this.clear()
		this.stopped = false
		this.connect(token)
	}

	stop() {
		this.stopped = true
		clearInterval(this.pinger)
		clearTimeout(this.again)
		if (this.socket) {
			try {
				this.socket.close()
			} catch {}
		}
		this.socket = null
	}

	clear() {
		this.tree.sessions = new Map()
		this.tree.refresh()
		this.status.hide()
	}

	async signedOut(message) {
		this.stop()
		await this.context.secrets.delete(TOKEN_KEY)
		await vscode.commands.executeCommand("setContext", "mimamori.signedIn", false)
		this.clear()
		if (message) {
			const choice = await vscode.window.showWarningMessage(message, "Sign In")
			if (choice === "Sign In") await vscode.commands.executeCommand("mimamori.signIn")
		}
	}

	async connect(token) {
		if (this.stopped) return
		let team
		try {
			const response = await fetch(`${server()}/api/editor/team`, { headers: { authorization: `Bearer ${token}` } })
			if (response.status === 401)
				return this.signedOut("Mimamori: this editor was signed out. Sign in again to see your team.")
			if (response.status === 403) return this.later(token, 60_000)
			if (!response.ok) return this.later(token)
			team = await response.json()
		} catch {
			return this.later(token)
		}
		this.tree.members = team.members
		this.tree.me = team.me
		this.status.tooltip = `Mimamori: ${team.team}`

		const url = `${server().replace(/^http/, "ws")}/api/editor/live`
		const socket = new WebSocket(url, { headers: { authorization: `Bearer ${token}` } })
		this.socket = socket
		socket.addEventListener("open", () => {
			this.retry = 1_000
			this.pinger = setInterval(() => socket.readyState === WebSocket.OPEN && socket.send("ping"), PING_EVERY)
		})
		socket.addEventListener("message", (event) => {
			if (event.data === "pong") return
			let message = null
			try {
				message = JSON.parse(String(event.data))
			} catch {
				return
			}
			const known = new Set(this.tree.members.map((member) => member.userId))
			this.tree.sessions = view.applyMessage(this.tree.sessions, message)
			this.render()
			// Someone who joined since the names were read: read them again.
			if ([...this.tree.sessions.values()].some((session) => !known.has(session.userId))) this.refreshMembers(token)
		})
		socket.addEventListener("close", (event) => {
			clearInterval(this.pinger)
			if (this.socket !== socket) return
			this.socket = null
			if (event.code === CLOSE_REVOKED)
				return this.signedOut("Mimamori: this editor's access was revoked on the Machines page.")
			if (event.code === CLOSE_REMOVED) return this.signedOut("Mimamori: you are no longer in this team.")
			this.later(token)
		})
		socket.addEventListener("error", () => {})
	}

	later(token, wait) {
		if (this.stopped) return
		clearTimeout(this.again)
		this.again = setTimeout(() => this.connect(token), wait ?? this.retry)
		this.retry = Math.min(this.retry * 2, 30_000)
	}

	async refreshMembers(token) {
		if (this.fetchingMembers) return
		this.fetchingMembers = true
		try {
			const response = await fetch(`${server()}/api/editor/team`, { headers: { authorization: `Bearer ${token}` } })
			if (response.ok) {
				this.tree.members = (await response.json()).members
				this.render()
			}
		} catch {
		} finally {
			this.fetchingMembers = false
		}
	}

	render() {
		this.tree.refresh()
		const text = view.statusText(this.tree.sessions)
		if (text) {
			this.status.text = text
			this.status.show()
		} else {
			this.status.hide()
		}
	}
}

/** The device flow, as `mima login` runs it, then the exchange for the read-only token. */
async function signIn(context, feed) {
	const api = server()
	let code
	try {
		code = await postJson(`${api}/api/auth/device/code`, { client_id: CLIENT_ID })
	} catch {
		return vscode.window.showErrorMessage(`Mimamori: can't reach ${api}.`)
	}
	if (code.status !== 200 || !code.json?.user_code)
		return vscode.window.showErrorMessage("Mimamori: sign-in failed. Try again.")
	const page = new URL(code.json.verification_uri_complete, api)
	page.searchParams.set("for", "editor")
	await vscode.env.openExternal(vscode.Uri.parse(page.toString()))

	const token = await vscode.window.withProgress(
		{
			location: vscode.ProgressLocation.Notification,
			title: `Mimamori: approve the code ${code.json.user_code} in your browser`,
			cancellable: true,
		},
		async (_progress, cancel) => {
			let interval = Math.max(code.json.interval ?? 5, 1) * 1_000
			const until = Date.now() + (code.json.expires_in ?? 600) * 1_000
			while (Date.now() < until && !cancel.isCancellationRequested) {
				await sleep(interval)
				let answer
				try {
					answer = await postJson(`${api}/api/auth/device/token`, {
						grant_type: DEVICE_GRANT,
						device_code: code.json.device_code,
						client_id: CLIENT_ID,
					})
				} catch {
					continue
				}
				if (answer.status === 200 && answer.json?.access_token) return answer.json.access_token
				const error = answer.json?.error
				if (error === "slow_down") interval += 5_000
				else if (error !== "authorization_pending") return null
			}
			return null
		},
	)
	if (!token) return vscode.window.showWarningMessage("Mimamori: the editor was not signed in.")

	const name = `${vscode.env.appName} on ${os.hostname().split(".")[0]}`.slice(0, 64)
	const exchanged = await postJson(`${api}/api/editor/tokens`, { name, os: osCode() }, token).catch(() => null)
	if (exchanged?.status === 403) return vscode.window.showErrorMessage("Mimamori: your account has no team yet.")
	if (exchanged?.status !== 201 || !exchanged.json?.token)
		return vscode.window.showErrorMessage("Mimamori: sign-in failed. Try again.")
	await context.secrets.store(TOKEN_KEY, exchanged.json.token)
	vscode.window.showInformationMessage(`Mimamori: signed in to ${exchanged.json.team}.`)
	feed.stop()
	await feed.start()
}

function activate(context) {
	const tree = new TeamTree()
	const status = vscode.window.createStatusBarItem("mimamori.waiting", vscode.StatusBarAlignment.Left, 50)
	status.name = "Mimamori"
	status.command = "mimamori.openTeam"
	const feed = new Feed(context, tree, status)
	const refresh = setInterval(() => tree.refresh(), REFRESH_EVERY)
	context.subscriptions.push(
		status,
		vscode.window.registerTreeDataProvider("mimamori.team", tree),
		vscode.commands.registerCommand("mimamori.signIn", () => signIn(context, feed)),
		vscode.commands.registerCommand("mimamori.signOut", () => feed.signedOut(null)),
		vscode.commands.registerCommand("mimamori.openTeam", () =>
			vscode.env.openExternal(vscode.Uri.parse(`${server()}/`)),
		),
		vscode.workspace.onDidChangeConfiguration((event) => {
			if (event.affectsConfiguration("mimamori.server")) feed.signedOut(null)
		}),
		{
			dispose: () => {
				clearInterval(refresh)
				feed.stop()
			},
		},
	)
	feed.start()
}

function deactivate() {}

module.exports = { activate, deactivate }
