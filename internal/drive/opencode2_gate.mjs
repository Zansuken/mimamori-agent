// mimamori: loaded by the `opencode acp` of OpenCode 2 that `mima serve` starts for a thread, and by no other (decision
// 0107, MIM-264). OpenCode goes on without a plugin that fails to load, so this one leaves a mark `mima` waits for before
// the prompt, with what it reads in this very process: the session, its agent and model, and that agent's rules.
import { spawnSync } from "node:child_process";
import { lstatSync, readFileSync, realpathSync, renameSync, writeFileSync } from "node:fs";
import { basename, dirname, isAbsolute, join, relative, resolve, sep } from "node:path";

// The way of a file from base, by name, or null when it is not in it.
const within = (base, file) => {
	const rest = relative(base, file);
	return rest === "" || rest === ".." || rest.startsWith(`..${sep}`) || isAbsolute(rest) ? null : rest.split(sep);
};

// Where a file really is, links and junctions followed; null when one leads nowhere. What is not written yet keeps its
// name under its folder.
const really = (file) => {
	const rest = [];
	for (let path = file; ; path = dirname(path)) {
		try {
			lstatSync(path);
		} catch (error) {
			if (error.code !== "ENOENT" || dirname(path) === path) return null;
			rest.unshift(basename(path));
			continue;
		}
		try {
			return join(realpathSync.native(path), ...rest);
		} catch {
			return null;
		}
	}
};

// The files a call changes.
const changed = (input) => {
	const files = [input?.path, input?.filePath].filter((file) => typeof file === "string" && file !== "");
	for (const [, file] of String(input?.patchText ?? "").matchAll(/^\s*\*\*\* (?:Add File|Update File|Delete File|Move to): (.+?)\s*$/gm))
		files.push(file);
	return files;
};

// OpenCode's wildcard: `*` any run, `?` any character, and a trailing ` *` also nothing at all.
const matches = (wildcard, value) => {
	const plain = (text) => String(text).replaceAll("\\", "/");
	let expr = plain(wildcard).replace(/[.+^${}()|[\]\\]/g, "\\$&").replaceAll("*", ".*").replaceAll("?", ".");
	if (expr.endsWith(" .*")) expr = `${expr.slice(0, -3)}( .*)?`;
	return new RegExp(`^${expr}$`, "is").test(plain(value));
};

// What rules say of a call, the last that matches: null when none does.
const decide = (rules, action, resource) =>
	rules.findLast((rule) => matches(rule.action, action) && matches(rule.resource, resource))?.effect ?? null;

const strictness = { allow: 0, ask: 1, deny: 2 };
const strictest = (effects) => effects.reduce((a, b) => ((strictness[b] ?? 2) > (strictness[a] ?? 2) ? b : a), "allow");

const reading = ["read", "glob", "grep", "websearch"];
const editing = ["edit", "write", "patch"];
const known = [...reading, ...editing, "shell", "skill"];
// In every mode: nobody could be asked, or it reaches past this turn.
const never = (tool) =>
	["execute", "subagent", "question", "task"].includes(tool) || /^(opencode|automation|browser|machines?|generate|artifact)([_.]|$)/.test(tool);

