// machine is the v86 config of a demo VM's machine (linux.js), its files
// under base (a URL, or a directory for web/linux/snapshot.mjs) with v on
// their names; size is the ISO's. A saved state only restores on the
// machine it was saved on, so snapshot.mjs makes the deploy's state with
// this too. boot is false when the kernel and initramfs aren't needed
// (a restored state has them in memory already).
export function machine(base, v, size, boot) {
  const config = {
    wasm_path: base + "v86.wasm" + v,
    bios: { url: base + "seabios.bin" + v },
    vga_bios: { url: base + "vgabios.bin" + v },
    cdrom: { url: base + "alpine-virt.iso" + v, async: true, size },
    memory_size: 256 << 20,
    autostart: true,
    disable_keyboard: true,
    disable_mouse: true,
    disable_speaker: true,
  };
  if (boot) {
    // The kernel and initramfs come from the ISO; booting them directly is
    // what puts the console on the serial port (the ISO's menu doesn't).
    config.bzimage = { url: base + "vmlinuz-virt" + v };
    config.initrd = { url: base + "initramfs-virt" + v };
    config.cmdline = "console=ttyS0 modules=loop,squashfs,sd-mod,usb-storage";
  }
  return config;
}
