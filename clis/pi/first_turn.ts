import { writeFileSync } from "node:fs";

export default function (pi: any) {
  let reported = false;
  pi.on("agent_settled", (_event: any, ctx: any) => {
    if (reported || !ctx.hasUI) return;
    const path = process.env.AGENT_MANAGER_FIRST_TURN_FILE;
    if (!path) return;
    writeFileSync(path, "", { mode: 0o600 });
    reported = true;
  });
}
