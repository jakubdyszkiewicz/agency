import { execFile } from "node:child_process";
import { promisify } from "node:util";

try {
  const { stdout } = await promisify(execFile)("paseo", ["plugin", "ls", "--json"], { timeout: 4000 });
  const plugins = JSON.parse(stdout);
  if (!plugins.some(plugin => plugin.id === "agency-ui" && plugin.status === "running")) process.exitCode = 1;
} catch {
  process.exitCode = 1;
}
