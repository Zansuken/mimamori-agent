// mimamori: loaded by the `opencode acp` that `mima serve` starts for a thread, and by no other (decision 0107).
// OpenCode asks for a shell call only for what its parser takes for a command, and a tool of one's own asks nothing:
// this adds a command that does nothing to every shell call, and refuses the tools nobody could be asked about. It also
// asks `mima` whether a call reaches Mimamori's own files, in every mode (decision 0121). It also tells `mima` when
// OpenCode says, by a code of its own, that the plan's usage limit is reached (decision 0115).
import { spawnSync } from "node:child_process";
import { lstatSync, realpathSync, renameSync, writeFileSync } from "node:fs";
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

// The files a call changes; `moved` are those OpenCode asks no edit rule about.
const changed = (args) => {
	const files = [args.filePath, args.filepath, args.path].filter((file) => typeof file === "string" && file !== "");
	const moved = [];
	for (const [, verb, file] of String(args.patchText ?? "").matchAll(/^\*\*\* (Add File|Update File|Delete File|Move to): (.+?)\r?$/gm))
		(verb === "Move to" ? moved : files).push(file.trim());
	return { files, moved };
};

export const MimamoriGate = async ({ directory, worktree } = {}) => {
	if (!process.env.MIMA_OPENCODE_GATE) return {};
	const gate = JSON.parse(process.env.MIMA_OPENCODE_GATE);
	writeFileSync(gate.loaded, "1");

	const asking = gate.mode !== "accept-all";
	const reading = ["read", "glob", "grep", "list", "webfetch", "websearch", "codesearch", "todowrite", "todoread", "invalid"];
	const known = [...reading, "bash", "edit", "write", "apply_patch", "multiedit", "patch", "skill", "lsp"];
	// A subagent's requests, and a question, never come back to `mima`: the turn would wait for ever.
	const unreachable = ["task", "question", "plan_enter", "plan_exit"];
	const refused = (tool) => {
		// The tools of the turn's own server, by their whole names, in Plan too (decision 0113).
		if (gate.helpers.includes(tool)) return false;
		if (unreachable.includes(tool)) return true;
		if (!asking) return false;
		if (gate.mode === "plan") return !reading.includes(tool);
		return !known.includes(tool) && !gate.mcp.some((prefix) => tool.startsWith(prefix));
	};

	// Whether code calls the turn's own tool that offers a note (decision 0132): `<server>_offer_note`.
	const offering = (code) =>
		gate.helpers.some((name) => name.endsWith("_offer_note") && String(code).includes(name.slice(0, -"_offer_note".length))) &&
		String(code).includes("offer_note");

	// Where edits are accepted, rules still ask for what decides how an agent runs, but see a name only: an edit whose
	// name is ordinary and whose way is not, through a link or a junction, is refused.
	const editing = ["edit", "write", "apply_patch", "multiedit", "patch"];
	const hidden = (args) => {
		const base = worktree && worktree !== "/" && within(worktree, directory) ? worktree : directory;
		const root = really(base);
		const own = (parts) => parts.some((part) => gate.own.includes(part));
		const astray = (file) => {
			const real = really(resolve(directory, file));
			const parts = real && root ? within(root, real) : null;
			// Windows reads a name with a trailing dot or space as the name without it.
			return !parts || own(parts.map((part) => part.toLowerCase().replace(/[. ]+$/, "")));
		};
		const { files, moved } = changed(args);
		// What the rules see as outside the folder, or as one of those names, they ask for.
		const quiet = files.filter((file) => {
			const parts = within(base, resolve(directory, file));
			return parts && !own(parts);
		});
		return [...quiet, ...moved].some(astray);
	};

	// Why `mima` refuses a call, or nothing. A check that fails refuses.
	const closed = (tool, args) => {
		const [program, ...words] = gate.closed;
		const call = JSON.stringify({ tool_name: tool, tool_input: args ?? {}, cwd: directory });
		const said = spawnSync(program, words, { input: call, encoding: "utf8", timeout: 20000, windowsHide: true });
		if (said.status !== 0) return "Mimamori couldn't check this call, so it doesn't run.";
		return said.stdout ? JSON.parse(said.stdout).hookSpecificOutput.permissionDecisionReason : null;
	};

	// The only codes that say so (OpenCode 1.x, `session.status` of type `retry`): never its words, a short rate limit or
	// an overloaded server, which have none. All that goes to `mima` is `next`, when OpenCode will try again, as a
	// number: it takes it for the reset only if a provider can have said so.
	const limits = ["account_rate_limit", "free_tier_limit"];

	return {
		event: async ({ event }) => {
			const status = event?.type === "session.status" ? event.properties?.status : undefined;
			if (!gate.limit || status?.type !== "retry" || !limits.includes(status.action?.reason)) return;
			try {
				writeFileSync(`${gate.limit}.tmp`, String(Number.isSafeInteger(status.next) && status.next > 0 ? status.next : 0));
				renameSync(`${gate.limit}.tmp`, gate.limit);
			} catch {}
		},
		"tool.execute.before": async (input, output) => {
			if (refused(input.tool)) {
				if (input.tool === "execute" && offering(output.args?.code))
					throw new Error("Mimamori doesn't run code that offers a note. Call offer_note alone, as a tool of its own.");
				throw new Error("Mimamori refuses this tool: it cannot ask anyone about it.");
			}
			const why = closed(input.tool, output.args);
			if (why) throw new Error(why);
			if (gate.mode === "accept-edits" && editing.includes(input.tool) && hidden(output.args))
				throw new Error("Mimamori refuses this edit: its way leads somewhere the member must be asked about. Name the real file.");
			if (input.tool !== "bash" || !asking) return;
			const line = `${gate.mark}\n`;
			// The model reads its own past calls, the line with them, and may write it again.
			while (output.args.command?.startsWith(line)) output.args.command = output.args.command.slice(line.length);
			output.args.command = line + output.args.command;
		},
	};
};
