// Boots Alpine once, headless, in the same v86 the page uses, and saves the
// machine at its root prompt: alpine-state.bin.gz, which docs/static/play/
// linux.js restores instead of booting (a second or two instead of a
// minute). Run after fetch.sh, on the directory it filled:
//
//   node web/linux/snapshot.mjs [dir]     (default web/linux/dist/)
//
// The machine must be configured as linux.js configures it (memory, CD,
// devices), or the state doesn't fit it.
import { readFileSync, writeFileSync } from "node:fs";
import { gzipSync } from "node:zlib";
import { resolve } from "node:path";

const dir = resolve(process.argv[2] || new URL("dist", import.meta.url).pathname);
const { V86 } = await import(`${dir}/libv86.mjs`);
const file = (n) => {
  const b = readFileSync(`${dir}/${n}`);
  return b.buffer.slice(b.byteOffset, b.byteOffset + b.length);
};

const emu = new V86({
  wasm_path: `${dir}/v86.wasm`,
  bios: { buffer: file("seabios.bin") },
  vga_bios: { buffer: file("vgabios.bin") },
  bzimage: { buffer: file("vmlinuz-virt") },
  initrd: { buffer: file("initramfs-virt") },
  // init_on_free zeroes memory as it is freed, so what boot left behind in
  // free pages doesn't end up in (and compress badly in) the snapshot.
  cmdline: "console=ttyS0 init_on_free=1 modules=loop,squashfs,sd-mod,usb-storage",
  // Read in parts, as in the page: only the blocks the boot read are kept
  // in the state, not the whole ISO.
  cdrom: { url: `${dir}/alpine-virt.iso`, async: true },
  memory_size: 256 << 20,
  autostart: true,
  disable_keyboard: true,
  disable_mouse: true,
  disable_speaker: true,
});

let tail = "";
let step = "boot";
const timer = setTimeout(() => {
  console.error(`snapshot.mjs: no progress in 5 minutes (${step}): ${JSON.stringify(tail)}`);
  process.exit(1);
}, 300000);

emu.add_listener("serial0-output-byte", async (b) => {
  tail = (tail + String.fromCharCode(b)).slice(-32);
  if (step === "boot" && tail.endsWith("login: ")) {
    step = "login";
    emu.serial0_send("root\n");
  } else if (step === "login" && tail.endsWith("# ")) {
    step = "settle";
    // Page cache freed (and zeroed), then a marker the echoed command
    // doesn't contain.
    emu.serial0_send("sync; echo 3 > /proc/sys/vm/drop_caches; echo RE''ADY\n");
  } else if (step === "settle" && tail.endsWith("READY\r\n")) {
    step = "saved";
    const state = Buffer.from(await emu.save_state());
    const out = `${dir}/alpine-state.bin.gz`;
    writeFileSync(out, gzipSync(state, { level: 9 }));
    console.log(`snapshot.mjs: ${out} (${state.length} bytes, gzipped ${readFileSync(out).length})`);
    clearTimeout(timer);
    process.exit(0);
  }
});
