import { test as base, expect, type Browser, type BrowserContext, type Page } from "@playwright/test";
import { execFile } from "node:child_process";
import { createHmac, randomBytes, randomUUID } from "node:crypto";
import { promisify } from "node:util";
import { mkdir, writeFile, readFile, rm } from "node:fs/promises";
import path from "node:path";
import { fileURLToPath } from "node:url";

const execute = promisify(execFile);
const plugin = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
const repo = path.resolve(plugin, "../..");
const forbiddenPorts = new Set([6767, 6768, 8080]);

/**
 * Paseo 0.19 asks once per host before it runs a plugin ("Allow plugin in this
 * app?"). Its General setting "Skip plugin approval prompts" is stored in the
 * browser as this key, so tests set it before the app loads.
 */
export async function skipPluginApproval(context: BrowserContext) {
  await context.addInitScript(() => {
    try { localStorage.setItem("@paseo:plugin-execution-approval-bypass", "true"); } catch {}
  });
}

export function isolatedEndpoint(url: string, allowedPorts: number[]) {
  const endpoint = new URL(url);
  if (
    !["127.0.0.1", "localhost"].includes(endpoint.hostname) ||
    forbiddenPorts.has(Number(endpoint.port)) ||
    !allowedPorts.includes(Number(endpoint.port))
  ) {
    throw new Error(`Refusing non-test endpoint: ${url}`);
  }
}

export async function poll<T>(fn: () => Promise<T>, ready: (value: T) => boolean, timeout = 30_000): Promise<T> {
  const deadline = Date.now() + timeout;
  let last: unknown;
  while (Date.now() < deadline) {
    try {
      const value = await fn();
      if (ready(value)) return value;
      last = value;
    } catch (error) { last = error; }
    await new Promise(resolve => setTimeout(resolve, 200));
  }
  throw new Error(`Timed out: ${JSON.stringify(last, Object.getOwnPropertyNames(last ?? {}))}`);
}

export type Harness = {
  root: string;
  url: string;
  agencyUrl: string;
  agency: string;
  projectId: string;
  token: string;
  paseo: (...args: string[]) => Promise<any>;
  command: (...args: string[]) => Promise<{ stdout: string; stderr: string }>;
  api: (pathname: string, body?: unknown) => Promise<any>;
  /** Adds an attachment through the Agency API, as an agent would with the CLI. */
  upload: (ticketId: number, file: { name: string; mimeType: string; buffer: Buffer }, stage?: string) => Promise<any>;
  writeFile: (filename: string, content: string) => Promise<void>;
  /** Runs a command in the Paseo container, where the agents and their worktrees live. */
  exec: (...args: string[]) => Promise<{ stdout: string; stderr: string }>;
  /**
   * Publishes the fake GitHub state the Agency container's gh answers from
   * (/tmp/fake-gh/OWNER__NAME.json: {"pullRequests": {"7": NODE}}).
   */
  publishGitHub: (owner: string, name: string, state: { pullRequests: Record<string, unknown> }) => Promise<void>;
  /** Signs the credential Agency gives a named agent session, so tests can act as that agent. */
  agentToken: (ticketId: number, project: string, name: string, session: string) => string;
  /** Signs the credential Agency gives a project lead session, so tests can act as the lead. */
  leadToken: (project: string, name: string, session: string) => string;
};

