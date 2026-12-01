import assert from "node:assert/strict";
import { afterEach, beforeEach, test, mock } from "node:test";

// React Query schedules no timers when `window` is missing (as on a server). Define one before loading it.
Object.assign(globalThis, { window: { addEventListener() {}, removeEventListener() {} } });
const { QueryClient, QueryObserver } = await import("@tanstack/react-query");
const { badgeRefetchInterval, boardQuery } = await import("./queries.ts");

beforeEach(() => mock.timers.enable({ apis: ["setTimeout", "setInterval", "Date"] }));
afterEach(() => mock.timers.reset());

const settle = async () => { for (let i = 0; i < 10; i++) await Promise.resolve(); };
async function advance(ms: number) { for (let t = 0; t < ms; t += 500) { mock.timers.tick(500); await settle(); } }
const options = (_client: unknown, rpc: () => Promise<unknown>, badge: boolean) => {
  const base = boardQuery(rpc, "host", "http://agency", "r1", false);
  return badge ? { ...base, staleTime: 4000, refetchInterval: (q: { state: { status: string } }) => badgeRefetchInterval(q.state.status) } : base;
};

test("the board query has the board's key", () => {
  assert.deepEqual(boardQuery(async () => ({}), "host", "http://agency", "r1", false).queryKey, ["agency-ui", "host", "http://agency", "r1", false]);
});

test("twenty row observers make one request per refresh, also when one joins late", async () => {
  const client = new QueryClient();
  let calls = 0;
  const rpc = async () => ({ n: ++calls });
  const observers = Array.from({ length: 20 }, () => new QueryObserver(client, options(client, rpc, true) as never));
  const unsubscribe = observers.map(o => o.subscribe(() => {}));
  await settle();
  assert.equal(calls, 1);
  await advance(5000);
  assert.equal(calls, 2);
  const late = new QueryObserver(client, options(client, rpc, true) as never).subscribe(() => {});
  await settle();
  assert.equal(calls, 2);
  await advance(5000);
  assert.equal(calls, 3);
  [...unsubscribe, late].forEach(u => u());
});

test("after a failure the rows poll every 30 seconds", async () => {
  const client = new QueryClient();
  let calls = 0;
  const rpc = async () => { calls++; throw new Error("down"); };
  const stop = new QueryObserver(client, options(client, rpc, true) as never).subscribe(() => {});
  await settle();
  assert.equal(calls, 1);
  await advance(25_000);
  assert.equal(calls, 1);
  await advance(5000);
  assert.equal(calls, 2);
  stop();
});

test("with the board observing too, reads stay one per five seconds and the board keeps its pace after a failure", async () => {
  const client = new QueryClient();
  let calls = 0, fail = false;
  const rpc = async () => { calls++; if (fail) throw new Error("down"); return { n: calls }; };
  const board = new QueryObserver(client, { ...options(client, rpc, false), placeholderData: (p: unknown) => p } as never).subscribe(() => {});
  const rows = Array.from({ length: 20 }, () => new QueryObserver(client, options(client, rpc, true) as never).subscribe(() => {}));
  await settle();
  assert.equal(calls, 1);
  await advance(10_000);
  assert.equal(calls, 3);
  fail = true;
  await advance(5000);
  assert.equal(calls, 4);
  await advance(10_000); // the board's five-second interval still applies
  assert.equal(calls, 6);
  board();
  await advance(30_000);
  assert.equal(calls, 7);
  rows.forEach(u => u());
});
