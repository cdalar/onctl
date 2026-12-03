// ssh on a demo VM, in the page: each demo VM you open a shell on boots a
// real Alpine Linux, in v86 (an x86 emulator compiled to WebAssembly),
// with its serial console in the page's terminal. web/linux/fetch.sh puts
// v86 and Alpine in linux/.
//
// cmd/browser_js.go hands the terminal over through
// globalThis.onctlLinux.open(name, done) and waits for done(err) to take
// it back: on Ctrl-], or when the shell logs out (exit), as ssh would.
// A machine stops while you are away from it and carries on where it was
// when you come back; destroying the VM (forget) throws it away.

const BASE = new URL("linux/", import.meta.url).href;
// The deploy's version (play.js imports this file with it): on every file
// below, so a deploy that changes v86 or Alpine isn't mixed with cached
// files from the one before.
const V = new URL(import.meta.url).search;
// The machine's v86 config, shared with web/linux/snapshot.mjs.
const { machine } = await import(`./machine.mjs${V}`);
const DETACH = "\x1d"; // Ctrl-], telnet's escape

let V86 = null; // libv86.mjs, loaded on the first shell
const machines = new Map(); // VM name -> machine
let current = null; // the machine the terminal is on

export function attached() {
  return current !== null;
}

// input is what was typed while a machine has the terminal.
export function input(data) {
  const m = current;
  if (!m) return;
  const i = data.indexOf(DETACH);
  if (i >= 0) {
    if (i > 0) m.emu.serial0_send(data.slice(0, i));
    detach(m, "");
    return;
  }
  m.emu.serial0_send(data);
}

// open gives the terminal to name's machine, booting it the first time.
export function open(term, name, done) {
  let m = machines.get(name);
  if (!m) {
    m = { name, term, emu: null, state: "booting", tail: "", out: [], done: null };
    machines.set(name, m);
  }
  m.done = done;
  current = m;
  if (m.emu) {
    flush(m);
    m.emu.run();
    if (m.state === "login") login(m);
    return;
  }
  term.write(
    `\r\n\x1b[1mBooting Alpine Linux for ${name}\x1b[0m, in this tab: v86 emulates an x86 PC in WebAssembly.\r\n` +
      `It takes a minute the first time. \x1b[1mCtrl-]\x1b[0m or \x1b[1mexit\x1b[0m takes you back to onctl.\r\n\r\n`,
  );
  boot(m).catch((e) => {
    machines.delete(name);
    if (current === m) detach(m, `booting Linux: ${(e && e.message) || e}`);
  });
}

// forget throws away the machine of a VM that was destroyed.
export function forget(name) {
  const m = machines.get(name);
  if (!m) return;
  machines.delete(name);
  if (current === m) detach(m, "");
  if (m.emu) m.emu.destroy();
}

// STATE is the machine web/linux/snapshot.mjs booted to its login prompt
// at deploy time, gzipped: restoring it skips the boot. Without it (a
// local copy that didn't make one) the page boots Alpine itself.
const STATE = "alpine-booted.state.gz";

async function boot(m) {
  if (!V86) V86 = await loadV86();
  // The CD is read in parts, as the guest asks for them (range requests),
  // and v86 needs its size for that.
  const head = await fetch(BASE + "alpine-virt.iso" + V, { method: "HEAD" });
  const size = Number(head.headers.get("content-length"));
  if (!head.ok || !size) throw new Error(`linux/alpine-virt.iso: ${head.status} ${head.statusText}`);
  const state = await fetchState(m);
  if (!machines.has(m.name)) return; // destroyed while we waited

  const config = machine(BASE, V, size, !state);
  if (state) config.initial_state = { buffer: state };
  m.emu = new V86(config);
  if (state) {
    // The snapshot is at the login prompt already: it won't print it again.
    m.state = "login";
    m.emu.add_listener("emulator-started", () => current === m && m.state === "login" && login(m));
  }
  let shown = "";
  m.emu.add_listener("download-progress", (e) => {
    if (current !== m || !e.total || e.file_name.endsWith(".iso")) return;
    const line = `  fetching ${e.file_name.split("/").pop()}: ${(e.loaded / 1e6).toFixed(1)} of ${(e.total / 1e6).toFixed(1)} MB`;
    if (line !== shown) m.term.write(`\r\x1b[K${line}${e.loaded >= e.total ? "\r\n" : ""}`);
    shown = line;
  });
  m.emu.add_listener("serial0-output-byte", (b) => output(m, b));
}

