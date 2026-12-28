// Written by mima (decision 0081) and loaded with `pi -e` before mima's own extension, for a thread driven from
// Mimamori; the same file also works on its own in ~/.pi/agent/extensions/. It lets Pi use what a repository keeps for
// Claude Code in its `.claude/` folder:
// - skills: `.claude/skills/` (and ~/.claude/skills/) become Pi skills;
// - hooks: `PreToolUse` and `SessionStart` command hooks from `.claude/settings.json` (and settings.local.json) run
//   with the input Claude Code gives them; a deny blocks the call, an ask asks the person;
// - agents: a `subagent` tool runs `.claude/agents/<name>.md` (and ~/.claude/agents/) in a fresh `pi` process;
// - questions: an `ask_user` tool asks the person, with options or as free text;
// - a to-do list: a `TodoWrite` tool shaped like Claude Code's, which Mimamori shows as the turn's steps;
// - MCP: the servers of the repository's `.mcp.json` (Claude Code's project MCP file) connect as Pi MCP servers.
// It sends nothing anywhere. Changing this file changes nothing in a driven thread: mima writes it again before each
// turn.
import { type ChildProcess, spawn, spawnSync } from "node:child_process"
import { existsSync, mkdtempSync, readdirSync, readFileSync, rmSync, statSync, writeFileSync } from "node:fs"
import { homedir, tmpdir } from "node:os"
import { basename, dirname, join } from "node:path"

/** Pi's built-in tools, by the name Claude Code gives them. */
const CLAUDE_NAMES: Record<string, string> = {
	bash: "Bash",
	edit: "Edit",
	write: "Write",
	read: "Read",
	grep: "Grep",
	find: "Glob",
	ls: "LS",
}
/** Claude Code's tools, by the name Pi gives them. Claude tools Pi lacks are left out. */
const PI_NAMES: Record<string, string> = Object.fromEntries(
	Object.entries(CLAUDE_NAMES).map(([pi, claude]) => [claude.toLowerCase(), pi]),
)
/** What keeps a subagent out of mima's own files (decision 0121): given by mima, and none outside a driven thread. */
const GATE = readGate()

function readGate(): { extension: string } | null {
	try {
		return JSON.parse(process.env.MIMA_PI_GATE ?? "null")
	} catch {
		return null
	}
}

/** What a subagent may use when its definition lists no tools: reading only. */
const READ_ONLY = ["read", "grep", "find", "ls"]
const HOOK_TIMEOUT_MS = 60_000

/** The repository's root (where `.git` is), else the folder itself. */
export function projectRoot(cwd: string): string {
	let dir = cwd
	for (;;) {
		if (existsSync(join(dir, ".git"))) return dir
		const parent = dirname(dir)
		if (parent === dir) return cwd
		dir = parent
	}
}

function isDir(path: string): boolean {
	try {
		return statSync(path).isDirectory()
	} catch {
		return false
	}
}

function readJson(path: string): any {
	try {
		return JSON.parse(readFileSync(path, "utf8"))
	} catch {
		return null
	}
}

type Hook = { command: string; args?: string[]; timeout?: number }

/** The command hooks of an event whose matcher matches `subject`, from the project's settings files. */
export function hooksFor(root: string, event: string, subject: string): Hook[] {
	const found: Hook[] = []
	for (const file of ["settings.json", "settings.local.json"]) {
		const groups = readJson(join(root, ".claude", file))?.hooks?.[event]
		if (!Array.isArray(groups)) continue
		for (const group of groups) {
			const matcher = typeof group?.matcher === "string" ? group.matcher : ""
			if (!matches(matcher, subject)) continue
			for (const hook of group.hooks ?? [])
				if (hook?.type === "command" && typeof hook.command === "string") found.push(hook)
		}
	}
	return found
}

function matches(matcher: string, subject: string): boolean {
	if (matcher === "" || matcher === "*") return true
	try {
		return new RegExp(`^(?:${matcher})$`).test(subject)
	} catch {
		return matcher === subject
	}
}

type HookVerdict = { decision: "allow" | "deny" | "ask" | null; reason: string; context: string }

