// Boots the Alpine Linux that fetch.sh put in the directory given, in v86
// under Node, to its login prompt, and saves the machine there as
// alpine-booted.state.gz beside it. onctl.sh/play restores that instead
// of booting (docs/static/play/linux.js): a shell on a demo VM is a
// download away, not a boot.
//
//   node web/linux/snapshot.mjs docs/static/play/linux
//
// The machine is the page's own (machine.mjs): a state only restores on the
// machine it was saved on.
import { stat, writeFile } from "node:fs/promises";
import { resolve } from "node:path";
import { gzipSync } from "node:zlib";
import { machine } from "../../docs/static/play/machine.mjs";

const dir = resolve(process.argv[2] || new URL("dist", import.meta.url).pathname) + "/";
const TIMEOUT = 10 * 60 * 1000;
// After the prompt, for the console to go quiet before the state is taken.
const SETTLE = 2000;

const { V86 } = await import(dir + "libv86.mjs");
const { size } = await stat(dir + "alpine-virt.iso");
const emu = new V86(machine(dir, "", size, true));

const timer = setTimeout(() => {
  console.error(`snapshot.mjs: no login prompt after ${TIMEOUT / 60000} minutes`);
  process.exit(1);
}, TIMEOUT);

let tail = "";
await new Promise((done) => {
  emu.add_listener("serial0-output-byte", (b) => {
    process.stdout.write(String.fromCharCode(b));
    tail = (tail + String.fromCharCode(b)).slice(-32);
    if (tail.endsWith("login: ")) done();
  });
});
clearTimeout(timer);
await new Promise((done) => setTimeout(done, SETTLE));

emu.stop();
const state = new Uint8Array(await emu.save_state());
const gz = gzipSync(state, { level: 9 });
await writeFile(dir + "alpine-booted.state.gz", gz);
console.log(`\nsnapshot.mjs: alpine-booted.state.gz, ${(gz.length / 1e6).toFixed(1)} MB (${(state.length / 1e6).toFixed(1)} MB unpacked)`);
emu.destroy();
process.exit(0);
