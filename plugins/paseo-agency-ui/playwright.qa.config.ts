import { defineConfig } from "@playwright/test";
import base from "./playwright.config";

// Records QA videos: scripts in e2e/qa/*.qa.ts run against the same disposable
// Agency and Paseo stack as the browser tests, with the page recorded as a webm.
// The browser tests only match *.spec.ts, so these never run in ui:test:e2e.
const size = { width: 1280, height: 720 };
export default defineConfig({
  ...base,
  testMatch: "**/*.qa.ts",
  outputDir: "qa-results",
  use: { ...base.use, viewport: size, video: { mode: "on", size }, trace: "off", screenshot: "off" },
});
