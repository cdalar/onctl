// ssh on a demo VM, in the page: each demo VM you open a shell on boots a
// real Alpine Linux, in v86 (an x86 emulator compiled to WebAssembly),
// with its serial console in the page's terminal. web/linux/fetch.sh puts
// v86 and Alpine in linux/.
//
// cmd/browser_js.go hands the terminal over through
// globalThis.onctlLinux.open(name, done) and waits for done(err) to take
// it back: on Ctrl-], or when the shell logs out (exit), as ssh would.
// A demo VM's machine boots on its first shell and stops while you are
// away from it, carrying on where it was when you come back; destroying
// the VM (forget) throws it away.
//
// The fc provider (cmd/browserfc_js.go) runs microVMs: boot(name, opts)
// starts one's machine when it is created, as fc starts a firecracker
// process, and it boots and keeps running with no terminal on it;
// pause and resume stop and start its CPU, and state(name) says how it
// is doing.

const BASE = new URL("linux/", import.meta.url).href;
// The deploy's version (play.js imports this file with it): on every file
// below, so a deploy that changes v86 or Alpine isn't mixed with cached
// files from the one before.
const V = new URL(import.meta.url).search;
const DETACH = "\x1d"; // Ctrl-], telnet's escape
const MEMORY = 256 << 20;
const DEMO_CMDLINE = "console=ttyS0 modules=loop,squashfs,sd-mod,usb-storage";
// What a machine said while no terminal was on it, kept for when one is.
const KEEP = 256 << 10;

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

function machine(term, name, opts) {
  const m = {
    name, term, emu: null, state: "booting", tail: "", out: [], done: null,
    // A microVM's runs on without a terminal; a demo VM's stops.
    background: !!opts.background,
    memory: opts.memoryMiB ? opts.memoryMiB << 20 : MEMORY,
    cmdline: opts.cmdline || DEMO_CMDLINE,
    paused: false,
    failed: false,
  };
  machines.set(name, m);
  return m;
}

// open gives the terminal to name's machine, booting it the first time.
export function open(term, name, done) {
  let m = machines.get(name);
  if (!m) m = machine(term, name, {});
  m.done = done;
  current = m;
  if (m.started && !m.failed) {
    if (m.background) {
      term.write(
        `\r\n\x1b[1m${name}\x1b[0m: the serial console of its microVM. ` +
          `\x1b[1mCtrl-]\x1b[0m or \x1b[1mexit\x1b[0m takes you back to onctl.\r\n\r\n`,
      );
    }
    flush(m);
    if (!m.emu) return; // still fetching v86: it starts on its own
    if (!m.paused) m.emu.run();
    if (m.state === "login") login(m);
    else if (m.state === "shell") m.emu.serial0_send("\n");
    return;
  }
  term.write(
    `\r\n\x1b[1mBooting Alpine Linux for ${name}\x1b[0m, in this tab: v86 emulates an x86 PC in WebAssembly.\r\n` +
      `It takes a minute the first time. \x1b[1mCtrl-]\x1b[0m or \x1b[1mexit\x1b[0m takes you back to onctl.\r\n\r\n`,
  );
  start(m);
}

// boot starts a microVM's machine with no terminal on it: opts has its
// memoryMiB and kernel cmdline. The terminal is only for open; it is
// passed now to write to once one is.
export function boot(term, name, opts) {
  forget(name);
  const m = machine(term, name, { ...opts, background: true });
  start(m);
}

// state is how name's machine is doing: booting, ready (at its login or
// shell), paused, failed, or "" when there is none.
export function state(name) {
  const m = machines.get(name);
  if (!m) return "";
  if (m.failed) return "failed";
  if (m.paused) return "paused";
  return m.state === "booting" ? "booting" : "ready";
}

// pause stops a machine's CPU; resume starts it again where it was.
export function pause(name) {
  const m = machines.get(name);
  if (!m) return;
  m.paused = true;
  if (m.emu) m.emu.stop();
}

export function resume(name) {
  const m = machines.get(name);
  if (!m) return;
  m.paused = false;
  if (m.emu && (m.background || current === m)) m.emu.run();
}

function start(m) {
  m.started = true;
  m.failed = false;
  boot86(m).catch((e) => {
    const msg = `booting Linux: ${(e && e.message) || e}`;
    if (m.background) m.failed = true;
    else machines.delete(m.name);
    if (current === m) detach(m, msg);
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

async function boot86(m) {
  if (!V86) V86 = await loadV86();
  // The CD is read in parts, as the guest asks for them (range requests),
  // and v86 needs its size for that.
  const head = await fetch(BASE + "alpine-virt.iso" + V, { method: "HEAD" });
  const size = Number(head.headers.get("content-length"));
  if (!head.ok || !size) throw new Error(`linux/alpine-virt.iso: ${head.status} ${head.statusText}`);
  if (machines.get(m.name) !== m) return; // destroyed while we waited

  m.emu = new V86({
    wasm_path: BASE + "v86.wasm" + V,
    bios: { url: BASE + "seabios.bin" + V },
    vga_bios: { url: BASE + "vgabios.bin" + V },
    // The kernel and initramfs come from the ISO; booting them directly is
    // what puts the console on the serial port (the ISO's menu doesn't).
    bzimage: { url: BASE + "vmlinuz-virt" + V },
    initrd: { url: BASE + "initramfs-virt" + V },
    cmdline: m.cmdline,
    cdrom: { url: BASE + "alpine-virt.iso" + V, async: true, size },
    memory_size: m.memory,
    autostart: !m.paused,
    disable_keyboard: true,
    disable_mouse: true,
    disable_speaker: true,
  });
  let shown = "";
  m.emu.add_listener("download-progress", (e) => {
    if (current !== m || !e.total || e.file_name.endsWith(".iso")) return;
    const line = `  fetching ${e.file_name.split("/").pop()}: ${(e.loaded / 1e6).toFixed(1)} of ${(e.total / 1e6).toFixed(1)} MB`;
    if (line !== shown) m.term.write(`\r\x1b[K${line}${e.loaded >= e.total ? "\r\n" : ""}`);
    shown = line;
  });
  m.emu.add_listener("serial0-output-byte", (b) => output(m, b));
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
  if (current !== m && m.out.length > KEEP) m.out.splice(0, m.out.length - KEEP / 2);
  m.tail = (m.tail + String.fromCharCode(b)).slice(-32);
  if (m.tail.endsWith("login: ")) {
    if (m.state === "shell" && current !== m) {
      // Logged out with no terminal on it: it waits at its login.
      m.state = "login";
      return;
    }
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
    // size of its own. clear hides this line; the motd comes back.
    const host = m.name.toLowerCase().replace(/[^a-z0-9-]/g, "-").slice(0, 63) || "demo";
    m.emu.serial0_send(`hostname ${host}; stty rows ${m.term.rows} cols ${m.term.cols}; clear; cat /etc/motd\n`);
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
  if (m.emu && !m.background) m.emu.stop();
  const done = m.done;
  m.done = null;
  m.term.write("\r\n");
  if (done) done(err);
}
