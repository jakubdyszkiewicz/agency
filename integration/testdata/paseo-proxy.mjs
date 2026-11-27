// A WebSocket proxy in front of the Paseo daemon that lets a spec interfere
// with an agent launch. Agency reaches the daemon only through it. Paseo still
// creates the agent; the proxy controls what Agency hears about it.
//
// The mode file selects what happens to an agent.create.response:
//   pass       forward it (the default)
//   hold       forward it once the release file exists; the held file says
//              that the proxy holds one
//   drop-down  drop it, close Agency's connection and refuse every later
//              connection until the mode changes (Paseo is unreachable)
//
// The mode file is read for each message and connection, so a spec's change
// applies at once. Specs rely on these timing assumptions:
// - In drop-down, the proxy keeps refusing connections, however often Agency
//   retries, until the spec writes another mode. Until then Agency cannot reach
//   Paseo, and its launch and any reconciliation fail. Any mode other than
//   drop-down accepts the next connection.
// - Agency opens a new daemon connection for each operation, so the dropped
//   response ends only the launch's connection. The agent exists in Paseo
//   regardless.
// - In hold, the response waits only while Agency keeps the connection open. If
//   Agency closes it, the response is discarded.
import { createRequire } from "node:module";
import { existsSync, readFileSync, writeFileSync, mkdirSync } from "node:fs";

const require = createRequire("/usr/local/lib/node_modules/@getpaseo/cli/package.json");
const { WebSocketServer, WebSocket } = require("ws");

const dir = process.argv[2] ?? "/test/proxy";
const listen = Number(process.argv[3] ?? 6868);
const upstream = process.argv[4] ?? "ws://127.0.0.1:6767";
mkdirSync(dir, { recursive: true });
const mode = () => existsSync(`${dir}/mode`) ? readFileSync(`${dir}/mode`, "utf8").trim() : "pass";
let down = false;

const server = new WebSocketServer({ port: listen, perMessageDeflate: false });
server.on("connection", (client, request) => {
  if (down && mode() === "drop-down") {
    client.terminate();
    return;
  }
  down = false;
  // The daemon accepts its own origin; Agency's would name the proxy.
  const target = new WebSocket(upstream + request.url, { origin: upstream.replace(/^ws/, "http"), perMessageDeflate: false });
  const pending = [];
  target.on("open", () => { for (const [data, binary] of pending.splice(0)) target.send(data, { binary }); });
  client.on("message", (data, binary) => target.readyState === WebSocket.OPEN ? target.send(data, { binary }) : pending.push([data, binary]));
  target.on("message", (data, binary) => {
    // The daemon may send its JSON in binary frames.
    let type;
    try { type = JSON.parse(data.toString()).message?.type; } catch { }
    if (type !== "agent.create.response") {
      client.send(data, { binary });
      return;
    }
    switch (mode()) {
      case "hold": {
        writeFileSync(`${dir}/held`, "");
        const release = setInterval(() => {
          if (!existsSync(`${dir}/release`)) return;
          clearInterval(release);
          if (client.readyState === WebSocket.OPEN) client.send(data, { binary });
        }, 100);
        return;
      }
      case "drop-down":
        down = true;
        client.terminate();
        target.close();
        return;
      default:
        client.send(data, { binary });
    }
  });
  const close = () => { client.terminate(); target.terminate(); };
  client.on("close", close);
  target.on("close", close);
  client.on("error", error => { console.error("client", error.message); close(); });
  target.on("error", error => { console.error("daemon", error.message); close(); });
  target.on("unexpected-response", (_request, response) => { console.error("daemon refused the connection", response.statusCode); close(); });
});
server.on("listening", () => writeFileSync(`${dir}/ready`, ""));