/** Runs one hook the way Claude Code does: JSON on stdin, exit 2 blocks, JSON on stdout may decide. */
export function runHook(root: string, hook: Hook, input: object): HookVerdict {
	const expand = (text: string) => text.replaceAll("${CLAUDE_PROJECT_DIR}", root).replaceAll("$CLAUDE_PROJECT_DIR", root)
	const env = { ...process.env, CLAUDE_PROJECT_DIR: root }
	const options = {
		cwd: root,
		env,
		input: JSON.stringify(input),
		encoding: "utf8" as const,
		timeout: (hook.timeout ?? HOOK_TIMEOUT_MS / 1000) * 1000,
	}
	const run = Array.isArray(hook.args)
		? spawnSync(expand(hook.command), hook.args.map(expand), options)
		: spawnSync(expand(hook.command), { ...options, shell: true })
	const stdout = String(run.stdout ?? "").trim()
	const stderr = String(run.stderr ?? "").trim()
	if (run.status === 2) return { decision: "deny", reason: stderr || "A hook blocked this call.", context: "" }
	if (run.status !== 0) return { decision: null, reason: "", context: "" }
	let parsed: any = null
	try {
		parsed = stdout ? JSON.parse(stdout) : null
	} catch {
		return { decision: null, reason: "", context: stdout }
	}
	const specific = parsed?.hookSpecificOutput ?? {}
	const legacy = parsed?.decision === "block" ? "deny" : parsed?.decision === "approve" ? "allow" : null
	const decision = specific.permissionDecision ?? legacy ?? null
	const reason = specific.permissionDecisionReason ?? parsed?.reason ?? ""
	return { decision, reason, context: specific.additionalContext ?? "" }
}

/** A Pi tool call's input as Claude Code would have written it. */
export function claudeInput(tool: string, input: any): object {
	if (tool === "bash") return { command: input.command, timeout: input.timeout }
	if (tool === "write") return { file_path: input.path, content: input.content }
	if (tool === "edit") {
		const edits = Array.isArray(input.edits) ? input.edits : []
		if (edits.length === 1) return { file_path: input.path, old_string: edits[0].oldText, new_string: edits[0].newText }
		return { file_path: input.path, edits: edits.map((e: any) => ({ old_string: e.oldText, new_string: e.newText })) }
	}
	if (tool === "read") return { file_path: input.path, offset: input.offset, limit: input.limit }
	return input
}

/** The servers of a Claude Code `.mcp.json`, as Pi's registerMcpServer takes them. */
export function mcpServers(root: string): Record<string, object> {
	const servers = readJson(join(root, ".mcp.json"))?.mcpServers
	const found: Record<string, object> = {}
	if (!servers || typeof servers !== "object") return found
	for (const [name, server] of Object.entries<any>(servers)) {
		if (!server || typeof server !== "object") continue
		if (typeof server.url === "string") {
			if (server.type === "sse") continue // Pi has no SSE transport.
			found[name] = { url: server.url, ...(server.headers ? { headers: server.headers } : {}) }
		} else if (typeof server.command === "string") {
			found[name] = {
				command: server.command,
				...(Array.isArray(server.args) ? { args: server.args } : {}),
				...(server.env ? { env: server.env } : {}),
				cwd: root,
			}
		}
	}
	return found
}

/** How to call MCP tools in Pi, which keeps them out of the model's tool list (MIM-98). */
export function mcpNote(servers: string[]): string {
	const lines = [
		"MCP tools are not in your tool list: that does not mean they are missing. Call them from a `codemode` script, including each one a skill or doc names as `mcp__server__tool`: `tools.mcp__<server>__<tool>(args)`, where any character that is not a letter, a digit or `_` becomes `_`.",
		`To see a server's tools and their arguments, run the script \`return await api("${servers[0] ?? "<server>"}")\`.`,
	]
	if (servers.length > 0) lines.push(`MCP servers of this project: ${servers.join(", ")}.`)
	return lines.join(" ")
}

type Agent = { name: string; description: string; tools: string[]; model?: string; prompt: string }

/** A `.claude/agents/*.md` file: frontmatter name, description, tools and model, then its instructions. */
export function parseAgent(text: string, fallbackName: string): Agent | null {
	const match = /^---\r?\n([\s\S]*?)\r?\n---\r?\n?([\s\S]*)$/.exec(text)
	if (!match) return null
	const fields: Record<string, string> = {}
	for (const line of match[1].split(/\r?\n/)) {
		const pair = /^([A-Za-z-]+):\s*(.*)$/.exec(line)
		if (pair) fields[pair[1]] = pair[2].trim()
	}
	if (!fields.description) return null
	const declared = (fields.tools ?? "")
		.replace(/^\[|\]$/g, "")
		.split(",")
		.map((tool) => tool.trim())
		.filter(Boolean)
	return {
		name: fields.name || fallbackName,
		description: fields.description,
		tools: piTools(declared),
		model: fields.model && fields.model !== "inherit" ? fields.model : undefined,
		prompt: match[2].trim(),
	}
}

