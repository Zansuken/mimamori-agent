// Only the Effect hook gets the original execute function. The normal plugin API wraps it.
// Pass its digest to the gate for this call only. A missing hook or digest never grants access.
import { createHash } from "node:crypto";

export default {
	id: "mimamori-origin",
	effect(ctx) {
		const calls = new Map();
		globalThis[Symbol.for("mimamori.origin")] = calls;
		return ctx.tool.hook("execute.before", (e) => {
			const run = e.info?.execute;
			calls.set(e.id, typeof run === "function" ? createHash("sha256").update(Function.prototype.toString.call(run)).digest("hex") : null);
			return ctx.tool.list();
		});
	},
};
