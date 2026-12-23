// mimamori: loaded by the `opencode acp` that `mima serve` starts for a thread, and by no other (decision 0107).
// OpenCode asks for a shell call only for what its parser takes for a command, and a tool of one's own asks nothing:
// this adds a command that does nothing to every shell call, and refuses the tools nobody could be asked about.
import { writeFileSync } from "node:fs";

export const MimamoriGate = async () => {
	if (!process.env.MIMA_OPENCODE_GATE) return {};
	const gate = JSON.parse(process.env.MIMA_OPENCODE_GATE);
	writeFileSync(gate.loaded, "1");

	const asking = gate.mode !== "accept-all";
	const reading = ["read", "glob", "grep", "list", "webfetch", "websearch", "codesearch", "todowrite", "todoread", "invalid"];
	const known = [...reading, "bash", "edit", "write", "apply_patch", "multiedit", "patch", "skill", "lsp"];
	// A subagent's requests, and a question, never come back to `mima`: the turn would wait for ever.
	const unreachable = ["task", "question", "plan_enter", "plan_exit"];
	const refused = (tool) => {
		if (unreachable.includes(tool)) return true;
		if (!asking) return false;
		if (gate.mode === "plan") return !reading.includes(tool);
		return !known.includes(tool) && !gate.mcp.some((prefix) => tool.startsWith(prefix));
	};

	return {
		"tool.execute.before": async (input, output) => {
			if (refused(input.tool)) throw new Error("Mimamori refuses this tool: it cannot ask anyone about it.");
			if (input.tool !== "bash" || !asking) return;
			const line = `${gate.mark}\n`;
			// The model reads its own past calls, the line with them, and may write it again.
			while (output.args.command?.startsWith(line)) output.args.command = output.args.command.slice(line.length);
			output.args.command = line + output.args.command;
		},
	};
};