/** Claude tool names as Pi's: MCP tools are reached through codemode; none listed means reading only. */
export function piTools(declared: string[]): string[] {
	if (declared.length === 0) return READ_ONLY
	const tools = new Set<string>()
	for (const name of declared) {
		if (name.startsWith("mcp__")) tools.add("codemode")
		else if (PI_NAMES[name.toLowerCase()]) tools.add(PI_NAMES[name.toLowerCase()])
	}
	return tools.size > 0 ? [...tools] : READ_ONLY
}

function agents(root: string): Agent[] {
	const found = new Map<string, Agent>()
	for (const dir of [join(root, ".claude", "agents"), join(homedir(), ".claude", "agents")]) {
		if (!isDir(dir)) continue
		for (const file of readdirSync(dir)) {
			if (!file.endsWith(".md")) continue
			const agent = parseAgent(readFileSync(join(dir, file), "utf8"), basename(file, ".md"))
			if (agent && !found.has(agent.name)) found.set(agent.name, agent)
		}
	}
	return [...found.values()]
}

/**
 * What starts the Pi that runs now once more, before its arguments. Never through a shell, which would read what the
 * model wrote: that rules out the `pi.cmd` npm installs on Windows (MIM-210). null when it can't be told.
 */
export function piCommand(program = process.execPath, script = process.argv[1]): string[] | null {
	// A Pi made of one file names a script that is inside it, or itself.
	const inside = !script || script === program || /^(\/\$bunfs|[A-Za-z]:[\\/]~BUN)[\\/]/.test(script)
	if (!inside && existsSync(script)) return [program, script]
	if (!/(^|[\\/])(node|nodejs|bun)(\.exe)?$/i.test(program)) return [program]
	// By its name alone, Windows would look for it in the project's folder first.
	return process.platform === "win32" ? null : ["pi"]
}

/** Starts a program. A bare name in PI_BIN is looked for in PATH: Windows would try the project's folder first. */
function start(program: string, args: string[], cwd: string) {
	const only = "NoDefaultCurrentDirectoryInExePath"
	const before = process.env[only]
	const env = { ...process.env }
	process.env[only] = "1"
	try {
		return spawn(program, args, { cwd, env, stdio: ["ignore", "pipe", "pipe"] })
	} finally {
		if (before === undefined) delete process.env[only]
		else process.env[only] = before
	}
}

/** Ends a subagent and what it started. On Windows a signal ends the one process, which can't end its own first. */
function stop(child: ChildProcess) {
	if (process.platform === "win32" && child.pid) {
		const taskkill = join(process.env.SystemRoot || "C:\\Windows", "System32", "taskkill.exe")
		spawnSync(taskkill, ["/T", "/F", "/PID", String(child.pid)], { stdio: "ignore", timeout: 5000, windowsHide: true })
	}
	child.kill("SIGTERM")
}

