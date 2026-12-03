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

const $ = (id) => document.getElementById(id);
const TOKENS = ["HCLOUD_TOKEN", "ONCTL_BOXES_TOKEN"];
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

let running = false;
let restartAfterExit = false;
function start() {
  if (running) return;
  running = true;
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

// ssh on a demo VM or an fc microVM is Linux in the page (linux.js): onctl
// hands it the terminal, and what's typed goes to it until it hands the
// terminal back. fc's create boots a microVM's with no terminal on it.
globalThis.onctlLinux = {
  open: (name, done) => linux.open(term, name, done),
  forget: (name) => linux.forget(name),
  boot: (name, opts) => linux.boot(term, name, { memoryMiB: opts.memoryMiB, cmdline: opts.cmdline }),
  state: (name) => linux.state(name),
  pause: (name) => linux.pause(name),
  resume: (name) => linux.resume(name),
};
// ssh on a box opens its terminal WebSocket here (boxterm.js), the same way.
globalThis.onctlBoxTerm = {
  open: (name, url, done) => boxterm.open(term, name, url, done),
};
term.onData((d) => {
  if (linux.attached()) linux.input(d);
  else if (boxterm.attached()) boxterm.input(d);
  else if (globalThis.onctl && running) globalThis.onctl.input(d);
});
term.onResize(({ cols, rows }) => {
  boxterm.resize(cols, rows);
  if (globalThis.onctl) globalThis.onctl.resize(cols, rows);
});
$("restart").addEventListener("click", () => {
  if (running) {
    // The tui quits; exit() then starts it again, with the provider and
    // tokens above.
    restartAfterExit = true;
    globalThis.onctl.quit();
    return;
  }
  start();
});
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