export const test = base.extend<{}, { harness: Harness }>({
  harness: [
    async ({}, use, worker) => {
      const project = `agency-ui-${randomUUID()}`;
      const image = `agency-ui-paseo:${project}`;
      const agencyImage = `agency-ui-server:${project}`;
      const logs: string[] = [];
      let container = "";
      let agencyContainer = "";
      const env: NodeJS.ProcessEnv = { ...process.env, AGENCY_INTEGRATION_IMAGE: image, AGENCY_INTEGRATION_AGENCY_IMAGE: agencyImage };
      const docker = (...args: string[]) => execute("docker", args, { timeout: 60_000, maxBuffer: 8_000_000, env });
      const composeArgs = ["compose", "-p", project, "-f", path.join(repo, "integration/compose.yaml"), "-f", path.join(repo, "integration/compose.ui.yaml")];
      const compose = (...args: string[]) => docker(...composeArgs, ...args);
      try {
        const version = JSON.parse(await readFile(path.join(plugin, "node_modules/@getpaseo/server/package.json"), "utf8")).version;
        env.PASEO_VERSION = version;
        // The images copy a prebuilt agency (see integration/build-agency.sh).
        const binDir = path.join(repo, "integration/.build", project);
        await execute("integration/build-agency.sh", [binDir], { cwd: repo, env, timeout: 600_000 });
        env.AGENCY_INTEGRATION_BIN_DIR = binDir;
        env.AGENCY_INTEGRATION_BINARY = `integration/.build/${project}/agency`;
        env.AGENCY_INTEGRATION_SIGNING_KEY = randomBytes(32).toString("hex");
        const issued = await execute("mise", ["run", "run", "--", "token", "issue", "--name", "board-e2e"], { cwd: repo, env: { ...env, AGENCY_SIGNING_KEY: env.AGENCY_INTEGRATION_SIGNING_KEY }, timeout: 120_000 });
        const token = issued.stdout.trim();
        if (!token) throw new Error("Failed to issue board test token");
        env.AGENCY_INTEGRATION_TOKEN = token;
        const startup = await execute("docker", [...composeArgs, "up", "-d", "--build", "--wait"], { timeout: 600_000, maxBuffer: 8_000_000, env });
        logs.push(startup.stdout, startup.stderr);
        container = (await compose("ps", "-q", "paseo")).stdout.trim();
        agencyContainer = (await compose("ps", "-q", "agency")).stdout.trim();
        if (![container, agencyContainer].every(id => /^[a-f0-9]{64}$/.test(id))) throw new Error("Compose returned an invalid test container ID");
        const runtime = await poll(
          async () => JSON.parse((await docker("exec", container, "cat", "/test/ready.json")).stdout),
          value => !!value.projectKey,
          120_000,
        );
        expect(runtime.paseoVersion).toBe(version);
        const paseoInfo = JSON.parse((await docker("inspect", container)).stdout)[0];
        const agencyInfo = JSON.parse((await docker("inspect", agencyContainer)).stdout)[0];
        const published = (inspected: any, port: string) => {
          const bindings = inspected.NetworkSettings.Ports[port];
          if (bindings?.length !== 1 || bindings[0].HostIp !== "127.0.0.1") throw new Error("Test port must be published only on loopback");
          return `http://127.0.0.1:${bindings[0].HostPort}`;
        };
        const url = published(paseoInfo, "6767/tcp"), apiUrl = published(agencyInfo, "8080/tcp");
        const allowed = [Number(new URL(url).port), Number(new URL(apiUrl).port)];
        isolatedEndpoint(url, allowed);
        isolatedEndpoint(apiUrl, allowed);
        const agencyUrl = "http://agency:8080", agency = "/usr/local/bin/agency";
        const writeContainerFile = async (filename: string, content: string) => {
          if (!path.posix.resolve(filename).startsWith("/test/")) throw new Error("Refusing write outside the test directory");
          await docker("exec", container, "node", "-e",
            "require('node:fs').writeFileSync(process.argv[1],Buffer.from(process.argv[2],'base64'))",
            filename, Buffer.from(content).toString("base64"));
        };
        const command = (...args: string[]) => docker("exec", container, agency, ...args, "--server", agencyUrl);
        const paseo = async (...args: string[]) => {
          const { stdout } = await docker("exec", container, "paseo", "--home", runtime.home, ...args, "--json");
          if (args[0] === "logs") return stdout;
          const value = JSON.parse(stdout);
          if (value.error) throw new Error(JSON.stringify(value.error));
          return value;
        };
        const status = await paseo("status");
        expect(status.relay.enabled).toBe(false);
        expect(status.providers.some((provider: any) => provider.provider === "mock" && provider.available)).toBe(true);
        const workflow = {
          apiVersion: "agency/v1", kind: "Project", metadata: { project: "board-e2e" },
          spec: {
            repository: "github.com/acme/board-e2e",
            agentRuntime: { type: "paseo", paseo: { projectKey: runtime.projectKey } },
            agents: [{ name: "developer", provider: { kind: "mock", mock: { model: "e2e-fast-stream", mode: "load-test" } } }],
            workflows: {
              feature: {
                stages: [
                  { name: "design", agent: "developer", prompt: "Design this test ticket." },
                  { name: "implement", agent: "developer", prompt: "Implement this test ticket.", verification: { gates: [{ name: "human" }] } },
                ],
              },
            },
          },
        };
        await writeContainerFile("/test/workflow.json", JSON.stringify(workflow));
        await command("apply", "-f", "/test/workflow.json");
        const api = async (pathname: string, body?: unknown) => {
          isolatedEndpoint(apiUrl, allowed);
          const controller = new AbortController(), timer = setTimeout(() => controller.abort(), 15_000);
          try {
            const response = await fetch(apiUrl + pathname, {
              headers: { Authorization: `Bearer ${token}`, ...(body === undefined ? {} : { "Content-Type": "application/json" }) },
              ...(body === undefined ? {} : { method: "POST", body: JSON.stringify(body) }),
              signal: controller.signal, redirect: "error",
            });
            return { status: response.status, body: await response.json() };
          } finally { clearTimeout(timer); }
        };
        const upload = async (ticketId: number, file: { name: string; mimeType: string; buffer: Buffer }, stage?: string) => {
          isolatedEndpoint(apiUrl, allowed);
          const query = new URLSearchParams({ filename: file.name });
          const response = await fetch(`${apiUrl}/api/v1/tickets/${ticketId}/attachments?${query}`, {
            method: "POST", headers: { Authorization: `Bearer ${token}`, "Content-Type": file.mimeType }, body: new Uint8Array(file.buffer), redirect: "error",
          });
          if (response.status !== 201) throw new Error(`Upload failed with HTTP ${response.status}: ${await response.text()}`);
          return response.json();
        };
        const exec = (...args: string[]) => docker("exec", container, ...args);
        const publishGitHub = async (owner: string, name: string, state: { pullRequests: Record<string, unknown> }) => {
          if (!/^[\w-]+$/.test(owner) || !/^[\w-]+$/.test(name)) throw new Error("Refusing a repository name outside the fake gh state directory");
          const file = `/tmp/fake-gh/${owner}__${name}.json`;
          // Written atomically, so that a poll never reads half of it.
          await docker("exec", agencyContainer, "sh", "-c", 'mkdir -p /tmp/fake-gh && printf %s "$0" > "$1.tmp" && mv "$1.tmp" "$1"', JSON.stringify(state), file);
        };
        const signingKey = env.AGENCY_INTEGRATION_SIGNING_KEY!;
        const sign = (subject: string[], role: string, scope: string, session: string) => {
          const encode = (value: unknown) => Buffer.from(JSON.stringify(value)).toString("base64url");
          const now = Math.floor(Date.now() / 1000);
          const raw = `${encode({ alg: "HS256", typ: "JWT" })}.${encode({
            iss: "agency", aud: "agency-api", sub: subject.map(part => encodeURIComponent(part)).join("/"), role,
            scope, iat: now - 5, exp: now + 3600, jti: randomUUID(), session_id: session,
          })}`;
          return `${raw}.${createHmac("sha256", signingKey).update(raw).digest("base64url")}`;
        };
        const agentToken = (ticketId: number, projectName: string, name: string, session: string) =>
          sign(["project", projectName, "ticket", String(ticketId), "agent", name], "project_agent", "ticket:read ticket:transition ticket:review", session);
        const leadToken = (projectName: string, name: string, session: string) =>
          sign(["project", projectName, "lead", name], "project_lead", "projects:read tickets:read tickets:manage workers:manage", session);
        console.log(`Docker Paseo ${version} ${url}; Agency ${apiUrl}; Compose project ${project}`);
        await use({ root: runtime.root, url, agencyUrl, agency, projectId: runtime.projectId, token, paseo, command, api, upload, writeFile: writeContainerFile, exec, publishGitHub, agentToken, leadToken });
      } catch (error) {
        if (error && typeof error === "object") {
          if ("stdout" in error) logs.push(String(error.stdout));
          if ("stderr" in error) logs.push(String(error.stderr));
        }
        throw error;
      } finally {
        await rm(path.join(repo, "integration/.build", project), { recursive: true, force: true });
        await mkdir(worker.project.outputDir, { recursive: true });
        {
          const output = await compose("logs", "--no-color").catch(error => ({ stdout: "", stderr: String(error) }));
          logs.push(output.stdout, output.stderr);
        }
        if (container) {
          await docker("cp", `${container}:/test/paseo/daemon.log`,
            path.join(worker.project.outputDir, `daemon-${worker.workerIndex}.jsonl`)).catch(() => {});
        }
        await writeFile(path.join(worker.project.outputDir, `daemon-${worker.workerIndex}.log`), logs.join("\n"));
        try {
          await compose("down", "--volumes", "--remove-orphans");
        } finally {
          for (const builtImage of [image, agencyImage]) {
            if (await docker("image", "inspect", builtImage).then(() => true, () => false)) await docker("image", "rm", builtImage);
          }
        }
      }
    },
    { scope: "worker", timeout: 900_000 },
  ],
  context: async ({ context, harness }, use) => {
    const allowed = [Number(new URL(harness.url).port)];
    await context.route("**/*", async route => {
      try { isolatedEndpoint(route.request().url(), allowed); await route.continue(); }
      catch { await route.abort(); }
    });
    await context.routeWebSocket(/.*/, socket => {
      isolatedEndpoint(socket.url(), allowed);
      socket.connectToServer();
    });
    await skipPluginApproval(context);
    await use(context);
  },
});
export { expect };

/** Returns the server URL field, opening Settings unless the disconnected form is shown. */
export async function connectionField(page: Page) {
  const field = page.getByLabel("Agency server URL");
  if (!(await field.isVisible())) await page.getByRole("button", { name: "Agency settings", exact: true }).click();
  return field;
}

export async function openProject(page: Page, project: string) {
  await page.getByRole("button", { name: "Select project", exact: true }).click();
  await page.getByRole("menuitem", { name: `Show project ${project}`, exact: true }).click();
}

// Records a short webm of the page in a throwaway browser context, as an agent would with recordVideo.
export async function recordWebm(browser: Browser, url: string, dir: string, drive: (page: Page) => Promise<void> = page => page.waitForTimeout(3000), size = { width: 640, height: 360 }) {
  const context = await browser.newContext({ viewport: size, recordVideo: { dir, size } });
  await skipPluginApproval(context);
  const page = await context.newPage();
  await page.goto(url);
  await drive(page);
  const video = page.video()!;
  await context.close();
  const file = path.join(dir, "qa-flow.webm");
  await video.saveAs(file);
  return readFile(file);
}