// fetchState fetches and unpacks STATE, or returns null when there is none.
async function fetchState(m) {
  const res = await fetch(BASE + STATE + V);
  if (res.status === 404) return null;
  if (!res.ok) throw new Error(`linux/${STATE}: ${res.status} ${res.statusText}`);
  const total = Number(res.headers.get("content-length")) || 0;
  let got = 0;
  const progress = new TransformStream({
    transform(chunk, ctl) {
      got += chunk.length;
      if (current === m && total) m.term.write(`\r\x1b[K  fetching ${STATE}: ${(got / 1e6).toFixed(1)} of ${(total / 1e6).toFixed(1)} MB`);
      ctl.enqueue(chunk);
    },
  });
  const body = res.body.pipeThrough(progress).pipeThrough(new DecompressionStream("gzip"));
  const state = await new Response(body).arrayBuffer();
  if (current === m && total) m.term.write("\r\n");
  return state;
}

// loadV86 imports v86 with globalThis.process hidden. Go's wasm_exec.js
// puts a stand-in process there for onctl, and v86, which decides as it
// loads whether it runs in Node by whether there is a process, would
// otherwise take Node's paths (global.setImmediate: "global is not
// defined", and the emulator never runs). Go read process when it
// started, so it doesn't miss it meanwhile.
async function loadV86() {
  const had = Object.prototype.hasOwnProperty.call(globalThis, "process");
  const proc = globalThis.process;
  delete globalThis.process;
  try {
    return (await import(BASE + "libv86.mjs" + V)).V86;
  } finally {
    if (had) globalThis.process = proc;
  }
}

// output is a byte from the machine's console. They are batched for the
// terminal, and watched for the login prompt and the shell's.
function output(m, b) {
  m.out.push(b);
  if (m.out.length === 1) queueMicrotask(() => current === m && flush(m));
  m.tail = (m.tail + String.fromCharCode(b)).slice(-32);
  if (m.tail.endsWith("login: ")) {
    if (m.state === "shell") {
      // The shell logged out: back to onctl, as ssh's exit would.
      m.state = "login";
      if (current === m) detach(m, "");
      return;
    }
    m.state = "login";
    if (current === m) login(m);
  } else if (m.state === "logging-in" && m.tail.endsWith("# ")) {
    m.state = "shell";
    // Named after the VM, and sized to the terminal: a serial line has no
    // size of its own. The clock is set too: a machine restored from the
    // deploy's snapshot keeps the time it was made. clear hides this line;
    // the motd comes back.
    const host = m.name.toLowerCase().replace(/[^a-z0-9-]/g, "-").slice(0, 63) || "demo";
    const now = Math.floor(Date.now() / 1000);
    m.emu.serial0_send(`hostname ${host}; date -s @${now} >/dev/null; stty rows ${m.term.rows} cols ${m.term.cols}; clear; cat /etc/motd\n`);
  }
}

// login logs in as root, which the live ISO has without a password.
function login(m) {
  m.state = "logging-in";
  m.emu.serial0_send("root\n");
}

function flush(m) {
  if (!m.out.length) return;
  m.term.write(new Uint8Array(m.out));
  m.out = [];
}

function detach(m, err) {
  if (current !== m) return;
  current = null;
  if (m.emu) m.emu.stop();
  const done = m.done;
  m.done = null;
  m.term.write("\r\n");
  if (done) done(err);
}