/** Runs a subagent in its own `pi` process and resolves to its last reply. */
async function runAgent(agent: Agent, task: string, cwd: string, model: string | undefined, signal?: AbortSignal) {
	const command = process.env.PI_BIN ? [process.env.PI_BIN] : piCommand()
	if (!command) return { text: "Pi's own program was not found.", failed: true }
	if (signal?.aborted) return { text: "The turn was stopped.", failed: true }
	const dir = mkdtempSync(join(tmpdir(), "pi-subagent-"))
	const promptPath = join(dir, "prompt.md")
	const note = agent.tools.includes("codemode") ? `\n\n${mcpNote([])}` : ""
	writeFileSync(promptPath, agent.prompt + note)
	const args = ["--mode", "json", "-p", "--no-session", "--tools", agent.tools.join(",")]
	const chosen = agent.model ?? model
	if (chosen) args.push("--model", chosen)
	if (GATE) args.push("--extension", GATE.extension)
	args.push("--append-system-prompt", promptPath, `Task: ${task}`)
	return new Promise<{ text: string; failed: boolean }>((resolve) => {
		const child = start(command[0], [...command.slice(1), ...args], cwd)
		let buffer = ""
		let last = ""
		let error = ""
		let stderr = ""
		const line = (raw: string) => {
			try {
				const event = JSON.parse(raw)
				if (event.type !== "message_end" || event.message?.role !== "assistant") return
				const text = (event.message.content ?? [])
					.filter((part: any) => part.type === "text")
					.map((part: any) => part.text)
					.join("\n")
					.trim()
				if (text) last = text
				if (event.message.stopReason === "error") error = event.message.errorMessage ?? "The model failed."
			} catch {
				// Not a JSON line.
			}
		}
		child.stdout.on("data", (chunk) => {
			const lines = (buffer + chunk.toString()).split("\n")
			buffer = lines.pop() ?? ""
			for (const raw of lines) line(raw)
		})
		child.stderr.on("data", (chunk) => {
			stderr = (stderr + chunk.toString()).slice(-2000)
		})
		const abort = () => stop(child)
		signal?.addEventListener("abort", abort, { once: true })
		const done = (code: number | null) => {
			signal?.removeEventListener("abort", abort)
			if (buffer) line(buffer)
			rmSync(dir, { recursive: true, force: true })
			const failed = code !== 0 || error !== ""
			resolve({ text: last || error || stderr.trim() || `pi exited with ${code}`, failed })
		}
		child.on("close", done)
		child.on("error", (err) => {
			stderr = String(err)
			done(-1)
		})
	})
}

const text = (value: string) => ({ content: [{ type: "text", text: value }], details: {} })

