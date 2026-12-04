// onctl.sh/play: onctl's tui (cmd/browser_js.go, built by
// web/wasm/build.sh) in xterm.js. This file loads the WebAssembly, hands
// the terminal to globalThis.onctl, and keeps the tokens.
import { Terminal } from "./vendor/xterm.mjs";
import { FitAddon } from "./vendor/addon-fit.mjs";

// This deploy's version (?v=, index.html), on what this file loads, so a
// browser doesn't run a cached onctl or linux.js from the deploy before.
const V = new URL(import.meta.url).search;
const linux = await import(`./linux.js${V}`);
const boxterm = await import(`./boxterm.js${V}`);
const connect = await import(`./connect.mjs${V}`);

const $ = (id) => document.getElementById(id);
const TOKENS = ["HCLOUD_TOKEN", "ONCTL_BOXES_TOKEN", "ONCTL_GITHUB_TOKEN"];
const STORE = "onctl-play";

// Tokens and the provider: kept only when "remember" is ticked.
const saved = JSON.parse(localStorage.getItem(STORE) || "null");
if (saved) {
  $("remember").checked = true;
  for (const k of TOKENS) $(k).value = saved[k] || "";
  if (saved.provider !== undefined) $("provider").value = saved.provider;
}
function persist() {
  if (!$("remember").checked) {
    localStorage.removeItem(STORE);
    return;
  }
  const s = { provider: $("provider").value };
  for (const k of TOKENS) s[k] = $(k).value.trim();
  localStorage.setItem(STORE, JSON.stringify(s));
}
for (const id of ["remember", "provider", ...TOKENS]) $(id).addEventListener("change", persist);

$("keys").addEventListener("click", () => {
  const open = $("tokens").hidden;
  $("tokens").hidden = !open;
  $("keys").setAttribute("aria-expanded", String(open));
  fit.fit();
});

const term = new Terminal({
  cursorBlink: false,
  fontFamily: getComputedStyle(document.documentElement).getPropertyValue("--mono"),
  fontSize: 14,
  theme: { background: "#0b0d10", foreground: "#d7dce4", cursor: "#ffaf00", selectionBackground: "#264f78" },
  allowProposedApi: false,
});
const fit = new FitAddon();
term.loadAddon(fit);
term.open($("term"));
fit.fit();
new ResizeObserver(() => fit.fit()).observe($("term"));

function cover(status, detail = "", progress = null) {
  $("cover").hidden = false;
  $("status").textContent = status;
  $("detail").textContent = detail;
  if (progress !== null) $("progress").style.width = `${Math.round(progress * 100)}%`;
}

// The .wasm is served gzipped as a plain file and unpacked here, so it
// loads the same whatever the host does about compression.
async function loadWasm() {
  const res = await fetch(`onctl.wasm.gz${V}`);
  if (!res.ok) throw new Error(`onctl.wasm.gz: ${res.status} ${res.statusText}`);
  const total = Number(res.headers.get("content-length")) || 0;
  let got = 0;
  const counted = res.body.pipeThrough(new TransformStream({
    transform(chunk, ctl) {
      got += chunk.length;
      cover("Loading onctl…", `${(got / 1e6).toFixed(1)}${total ? ` of ${(total / 1e6).toFixed(1)}` : ""} MB`, total ? got / total : 0);
      ctl.enqueue(chunk);
    },
  }));
  const wasm = new Response(counted.pipeThrough(new DecompressionStream("gzip")), {
    headers: { "content-type": "application/wasm" },
  });
  cover("Starting onctl…", "", 1);
  const go = new Go();
  const ready = new Promise((r) => addEventListener("onctl-ready", r, { once: true }));
  const { instance } = await WebAssembly.instantiateStreaming(wasm, go.importObject);
  go.run(instance).then(() => cover("onctl stopped", "Reload the page to start it again."));
  await ready;
}