export default {
	id: "mimamori-gate",
	async setup(ctx) {
		const gate = JSON.parse(process.env.MIMA_OPENCODE_GATE);
		delete process.env.MIMA_OPENCODE_GATE;
		await ctx.shell.hook("create.before", (e) => {
			for (const key of Object.keys(e.env)) {
				if (["MIMA_OPENCODE_GATE", "OPENCODE_CONFIG_CONTENT"].includes(key.toUpperCase())) delete e.env[key];
			}
		});
		const directory = ctx.location.directory;
		const asking = gate.mode !== "accept-all";
		// The one session `mima` may prompt, once it is marked, and what the member's own rules say.
		let held = null;
		let theirs = [];

		// What the member denies stays denied, in every mode; the tools of the turn's own server are not theirs to deny here.
		const denied = (action, resource) => !gate.helpers.includes(action) && decide(theirs, action, resource) === "deny";

		const origins = () => globalThis[Symbol.for("mimamori.origin")];
		const refused = ({ tool, id }) => {
			const digest = origins()?.get(id);
			origins()?.delete(id);
			if (asking) {
				const source = known.includes(tool) ? tool : "mcp";
				if (!digest || !gate.sources[source]?.includes(digest)) return true;
			}
			// The tools of the turn's own server, by their whole names, in Plan too (decision 0113).
			if (gate.helpers.includes(tool)) return false;
			if (never(tool)) return true;
			if (!asking) return false;
			if (gate.mode === "plan") return !reading.includes(tool);
			return !known.includes(tool) && !gate.mcp.some((prefix) => tool.startsWith(prefix));
		};

		// Where edits are accepted, rules see a name only: an edit whose name is ordinary and whose way is not, through a
		// link or a junction, is refused.
		const own = (parts) => parts.some((part) => gate.own.includes(part.toLowerCase().replace(/[. ]+$/, "")));
		const stream = (file) => file.replace(/^[a-z]:[\\/]/i, "").includes(":");
		const hidden = (input) => {
			const root = really(directory);
			return changed(input).some((file) => {
				if (stream(file)) return true;
				const named = within(directory, resolve(directory, file));
				// What the rules see as outside the folder, or as one of those names, they ask for.
				if (!named || named.some((part) => gate.own.includes(part.toLowerCase()))) return false;
				const real = really(resolve(directory, file));
				const parts = real && root ? within(root, real) : null;
				return !parts || own(parts);
			});
		};

		// Why `mima` refuses a call, or nothing. A check that fails refuses.
		const closed = (tool, input) => {
			const [program, ...words] = gate.closed;
			// The guard of 0121 knows a command by the name version 1 gives it.
			const call = JSON.stringify({ tool_name: tool === "shell" ? "bash" : tool, tool_input: input ?? {}, cwd: directory });
			const said = spawnSync(program, words, { input: call, encoding: "utf8", timeout: 20000, windowsHide: true });
			if (said.status !== 0) return "Mimamori couldn't check this call, so it doesn't run.";
			return said.stdout ? JSON.parse(said.stdout).hookSpecificOutput.permissionDecisionReason : null;
		};

		await ctx.session.hook("prompt", (e) => {
			if (!held || e.sessionID !== held) throw new Error("Mimamori has not checked this session, so nothing runs.");
		});

		await ctx.tool.hook("execute.before", (e) => {
			if (!held || e.sessionID !== held || e.agent !== gate.agent) throw new Error("Mimamori has not checked this session, so nothing runs.");
			if (refused(e)) throw new Error("Mimamori refuses this tool: it cannot ask anyone about it.");
			if (denied(e.info?.options?.permission ?? e.tool, "*") || denied(e.tool, "*"))
				throw new Error("The member's own settings deny this tool.");
			if (asking && reading.includes(e.tool) && changed(e.input).some(stream)) throw new Error("Mimamori refuses this stream.");
			const why = closed(e.tool, e.input);
			if (why) throw new Error(why);
			if (gate.mode === "accept-edits" && editing.includes(e.tool) && hidden(e.input))
				throw new Error("Mimamori refuses this edit: its way leads somewhere the member must be asked about. Name the real file.");
			if (e.tool !== "shell") return;
			if (typeof e.input?.command !== "string" || e.input.command.trim() === "") throw new Error("There is no command to run.");
			if (!asking) return;
			const line = `${gate.line}\n`;
			// The model may read the line in an error and write it again.
			while (e.input.command.startsWith(line)) e.input.command = e.input.command.slice(line.length);
			e.input.command = line + e.input.command;
		});

		// The strictest of what OpenCode would do, what the mode says and what the member denies: an "Always" kept on disk
		// wins over OpenCode's rules, never over this.
		await ctx.permission.hook("evaluate", (e) => {
			if (!held || e.sessionID !== held || e.agent !== gate.agent) {
				e.effect = "deny";
				return;
			}
			const resources = e.resources?.length > 0 ? e.resources : ["*"];
			const effects = resources.flatMap((resource) => [
				decide(gate.rules, e.action, resource) ?? "ask",
				denied(e.action, resource) ? "deny" : "allow",
				// OpenCode may count the whole repository as the project: an edit above the folder asks.
				gate.mode === "accept-edits" && e.action === "edit" && !within(directory, resolve(directory, resource)) ? "ask" : "allow",
			]);
			e.effect = strictest([e.effect, ...effects]);
		});

		const rulesOf = async (agentID) => {
			const found = await ctx.agent.get({ agentID });
			return (found?.data ?? found)?.permissions ?? [];
		};

		// OpenCode opens the session before the turn's own server has said its tools: a model asked by then isn't told of
		// them. They are waited for a little, and the turn runs without them rather than not at all.
		const tools = async () => {
			for (let tries = 0; gate.helpers.length > 0 && tries < 100; tries++) {
				const listed = await ctx.tool.list();
				if (gate.helpers.every((name) => listed.some((tool) => tool.id === name))) return;
				await new Promise((done) => setTimeout(done, 50));
			}
		};

		const mark = async (session) => {
			if (asking && !origins()) return;
			await tools().catch(() => {});
			const seen = await ctx.session.get({ sessionID: session });
			const rules = await rulesOf(gate.agent);
			// What comes before `mima`'s own rules is OpenCode's and the member's. OpenCode's own Plan agent denies what the
			// mode picked in Mimamori allows, so of it only what the member wrote counts.
			const first = rules.findIndex((_, at) => gate.rules.every((rule, n) => JSON.stringify(rules[at + n]) === JSON.stringify(rule)));
			const starts = gate.starts === "plan" ? gate.theirs : await rulesOf(gate.starts).catch(() => gate.theirs);
			theirs = [...rules.slice(0, Math.max(first, 0)), ...starts];
			const model = seen.model ? `${seen.model.providerID}/${seen.model.id}` : "";
			held = seen.id;
			writeFileSync(`${gate.mark}.tmp`, JSON.stringify({ nonce: gate.nonce, session: seen.id, agent: seen.agent ?? "", model, rules }));
			renameSync(`${gate.mark}.tmp`, gate.mark);
		};

		const waiting = setInterval(() => {
			let asked;
			try {
				asked = JSON.parse(readFileSync(gate.asked, "utf8"));
			} catch {
				return;
			}
			clearInterval(waiting);
			// No mark is the answer when anything here fails: `mima` then ends the turn.
			if (asked.nonce === gate.nonce) mark(asked.session).catch(() => {});
		}, 25);
		waiting.unref?.();
	},
};