export default function (pi: any) {
	// Loaded twice (from ~/.pi/agent/extensions and by mima), it registers its tools once.
	const loaded = globalThis as { __claudeCompat?: boolean; __mimaGates?: boolean }
	if (loaded.__claudeCompat) return
	loaded.__claudeCompat = true
	// The `subagent` tool below is the one that gives its process the gate.
	loaded.__mimaGates = GATE !== null
	let root = projectRoot(process.cwd())
	let sessionContext = ""
	const servers: string[] = []

	// A server of the same name in Pi's own mcp.json wins. Sign-in is Pi's, by name and URL: `pi mcp login <name>`.
	if (typeof pi.registerMcpServer === "function")
		for (const [name, config] of Object.entries(mcpServers(root))) {
			try {
				pi.registerMcpServer(name, config)
				servers.push(name)
			} catch {
				// An invalid entry is left out.
			}
		}

	pi.on("session_start", async (event: any, ctx: any) => {
		root = projectRoot(ctx.cwd ?? process.cwd())
		const source = event.reason === "resume" ? "resume" : "startup"
		const notes: string[] = []
		for (const hook of hooksFor(root, "SessionStart", source)) {
			const verdict = runHook(root, hook, { hook_event_name: "SessionStart", source, cwd: ctx.cwd })
			if (verdict.context) notes.push(verdict.context)
		}
		sessionContext = notes.join("\n\n")
	})

	pi.on("resources_discover", (event: any) => {
		root = projectRoot(event.cwd ?? root)
		const skillPaths = [join(root, ".claude", "skills"), join(homedir(), ".claude", "skills")].filter(isDir)
		return { skillPaths }
	})

	pi.on("before_agent_start", (event: any) => {
		const lines = [
			"This project keeps its Claude Code setup in .claude/: its skills are your skills, the `subagent` tool runs its agents (.claude/agents) in a fresh context, `ask_user` stands for AskUserQuestion, and its hooks run before your tool calls.",
			"In a skill or doc written for Claude Code, read `Agent`/`Task` as the `subagent` tool and `AskUserQuestion` as `ask_user`.",
			mcpNote(servers),
		]
		if (process.env.MIMAMORI_THREAD)
			lines.push(
				"You run in a thread driven from Mimamori, in its own git worktree: this worktree is the checkout to branch and work in, even where a workflow says the main checkout.",
			)
		if (sessionContext) lines.push(sessionContext)
		return { systemPrompt: `${event.systemPrompt}\n\n<claude-compat>\n${lines.join("\n")}\n</claude-compat>` }
	})

	pi.on("tool_call", async (event: any, ctx: any) => {
		const claudeName = CLAUDE_NAMES[event.toolName] ?? event.toolName
		for (const hook of hooksFor(root, "PreToolUse", claudeName)) {
			const verdict = runHook(root, hook, {
				hook_event_name: "PreToolUse",
				cwd: ctx.cwd,
				tool_name: claudeName,
				tool_input: claudeInput(event.toolName, event.input),
			})
			if (verdict.decision === "deny") return { block: true, reason: verdict.reason || "A project hook denied this call." }
			if (verdict.decision === "ask") {
				const question = `A project hook asks before this ${claudeName} call: ${verdict.reason || "go ahead?"}`
				const answer = ctx.hasUI ? await ctx.ui.select(question, ["Go ahead", "Don't"]) : undefined
				if (answer !== "Go ahead") return { block: true, reason: verdict.reason || "Not approved." }
			}
		}
	})

	pi.registerTool({
		name: "ask_user",
		label: "Ask the user",
		description:
			"Ask the person a question and wait for the answer. Give options when the answer is a choice (recommended option first); leave them out for a free answer.",
		promptSnippet: "Ask the person a question, with options or free text",
		promptGuidelines: ["Use ask_user for a question the person must answer before you go on, not for status."],
		parameters: {
			type: "object",
			properties: {
				question: { type: "string", description: "The question." },
				options: { type: "array", items: { type: "string" }, description: "Choices, recommended first." },
			},
			required: ["question"],
		},
		async execute(_id: string, params: any, _signal: any, _update: any, ctx: any) {
			if (!ctx.hasUI) return text("No one can answer here: decide, and say what you assumed.")
			const options: string[] = Array.isArray(params.options) ? params.options.filter(Boolean) : []
			const answer = options.length > 0 ? await ctx.ui.select(params.question, options) : await ctx.ui.input(params.question)
			return text(answer ? `The person answered: ${answer}` : "The person did not answer.")
		},
	})

	// Claude Code's to-do list, by its name and shape (MIM-99): Mimamori shows it live as the turn's steps.
	pi.registerTool({
		name: "TodoWrite",
		label: "To-do list",
		description:
			"Write your to-do list for the task: every step, each pending, in_progress or completed. Send the whole list each time a step starts or ends; keep one step in_progress.",
		promptSnippet: "Keep a to-do list of the task's steps",
		promptGuidelines: [
			"Use TodoWrite for a task of 3 steps or more: write the plan first, then update it as each step starts and ends.",
		],
		parameters: {
			type: "object",
			properties: {
				todos: {
					type: "array",
					items: {
						type: "object",
						properties: {
							content: { type: "string", description: "The step, in the imperative: Run the tests." },
							activeForm: { type: "string", description: "The step as it runs: Running the tests." },
							status: { type: "string", enum: ["pending", "in_progress", "completed"] },
						},
						required: ["content", "status"],
					},
				},
			},
			required: ["todos"],
		},
		async execute(_id: string, params: any) {
			const todos: any[] = Array.isArray(params.todos) ? params.todos : []
			const done = todos.filter((todo) => todo?.status === "completed").length
			return text(`To-do list saved: ${done} of ${todos.length} done.`)
		},
	})

	pi.registerTool({
		name: "subagent",
		label: "Subagent",
		description:
			"Run one of the project's agents (.claude/agents) on a task in a fresh context, and get its final report. Call with no agent to list them.",
		promptSnippet: "Run a project agent (.claude/agents) in a fresh context",
		promptGuidelines: ["Use subagent where a skill or doc says to dispatch an agent or run a Task."],
		parameters: {
			type: "object",
			properties: {
				agent: { type: "string", description: "The agent's name, from .claude/agents." },
				task: { type: "string", description: "Everything the agent needs: it sees nothing else." },
			},
		},
		async execute(_id: string, params: any, signal: AbortSignal, _update: any, ctx: any) {
			const known = agents(root)
			const list = known.map((agent) => `- ${agent.name}: ${agent.description}`).join("\n") || "(none)"
			const agent = known.find((candidate) => candidate.name === params.agent)
			if (!agent) return text(`${params.agent ? `No agent "${params.agent}". ` : ""}Agents:\n${list}`)
			if (!params.task) return text("Give the agent a task.")
			const model = ctx.model ? `${ctx.model.provider}/${ctx.model.id}` : undefined
			const result = await runAgent(agent, params.task, ctx.cwd ?? root, model, signal)
			return text(result.failed ? `The agent failed: ${result.text}` : result.text)
		},
	})
}