// "Connect boxctl.io": the visitor approves a login on boxctl.io and its
// token arrives here (connect.mjs), instead of being pasted under Tokens.
// The strip under the header says what the login is doing.
let pending = null; // the AbortController of the login being waited on
let leaveShell = false; // the strip is asking to leave a shell, for onctl to restart
function strip(text, link = "") {
  $("connect-strip").hidden = false;
  $("connect-text").textContent = text;
  $("connect-link").hidden = !link;
  if (link) $("connect-link").href = link;
  $("connect-close").textContent = pending ? "Cancel" : "Close";
}
function closeStrip() {
  $("connect-strip").hidden = true;
  leaveShell = false;
}
// The button is for a visitor with no boxes token, and waits out a login.
function syncConnect() {
  $("connect").hidden = Boolean($("ONCTL_BOXES_TOKEN").value.trim());
  $("connect").disabled = Boolean(pending);
}
// boxes without a token: point at the button. A strip that is already
// saying something (a login waiting, or how one ended) is left alone.
function promptConnect() {
  if ($("provider").value === "boxes" && !$("ONCTL_BOXES_TOKEN").value.trim() && $("connect-strip").hidden) {
    strip("boxes needs a boxctl.io token: press Connect boxctl.io.");
  }
}
$("connect").addEventListener("click", async () => {
  if (pending) return;
  const ac = pending = new AbortController();
  syncConnect();
  // The tab is opened now, inside the click, and sent to boxctl.io once the
  // login has started: one opened after the request would be blocked.
  const tab = window.open("", "_blank");
  strip("Starting a login on boxctl.io…");
  let sent = false; // the tab is on boxctl.io, and the visitor's from there on
  try {
    const login = await connect.start();
    if (ac.signal.aborted) {
      tab?.close();
      return;
    }
    if (tab) {
      tab.opener = null;
      tab.location = login.url;
      sent = true;
    }
    // The code is what ties the approval there to this page: anyone can
    // start a login that calls itself onctl.sh/play.
    strip(
      (tab ? "Waiting for you to approve on boxctl.io." : "Your browser blocked the new tab: open boxctl.io yourself.") +
        ` Approve only if it shows the code ${login.code}.`,
      login.url,
    );
    const r = await connect.wait(login, { signal: ac.signal });
    // Not when it was cancelled and another login is being waited on by now.
    if (pending === ac) pending = null;
    if (r.status === "approved") connected(r.token);
    else if (r.status !== "cancelled") strip(`The login ${r.status === "denied" ? "was denied" : "expired"}: press Connect boxctl.io to try again.`);
  } catch (e) {
    if (!sent) tab?.close();
    if (pending === ac) pending = null;
    if (!ac.signal.aborted) strip(`${e.message}.`);
  } finally {
    syncConnect();
  }
});
$("connect-close").addEventListener("click", () => {
  pending?.abort();
  pending = null;
  closeStrip();
  syncConnect();
});
// A connected token is a typed one from here on: in the field, kept if
// "remember" is ticked, and onctl starts again on boxes with it.
function connected(token) {
  $("ONCTL_BOXES_TOKEN").value = token;
  $("provider").value = "boxes";
  persist();
  if (boxterm.attached() || linux.attached()) {
    // onctl can't quit while a shell has the terminal.
    strip("Connected. Press Ctrl-] to leave this shell: onctl then starts on boxes.");
    leaveShell = true;
  } else {
    closeStrip();
  }
  restart();
}
$("ONCTL_BOXES_TOKEN").addEventListener("input", syncConnect);
$("provider").addEventListener("change", promptConnect);
syncConnect();

let running = false;
let restartAfterExit = false;
function start() {
  if (running) return;
  running = true;
  if (leaveShell) closeStrip();
  promptConnect();
  const env = { ONCTL_CLOUD: $("provider").value };
  for (const k of TOKENS) {
    const v = $(k).value.trim();
    if (v) env[k] = v;
  }
  term.reset();
  $("cover").hidden = true;
  term.focus();
  globalThis.onctl.start({
    cols: term.cols,
    rows: term.rows,
    env,
    write: (bytes) => term.write(bytes),
    exit: (err) => {
      running = false;
      if (restartAfterExit && !err) {
        restartAfterExit = false;
        start();
        return;
      }
      restartAfterExit = false;
      cover(err ? "onctl stopped with an error" : "onctl quit", err || "Press Enter or Restart to start it again.");
    },
  });
}

// ssh on a demo VM boots Linux in the page (linux.js): onctl hands it the
// terminal, and what's typed goes to it until it hands the terminal back.
globalThis.onctlLinux = {
  open: (name, done) => linux.open(term, name, done),
  forget: (name) => linux.forget(name),
};
// ssh on a box is the boxes service's terminal (boxterm.js).
globalThis.onctlTerminal = {
  open: (url, input, done) => boxterm.open(term, url, done, input),
};
term.onData((d) => {
  if (boxterm.attached()) boxterm.input(d);
  else if (linux.attached()) linux.input(d);
  else if (globalThis.onctl && running) globalThis.onctl.input(d);
});
term.onResize(({ cols, rows }) => {
  boxterm.resize(cols, rows);
  if (globalThis.onctl) globalThis.onctl.resize(cols, rows);
});
function restart() {
  // Still loading: onctl starts when it has, with what is above by then.
  if (!globalThis.onctl) return;
  if (running) {
    // The tui quits; exit() then starts it again, with the provider and
    // tokens above.
    restartAfterExit = true;
    globalThis.onctl.quit();
    return;
  }
  start();
}
$("restart").addEventListener("click", restart);
// Capture phase: xterm.js takes the keys typed into the terminal before
// they would bubble up here.
addEventListener("keydown", (e) => {
  if (!running && e.key === "Enter" && globalThis.onctl && !e.target.closest(".tokens, .bar")) {
    e.preventDefault();
    start();
  }
}, true);

try {
  await loadWasm();
  $("version").textContent = `onctl ${globalThis.onctl.version}`;
  start();
} catch (e) {
  cover("Couldn't load onctl", String(e && e.message || e));
}
