package run

// OpenCode (opencode.ai), the open-source coding agent, for running with a
// model of your own. Version 2, pinned: its configuration and flags differ
// from 1.x's, which is what opencode.ai/install and npm's opencode-ai still
// install. A run on a box configures it (onctl's cmd/claudellm.go) and
// turns its self-update off.

// OpenCodeVersion is the OpenCode put on boxes.
const OpenCodeVersion = "2.5.1"

// openCodeSHA512 is each platform package's tarball's checksum, from npm's
// registry, by npm's name for the architecture.
var openCodeSHA512 = map[string]string{
	"x64":   "534346e687d5b1c327a19a036acf4d51f67ee9d0dcdba4e6d72841069711d8b8a8b5e2f3cb87722a3c585454c58d2d148a7aa228b9f48897db0f31b85d438d8e",
	"arm64": "d8267457415de5b7b80752be7a1f41f1421283e2f189f5e5c2c88e306082819b3061ea95acf2eeed76d7034f96624fec0000bab327547abf18271a04249c0ca4",
}

// OpenCodePackage is where OpenCode for a Linux box of machine (uname -m:
// x86_64 or aarch64) is, and its SHA-512; ok is false for another machine.
// The tarball holds the one executable at package/bin/opencode.
func OpenCodePackage(machine string) (url, sha512 string, ok bool) {
	arch := map[string]string{"x86_64": "x64", "amd64": "x64", "aarch64": "arm64", "arm64": "arm64"}[machine]
	if arch == "" {
		return "", "", false
	}
	return "https://registry.npmjs.org/@opencode/cli-linux-" + arch + "/-/cli-linux-" + arch + "-" + OpenCodeVersion + ".tgz", openCodeSHA512[arch], true
}

// openCodeInstall installs OpenCodePackage on the box it runs on.
func openCodeInstall() string {
	var cases string
	for _, m := range []string{"x86_64", "aarch64"} {
		url, sum, _ := OpenCodePackage(m)
		cases += m + ") u=" + url + " s=" + sum + " ;; "
	}
	return `( set -e; case $(uname -m) in ` + cases + `*) echo "no OpenCode for $(uname -m)"; exit 1 ;; esac; ` +
		`t=$(mktemp -d); trap 'rm -rf "$t"' EXIT; curl -fsSL -o "$t/o.tgz" "$u"; echo "$s  $t/o.tgz" | sha512sum -c - >/dev/null; ` +
		`tar -xzf "$t/o.tgz" -C "$t" package/bin/opencode; mkdir -p "$HOME/.opencode/bin"; install -m 755 "$t/package/bin/opencode" "$HOME/.opencode/bin/opencode" )`
}

// OpenCode runs unattended with a server of its own (--standalone, not the
// background one it otherwise leaves running) and approves what it would
// ask for, as Claude does there. It exits non-zero when the model can't be
// reached or refuses. Started cold with --prompt it sends that before it has
// read its configuration, to its default model instead of the configured one;
// listing the models first makes its server load it (starting the server
// alone doesn't).
var OpenCode = &Agent{
	Name: "opencode", Title: "OpenCode", Product: "OpenCode " + OpenCodeVersion,
	Bin: "opencode", BinDir: ".opencode/bin", Install: openCodeInstall(),
	PromptFlag: "--prompt", Warm: "opencode models", Mux: "herdr", Continue: "--continue",
	Task: func(args string) string {
		return `opencode run --standalone --auto --format json ` + args + ` -- "$(cat "$d/prompt.txt")" </dev/null`
	},
}
