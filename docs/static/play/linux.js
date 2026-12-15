// ssh on a demo VM, in the page: each demo VM you open a shell on boots a
// real Alpine Linux, in v86 (an x86 emulator compiled to WebAssembly),
// with its serial console in the page's terminal. web/linux/fetch.sh puts
// v86 and Alpine in linux/.
//
// cmd/browser_js.go hands the terminal over through
// globalThis.onctlLinux.open(name, done) and waits for done(err) to take
// it back: on Ctrl-], or when the shell logs out (exit), as ssh would.
// The first boot takes a minute, so the deploy ships a snapshot of a machine
// at its root prompt (web/linux/snapshot.mjs): alpine-state.bin.gz, which a
// new machine restores in a second. Without it (a deploy that didn't make
// one, or one that doesn't load) the machine boots as above.
// A machine stops while you are away from it and carries on where it was
// when you come back; destroying the VM (forget) throws it away.

const BASE = new URL("linux/", import.meta.url).href;
// The deploy's version (play.js imports this file with it): on every file
// below, so a deploy that changes v86 or Alpine isn't mixed with cached
// files from the one before.
const V = new URL(import.meta.url).search;
const DETACH = "\x1d"; // Ctrl-], telnet's escape
const MEMORY = 256 << 20;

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
    `\r\n\x1b[1mBooting Alpine Linux for ${name} inside your web browser\x1b[0m: no server anywhere,\r\n` +
      `v86 emulates an x86 PC in WebAssembly in this tab, and closing the tab ends it.\r\n` +
      `Starting takes a few seconds, or a minute without a snapshot. \x1b[1mCtrl-]\x1b[0m or \x1b[1mexit\x1b[0m takes you back to onctl.\r\n\r\n`,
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

async function boot(m) {
  if (!V86) V86 = await loadV86();
  // The CD is read in parts, as the guest asks for them (range requests),
  // and v86 needs its size for that.
  const head = await fetch(BASE + "alpine-virt.iso" + V, { method: "HEAD" });
  const size = Number(head.headers.get("content-length"));
  if (!head.ok || !size) throw new Error(`linux/alpine-virt.iso: ${head.status} ${head.statusText}`);
  if (!machines.has(m.name)) return; // destroyed while we waited

  const snapshot = await loadSnapshot();
  if (!machines.has(m.name)) return; // destroyed while we waited

  const config = {
    wasm_path: BASE + "v86.wasm" + V,
    bios: { url: BASE + "seabios.bin" + V },
    vga_bios: { url: BASE + "vgabios.bin" + V },
    cdrom: { url: BASE + "alpine-virt.iso" + V, async: true, size },
    memory_size: MEMORY,
    autostart: true,
    disable_keyboard: true,
    disable_mouse: true,
    disable_speaker: true,
  };
  if (snapshot) {
    // Already booted and logged in: the state has the kernel running.
    config.initial_state = { buffer: snapshot };
  } else {
    // The kernel and initramfs come from the ISO; booting them directly is
    // what puts the console on the serial port (the ISO's menu doesn't).
    config.bzimage = { url: BASE + "vmlinuz-virt" + V };
    config.initrd = { url: BASE + "initramfs-virt" + V };
    config.cmdline = "console=ttyS0 modules=loop,squashfs,sd-mod,usb-storage";
  }
  m.emu = new V86(config);
  // The snapshot is at a root prompt; what a login would have brought up
  // on the shell prompt comes now, once the state is in.
  if (snapshot) m.emu.add_listener("emulator-loaded", () => shell(m));
  let shown = "";
  m.emu.add_listener("download-progress", (e) => {
    if (current !== m || !e.total || e.file_name.endsWith(".iso")) return;
    const line = `  fetching ${e.file_name.split("/").pop()}: ${(e.loaded / 1e6).toFixed(1)} of ${(e.total / 1e6).toFixed(1)} MB`;
    if (line !== shown) m.term.write(`\r\x1b[K${line}${e.loaded >= e.total ? "\r\n" : ""}`);
    shown = line;
  });
  m.emu.add_listener("serial0-output-byte", (b) => output(m, b));
}

// loadSnapshot is the machine's saved state, gunzipped, or null if the
// deploy has none (or it can't be read: then the machine boots).
async function loadSnapshot() {
  try {
    const r = await fetch(BASE + "alpine-state.bin.gz" + V);
    if (!r.ok) return null;
    const raw = r.body.pipeThrough(new DecompressionStream("gzip"));
    return await new Response(raw).arrayBuffer();
  } catch (e) {
    console.warn("linux: no snapshot, booting:", e);
    return null;
  }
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
    shell(m);
  }
}

// BANNER, after the motd, says where this Linux runs: in the browser, not
// on the demo VM's made-up address.
const BANNER =
  `printf '\\033[1m%s\\033[0m\\n%s\\n\\n' 'This Alpine Linux is running inside your web browser.' ` +
  `'No server: v86 emulates the PC in WebAssembly, in this tab. Ctrl-] or exit goes back to onctl.'`;

// shell is the machine at its shell prompt: named after the VM, sized to
// the terminal (a serial line has no size of its own), and set to the time
// (a restored snapshot has the time it was made). clear hides this line;
// the motd and BANNER come back.
function shell(m) {
  m.state = "shell";
  const host = m.name.toLowerCase().replace(/[^a-z0-9-]/g, "-").slice(0, 63) || "demo";
  const now = Math.floor(Date.now() / 1000);
  m.emu.serial0_send(`hostname ${host}; date -s @${now} >/dev/null; stty rows ${m.term.rows} cols ${m.term.cols}; clear; cat /etc/motd; ${BANNER}\n`);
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
