#!/usr/bin/env node
import { readFile, writeFile } from "node:fs/promises";

const stateFile = new URL("state.json", import.meta.url);
const command = process.argv[2] ?? "show";
if (!(["show", "increment"].includes(command)) || process.argv.length > 3) {
  console.error("Usage: ./counter.mjs [show|increment]");
  process.exit(2);
}

let state;
try {
  state = JSON.parse(await readFile(stateFile, "utf8"));
} catch (error) {
  if (error.code !== "ENOENT") throw error;
  state = { count: 0 };
}
if (!Number.isSafeInteger(state.count) || state.count < 0) {
  throw new Error("state.json must contain a non-negative safe integer count");
}
if (command === "increment") {
  if (state.count === Number.MAX_SAFE_INTEGER) throw new Error("Counter cannot be incremented further");
  state.count++;
  await writeFile(stateFile, `${JSON.stringify(state, null, 2)}\n`);
}
console.log(state.count);
