# Stacks: several VMs from one file

A test setup is often several servers: Azure DevOps Server, object storage, a
proxy in front. You should be able to ask an AI for one in words and get it on
a host of yours, the same way every time, and throw it away after.

The AI writes **one file**; onctl makes what the file says. An AI creating VMs
one command at a time leaves nothing to run again or to destroy as a whole.

## Decisions

- **Its own command, `onctl stack`.** It was first built into `onctl env`
  (#1559, on the edge build only). "env" also means environment variables (`-e`,
  `dotEnvFile`) and dev/staging/production, and "stack" is what Docker and
  CloudFormation call this. `onctl create` makes one VM, `onctl stack` several
  that belong together. `onctl env` does what it did in v0.1.41, one VM, and is
  left out of the help.
- **All VMs are created first, then set up in the file's order.** Every address
  is known before the first script runs, so `${NAME.ip}` can point at any VM in
  the file and no dependency list is needed.
- **VMs are named `<stack>-<vm>`**, so `destroy` touches only its own.
- **The file is checked before anything is made**, unknown keys included: the
  writer may be an AI, and a mistyped key must not be ignored.
- **The first failure stops it** and leaves the VMs, to look at or destroy.
- **`create` refuses when one of the VMs exists.** Templates aren't all safe to
  run twice.
- **MCP comes last**, as a thin layer over these commands. An agent with a
  shell needs only the file format; MCP is for clients without one.

## Steps

1. **Done:** `stack create`, `stack status` (`-o json`) and `stack destroy` for a
   file with `vms:`, run on the host itself. Tried on aimax (2026-12-14, `ch`,
   Ubuntu 24.04): nginx in front of RustFS, up in 1m16s, a file stored and read
   back through nginx.
2. **Azure DevOps Server.** Needs `type: local` templates (a script run beside
   onctl, with the VM's address), and a config per VM for what `ch` takes only
   from onctl.yaml: the firmware or kernel, `ch.os` and the username. Its
   install takes about 20 minutes, so also starting from a prepared disk image.
3. **DNS and internet per stack.** `ch` hands out no DNS server, so every
   VM now needs a script for it. An air-gapped test also needs the internet cut
   off after setup; on aimax that is a hand-written nftables script.
4. **A target host**: run it on aimax from a laptop.
5. **A skill** that tells an agent the file format and to read the template
   index for what exists and which variables it takes.
6. **MCP**, over the same commands.

Ready-made stacks in onctl-templates have their own plan:
[published-stacks.md](published-stacks.md). It includes the DNS part of step 3.

## Found on the way

- MinIO's open-source server is archived and its downloads answer 410 Gone, so
  the `minio` template no longer works. RustFS (`rustfs` template) speaks S3 on
  the same ports and takes its place here.
