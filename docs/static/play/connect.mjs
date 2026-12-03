// "Connect boxctl.io" on onctl.sh/play: the browser login `onctl login`
// uses (pkg/boxesapi/login.go), from the page. start() begins a login and
// wait() polls it until the visitor approved or denied it on boxctl.io,
// it expired, or the page cancelled. play.js draws the states.

// The boxes service, as onctl's boxes provider reaches it.
export const SERVICE = "https://vms-backend.boxctl.io";

// What boxctl.io's token list and approval page call this login.
export const LABEL = "onctl.sh/play";

// start begins a login. It answers {id, code, url, interval, expiresIn}:
// the key to poll with, the code the approval page shows, that page, and
// the seconds between polls and until the login expires.
export async function start({ fetch = globalThis.fetch } = {}) {
  let res;
  try {
    res = await fetch(`${SERVICE}/api/cli-login`, {
      method: "POST",
      headers: { "content-type": "application/json" },
      body: JSON.stringify({ label: LABEL }),
    });
  } catch {
    throw new Error("boxctl.io could not be reached");
  }
  if (res.status === 429) throw new Error("boxctl.io is busy: try again in a few minutes");
  if (!res.ok) throw new Error(`boxctl.io answered ${res.status}`);
  const r = await res.json();
  if (!r.id || !/^https:\/\//.test(r.verify_url || "")) throw new Error("boxctl.io's login reply had no id or link");
  return {
    id: r.id,
    code: r.user_code || "",
    url: r.verify_url,
    interval: r.interval || 2,
    expiresIn: r.expires_in || 600,
  };
}

// wait polls login until it is settled, and answers {status, token}:
// status is "approved" (with the token), "denied", "expired" or
// "cancelled" (signal aborted). One request at a time: the service forgets
// a login on its first "approved" answer, so a second poll in flight would
// be told "expired" and the token lost. A poll that fails is tried again.
export async function wait(login, { signal, fetch = globalThis.fetch, sleep = pause, now = Date.now } = {}) {
  const deadline = now() + login.expiresIn * 1000;
  while (now() < deadline) {
    await sleep(login.interval * 1000, signal);
    if (signal?.aborted) return { status: "cancelled" };
    let r;
    try {
      const res = await fetch(`${SERVICE}/api/cli-login/${encodeURIComponent(login.id)}`, { signal });
      if (res.status === 404) return { status: "expired" };
      if (!res.ok) continue;
      r = await res.json();
    } catch {
      if (signal?.aborted) return { status: "cancelled" };
      continue;
    }
    // Cancelled while the answer was on its way: the token is dropped.
    if (signal?.aborted) return { status: "cancelled" };
    if (r.status === "approved") {
      if (!r.token) throw new Error("boxctl.io approved the login but sent no token: connect again");
      return { status: "approved", token: r.token };
    }
    if (r.status === "denied" || r.status === "expired") return { status: r.status };
  }
  return { status: "expired" };
}

// pause resolves after ms, or at once when signal aborts.
function pause(ms, signal) {
  return new Promise((resolve) => {
    if (signal?.aborted) return resolve();
    const onAbort = () => { clearTimeout(t); resolve(); };
    const t = setTimeout(() => { signal?.removeEventListener("abort", onAbort); resolve(); }, ms);
    signal?.addEventListener("abort", onAbort, { once: true });
  });
}
