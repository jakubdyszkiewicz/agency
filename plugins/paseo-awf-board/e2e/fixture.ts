import { test as base, expect } from "@playwright/test";
import { spawn, execFile, type ChildProcess } from "node:child_process";
import { promisify } from "node:util";
import { mkdtemp, mkdir, writeFile, rm, copyFile, readFile } from "node:fs/promises";
import { DatabaseSync } from "node:sqlite";
import { tmpdir, homedir } from "node:os";
import path from "node:path";
import net from "node:net";
import { fileURLToPath } from "node:url";

const execute = promisify(execFile);
const plugin = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
const repo = path.resolve(plugin, "../..");
const cli = path.join(plugin, "node_modules/@getpaseo/cli/dist/index.js");
const daemon = path.join(
  plugin,
  "node_modules/@getpaseo/server/dist/scripts/supervisor-entrypoint.js",
);
const forbiddenPorts = new Set([6767, 6768, 8080]);
export async function freePort(): Promise<number> {
  const port = await new Promise<number>((resolve, reject) => {
    const s = net.createServer();
    s.on("error", reject);
    s.listen(0, "127.0.0.1", () => {
      const a = s.address() as net.AddressInfo;
      s.close(() => resolve(a.port));
    });
  });
  return forbiddenPorts.has(port) ? freePort() : port;
}
export function isolatedEndpoint(url: string, allowedPorts: number[]) {
  const u = new URL(url);
  if (
    !["127.0.0.1", "localhost"].includes(u.hostname) ||
    forbiddenPorts.has(Number(u.port)) ||
    !allowedPorts.includes(Number(u.port))
  ) {
    throw new Error(`Refusing non-test endpoint: ${url}`);
  }
}
export async function poll<T>(
  fn: () => Promise<T>,
  ready: (value: T) => boolean,
  timeout = 30_000,
): Promise<T> {
  const end = Date.now() + timeout;
  let last: unknown;
  while (Date.now() < end) {
    try {
      const result = await fn();
      if (ready(result)) return result;
      last = result;
    } catch (error) {
      last = error;
    }
    await new Promise((r) => setTimeout(r, 200));
  }
  throw new Error(
    `Timed out: ${JSON.stringify(last, Object.getOwnPropertyNames(last ?? {}))}`,
  );
}
export type Harness = {
  root: string;
  url: string;
  awfUrl: string;
  awf: string;
  projectId: string;
  paseo: (...args: string[]) => Promise<any>;
  command: (...args: string[]) => Promise<{ stdout: string; stderr: string }>;
  api: (pathname: string, body?: unknown) => Promise<any>;
};
export const test = base.extend<{}, { harness: Harness }>({
  harness: [
    async ({}, use, worker) => {
      const root = await mkdtemp(path.join(tmpdir(), "awf-board-e2e-"));
      const home = path.join(root, "paseo");
      const bin = path.join(root, "bin");
      const project = path.join(root, "project");
      const port = await freePort();
      let awfPort = await freePort();
      while (awfPort === port) awfPort = await freePort();
      const url = `http://127.0.0.1:${port}`,
        awfUrl = `http://127.0.0.1:${awfPort}`;
      isolatedEndpoint(url, [port]);
      isolatedEndpoint(awfUrl, [awfPort]);
      const processes: ChildProcess[] = [];
      const logs: string[] = [];
      const env: NodeJS.ProcessEnv = {
        ...process.env,
        PASEO_HOME: home,
        PASEO_LISTEN: `127.0.0.1:${port}`,
        PASEO_RELAY_ENABLED: "0",
        PASEO_WEB_UI_ENABLED: "true",
        PASEO_DICTATION_ENABLED: "false",
        PASEO_VOICE_MODE_ENABLED: "false",
        PASEO_SERVICE_PROXY_ENABLED: "false",
        NODE_ENV: "development",
        PASEO_NODE_ENV: "development",
        PATH: bin + path.delimiter + process.env.PATH,
        AWF_SERVER: awfUrl,
      };
      delete env.PASEO_AGENT_ID;
      delete env.PASEO_AGENT_CWD;
      const start = (file: string, args: string[]) => {
        const p = spawn(file, args, {
          cwd: repo,
          env,
          detached: true,
          stdio: ["ignore", "pipe", "pipe"],
        });
        processes.push(p);
        p.stdout?.on("data", (x) => logs.push(x.toString()));
        p.stderr?.on("data", (x) => logs.push(x.toString()));
        p.on("error", (x) => logs.push(String(x)));
        return p;
      };
      const paseo = async (...args: string[]) => {
        const { stdout } = await execute(
          process.execPath,
          [cli, "--home", home, ...args, "--json"],
          { env, timeout: 60_000, maxBuffer: 4_000_000 },
        );
        // Paseo 0.13 logs emits a text transcript even with --json.
        if (args[0] === "logs") return stdout;
        const result = JSON.parse(stdout);
        if (result.error) throw new Error(JSON.stringify(result.error));
        return result;
      };
      const awf = path.join(bin, "awf");
      const api = async (pathname: string, body?: unknown) => {
        isolatedEndpoint(awfUrl, [awfPort]);
        const r = await fetch(
          awfUrl + pathname,
          body === undefined
            ? undefined
            : {
                method: "POST",
                headers: { "Content-Type": "application/json" },
                body: JSON.stringify(body),
              },
        );
        return { status: r.status, body: await r.json() };
      };
      try {
        await Promise.all([mkdir(home), mkdir(bin), mkdir(project)]);
        // Force *every* AWF subprocess to the owned daemon. Never discover a default host.
        await writeFile(
          path.join(bin, "paseo"),
          `#!${process.execPath}\nimport {spawnSync} from 'node:child_process';\nconst r=spawnSync(${JSON.stringify(process.execPath)},[${JSON.stringify(cli)},'--home',${JSON.stringify(home)},...process.argv.slice(2)],{stdio:'inherit',env:process.env});process.exit(r.status??1);\n`,
          { mode: 0o755 },
        );
        await writeFile(path.join(bin, "package.json"), '{"type":"module"}');
        await writeFile(
          path.join(home, "config.json"),
          JSON.stringify({
            version: 1,
            pluginsEnabled: true,
            worktrees: { root: path.join(root, "worktrees") },
            agents: {
              providers: Object.fromEntries(
                ["claude", "codex", "copilot", "opencode", "pi", "omp"].map(
                  (id) => [id, { enabled: false }],
                ),
              ),
            },
          }),
        );
        const settings = path.join(home, "plugin-settings/awf-board");
        await mkdir(settings, { recursive: true });
        // Seed before the plugin loads: its production default must never contact port 8080.
        await writeFile(
          path.join(settings, "connection.json"),
          JSON.stringify({
            version: 1,
            values: { serverUrl: awfUrl, awfExecutable: awf, base: "main" },
          }),
        );
        await execute("go", ["build", "-o", awf, "./cmd/awf"], {
          cwd: repo,
          timeout: 180_000,
        });
        start(awf, [
          "serve",
          "--addr",
          `127.0.0.1:${awfPort}`,
          "--db",
          path.join(root, "awf.db"),
        ]);
        await poll(
          () => api("/api/v1/board"),
          (r) => r.status === 200,
        );
        start(process.execPath, [daemon]);
        await poll(
          () => paseo("status"),
          (s) => s.connectedDaemon === "reachable",
          60_000,
        );
        const status = await paseo("status");
        const paseoVersion = JSON.parse(await readFile(path.join(plugin, "node_modules/@getpaseo/server/package.json"), "utf8")).version;
        expect(status.daemonVersion).toBe(paseoVersion);
        expect(status.relay.enabled).toBe(false);
        expect(
          status.providers.some(
            (p: any) => p.provider === "mock" && p.available,
          ),
        ).toBe(true);
        await execute("git", ["init", "-b", "main", project]);
        await writeFile(
          path.join(project, "README.md"),
          "Isolated AWF board test\n",
        );
        await execute("git", ["-C", project, "add", "."]);
        await execute("git", [
          "-C",
          project,
          "-c",
          "user.name=AWF Test",
          "-c",
          "user.email=test@example.invalid",
          "commit",
          "-m",
          "test fixture",
        ]);
        const registered = await paseo("project", "create", project);
        const projectId = registered.projectId;
        if (!projectId)
          throw new Error(
            `Unexpected project response: ${JSON.stringify(registered)}`,
          );
        const records = JSON.parse(await readFile(path.join(home, "projects", "projects.json"), "utf8"));
        const projectKey = records.find((record: { projectId: string }) => record.projectId === projectId)?.projectKey;
        if (!projectKey) throw new Error("Paseo project key missing");
        const workflow = {
          apiVersion: "awf/v1",
          kind: "Project",
          metadata: { project: "board-e2e" },
          spec: {
            agentRuntime: {
              type: "paseo",
              paseo: {
                projectKey,
              },
            },
            agents: [{
              name: "developer",
              provider: {kind:"mock", mock:{ model:"e2e-fast-stream", mode:"load-test" }},
            }],
            workflows: {
              feature: {
                initialStage: "backlog",
                startStage: "design",
                stages: [
                  { name:"design", agent:"developer", prompt: "Design this test ticket." },
                  { name:"implement", agent:"developer", prompt: "Implement this test ticket." },
                  { name:"done", terminal: true },
                ],
                transitions: [
                  { from: "design", to: "implement" },
                  {
                    from: "implement",
                    to: "done",
                    execution: "worker-workspace",
                      checks: [
                        {
                          name: "artifact",
                          kind: "command",
                          command: {
                            run: 'test -f ready.txt && printf "artifact verified\\n"',
                            workingDirectory: ".",
                            timeout: "5s",
                          },
                        },
                      ],
                    gates: [{name:"human"}],
                  },
                ],
              },
            },
          },
        };
        const file = path.join(root, "workflow.json");
        await writeFile(file, JSON.stringify(workflow));
        await execute(awf, ["apply", "-f", file, "--server", awfUrl], { env });
        await paseo("plugin", "install", plugin);
        console.log(`Isolated Paseo ${paseoVersion} ${url}; AWF ${awfUrl}; home ${home}`);
        await use({
          root,
          url,
          awfUrl,
          awf,
          projectId,
          paseo,
          api,
          command: (...args) =>
            execute(awf, [...args, "--server", awfUrl], {
              env,
              timeout: 60_000,
            }),
        });
      } finally {
        // Stop through the same home, then reap only process groups created by this fixture.
        await execute(
          process.execPath,
          [cli, "daemon", "stop", "--home", home, "--force"],
          { env, timeout: 30_000 },
        ).catch((e) => logs.push(String(e)));
        for (const p of processes.reverse())
          if (p.pid) {
            try {
              process.kill(-p.pid, "SIGTERM");
            } catch {}
          }
        await Promise.all(
          processes.map((p) =>
            p.exitCode !== null || p.signalCode !== null
              ? Promise.resolve()
              : new Promise<void>((r) => {
                  const timer = setTimeout(() => {
                    try {
                      if (p.pid) process.kill(-p.pid, "SIGKILL");
                    } catch {}
                    r();
                  }, 5000);
                  p.once("exit", () => {
                    clearTimeout(timer);
                    r();
                  });
                }),
          ),
        );
        await mkdir(worker.project.outputDir, { recursive: true });
        await writeFile(
          path.join(
            worker.project.outputDir,
            `daemon-${worker.workerIndex}.log`,
          ),
          logs.join(""),
        );
        await copyFile(
          path.join(home, "daemon.log"),
          path.join(worker.project.outputDir, `daemon-${worker.workerIndex}.jsonl`),
        ).catch(() => {});
        // Remove only dispatch caches named by this test database, never a shared cache root.
        try {
          const db = new DatabaseSync(path.join(root, "awf.db"), {
            readOnly: true,
          });
          const rows = db.prepare("SELECT id FROM ticket_dispatches").all();
          db.close();
          for (const row of rows) {
            const id = String(row.id);
            if (!/^[a-zA-Z0-9-]+$/.test(id)) continue;
            const cache =
              process.platform === "darwin"
                ? path.join(homedir(), "Library/Caches")
                : (process.env.XDG_CACHE_HOME ??
                  path.join(homedir(), ".cache"));
            await rm(path.join(cache, "awf/dispatch", id), {
              recursive: true,
              force: true,
            });
          }
        } catch {}
        await rm(root, { recursive: true, force: true });
      }
    },
    { scope: "worker", timeout: 300_000 },
  ],
  context: async ({ context, harness }, use) => {
    const allowed = [
      Number(new URL(harness.url).port),
      Number(new URL(harness.awfUrl).port),
    ];
    await context.route("**/*", async (route) => {
      try {
        isolatedEndpoint(route.request().url(), allowed);
        await route.continue();
      } catch {
        await route.abort();
      }
    });
    await context.routeWebSocket(/.*/, (ws) => {
      isolatedEndpoint(ws.url(), allowed);
      ws.connectToServer();
    });
    await use(context);
  },
});
export { expect };
