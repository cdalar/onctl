// Tests for docs/static/play/connect.mjs, the play page's boxctl.io login.
// Run: node --test web/play/
// They drive the module through a fake fetch, so they cover the protocol
// and its states; what a real browser does about CORS they cannot see.
import test from "node:test";
import assert from "node:assert/strict";
import { start, wait, SERVICE, LABEL } from "../../docs/static/play/connect.mjs";

const json = (body, status = 200) => ({ ok: status >= 200 && status < 300, status, json: async () => body });

// replies answers each fetch with the next entry (the last one repeats),
// and records the calls. An entry that is a function is called.
function replies(...list) {
  const calls = [];
  const fetch = async (url, init) => {
    calls.push({ url, init });
    const r = list[Math.min(calls.length - 1, list.length - 1)];
    return typeof r === "function" ? r() : r;
  };
  return { fetch, calls };
}

// A clock that only moves when wait sleeps.
function clock() {
  let t = 0;
  return { now: () => t, sleep: async (ms) => { t += ms; } };
}

const login = { id: "poll-key", code: "ABCD-1234", url: "https://boxctl.io/cli/login?code=ABCD-1234", interval: 2, expiresIn: 600 };

test("start posts the page's label and returns what the page needs", async () => {
  const { fetch, calls } = replies(json({ id: "poll-key", user_code: "ABCD-1234", verify_url: login.url, expires_in: 600, interval: 2 }));
  assert.deepEqual(await start({ fetch }), login);
  assert.equal(calls[0].url, `${SERVICE}/api/cli-login`);
  assert.equal(calls[0].init.method, "POST");
  assert.deepEqual(JSON.parse(calls[0].init.body), { label: LABEL });
  assert.equal(LABEL, "onctl.sh/play");
});

test("start says why it failed", async () => {
  await assert.rejects(start({ fetch: replies(json({}, 429)).fetch }), /busy/);
  await assert.rejects(start({ fetch: replies(json({}, 500)).fetch }), /500/);
  await assert.rejects(start({ fetch: async () => { throw new TypeError("failed to fetch"); } }), /could not be reached/);
  await assert.rejects(start({ fetch: replies(json({ id: "x" })).fetch }), /no id or link/);
});

test("wait returns the token once approved, and then stops asking", async () => {
  const { fetch, calls } = replies(json({ status: "pending" }), json({ status: "pending" }), json({ status: "approved", token: "tok" }));
  assert.deepEqual(await wait(login, { fetch, ...clock() }), { status: "approved", token: "tok" });
  assert.equal(calls.length, 3);
  assert.equal(calls[0].url, `${SERVICE}/api/cli-login/poll-key`);
});

test("wait reports a denied login", async () => {
  const { fetch } = replies(json({ status: "pending" }), json({ status: "denied" }));
  assert.deepEqual(await wait(login, { fetch, ...clock() }), { status: "denied" });
});

test("wait reports an expired login, however the service says it", async () => {
  assert.deepEqual(await wait(login, { fetch: replies(json({ status: "expired" })).fetch, ...clock() }), { status: "expired" });
  assert.deepEqual(await wait(login, { fetch: replies(json({}, 404)).fetch, ...clock() }), { status: "expired" });
});

test("wait gives up when the login's lifetime has passed", async () => {
  const { fetch, calls } = replies(json({ status: "pending" }));
  assert.deepEqual(await wait({ ...login, expiresIn: 10 }, { fetch, ...clock() }), { status: "expired" });
  assert.equal(calls.length, 5); // every 2s for 10s
});

test("a cancelled wait asks no more and never yields a token", async () => {
  const ac = new AbortController();
  const { fetch, calls } = replies(
    () => { ac.abort(); return json({ status: "approved", token: "tok" }); },
  );
  assert.deepEqual(await wait(login, { fetch, signal: ac.signal, ...clock() }), { status: "cancelled" });
  assert.equal(calls.length, 1);

  const before = new AbortController();
  before.abort();
  const none = replies(json({ status: "approved", token: "tok" }));
  assert.deepEqual(await wait(login, { fetch: none.fetch, signal: before.signal, ...clock() }), { status: "cancelled" });
  assert.equal(none.calls.length, 0);
});

test("a poll that fails is tried again", async () => {
  const { fetch } = replies(() => { throw new TypeError("offline"); }, json({}, 502), json({ status: "approved", token: "tok" }));
  assert.deepEqual(await wait(login, { fetch, ...clock() }), { status: "approved", token: "tok" });
});

test("an approval without a token is an error, not a connection", async () => {
  await assert.rejects(wait(login, { fetch: replies(json({ status: "approved" })).fetch, ...clock() }), /no token/);
});

test("one poll at a time", async () => {
  let inFlight = 0, most = 0, n = 0;
  const fetch = async () => {
    most = Math.max(most, ++inFlight);
    await new Promise((r) => setTimeout(r, 5));
    inFlight--;
    return json(++n < 3 ? { status: "pending" } : { status: "approved", token: "tok" });
  };
  await wait(login, { fetch, ...clock() });
  assert.equal(most, 1);
});
