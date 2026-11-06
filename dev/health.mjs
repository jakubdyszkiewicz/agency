import { execFile } from "node:child_process";
import { access } from "node:fs/promises";
const checkPaseo = async () => {
  const output = await new Promise((resolve, reject) => execFile("paseo", ["--home", process.env.PASEO_HOME, "status", "--json"], { timeout: 6000 }, (error, stdout) => error ? reject(error) : resolve(stdout)));
  if (JSON.parse(output).connectedDaemon !== "reachable") throw new Error("Paseo is not reachable");
};
try {
  if (process.argv[2] === "paseo") {
    await access(`${process.env.PASEO_HOME}/.awf-dev-board-installed`);
    await checkPaseo();
  } else {
    if (!(await fetch("http://127.0.0.1:8080/api/v1/board", { signal: AbortSignal.timeout(3000) })).ok) throw new Error("AWF is not ready");
    await checkPaseo();
  }
} catch { process.exitCode = 1; }
