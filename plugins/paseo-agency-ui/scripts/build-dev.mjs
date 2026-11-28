import { build } from "esbuild";
import { cp, mkdir } from "node:fs/promises";
import { fileURLToPath } from "node:url";
import path from "node:path";

const plugin = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
const out = path.resolve(plugin, "../../.dev/ui");
await mkdir(out, { recursive: true });
await cp(path.join(plugin, "paseo-plugin.json"), path.join(out, "paseo-plugin.json"));
await cp(path.join(plugin, "OVERVIEW.md"), path.join(out, "OVERVIEW.md"));
await cp(path.join(plugin, "assets"), path.join(out, "assets"), { recursive: true });
const sdk = ["@getpaseo/plugin", "@getpaseo/plugin/*", "zod"];
await Promise.all([
  build({ entryPoints: [path.join(plugin, "index.client.tsx")], outfile: path.join(out, "index.client.tsx"), bundle: true, format: "esm", jsx: "automatic", platform: "neutral", mainFields: ["module", "main"], target: "es2020", supported: { "async-await": false }, external: [...sdk, "@tanstack/react-query", "react", "react/jsx-runtime", "react-native"] }),
  build({ entryPoints: [path.join(plugin, "index.server.ts")], outfile: path.join(out, "index.server.ts"), bundle: true, format: "esm", platform: "node", target: "node20", external: sdk }),
]);
console.log(`Built the Agency UI in ${out}`);
