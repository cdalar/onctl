# Published stacks

`onctl env create -t` builds several VMs from one file
([env-stacks.md](env-stacks.md)), but everyone has to write that file. This
plan puts ready ones in
[onctl-templates](https://github.com/cdalar/onctl-templates), next to the
single-VM templates they're made of. The first is `web-store`: nginx in front
of RustFS.

## What it looks like

```bash
onctl templates list                  # web-store, type "stack"
onctl env init web-store              # writes ./web-store.yaml
onctl env create -t web-store.yaml
onctl env destroy -t web-store.yaml
```

In onctl-templates:

```
web-store/
  template.yaml    # the manifest every template has, with type: stack
  stack.yaml       # the file onctl env create reads
  README.md
```

```yaml
# web-store/template.yaml
description: Nginx in front of RustFS object storage, on two VMs.
tags: [stack, nginx, rustfs, s3]
entrypoint: stack.yaml
type: stack
```

```yaml
# web-store/stack.yaml
name: web-store
vms:
  - name: web
    applyFiles: [nginx/install.sh]
    variables: ["UPSTREAM=http://${store.ip}:9000"]
  - name: store
    applyFiles: [rustfs/rustfs.sh]
```

## Decisions

- **A stack is a template with `type: stack`**, not a separate `stacks/`
  directory with an index of its own. The manifest, the index, the site and
  `onctl templates list` then work as they are.
- **`env init` copies the file; `env create` doesn't read it from the site.**
  `destroy` and `status` find VMs by the names in the file. If they read the
  published one, a VM renamed there after you created yours would be left
  running. A copy is also yours to edit: sizes, variables, another VM.
- **`env init NAME -n OTHER`** writes `OTHER.yaml` with that `name:`, so the
  same stack can run twice. It never overwrites a file.
- **The file is always called `stack.yaml`**, so `init` needs no index lookup:
  it's `box.ResolveFile("<name>/stack.yaml")`, which also finds a local one
  while you're writing it.
- **A published stack works on any provider**, so it has no `type` or `image`
  (`2vcpu-3072mb` means something only to `ch`), and only uses published
  templates, no local files. What it needs beyond a default VM goes in its
  README.

## What stops web-store today

The file tried on aimax differs from the one above in two places, and
publishing it raises a third problem:

1. **`dns.sh`.** `ch` starts dnsmasq without a DNS server to hand out, so the
   lab's file runs a script for it on each VM. That belongs in the provider.
2. **`type: 2vcpu-3072mb`** on `store`. Whether RustFS runs at the 2 GB
   default hasn't been tried.
3. **RustFS's default login.** The `rustfs` template sets no credentials, so
   it's `rustfsadmin`/`rustfsadmin`. On a lab bridge that's harmless; on a
   cloud both VMs can have public addresses.

## Steps

1. **onctl: DNS on `ch`.** A `ch.network.dns` setting, passed to dnsmasq as
   `--dhcp-option=option:dns-server,...`, and added to the config
   `onctl init` writes. Unset hands out none, as now, which an air-gapped
   setup wants. A dnsmasq already running keeps its old options until it's
   restarted; the docs must say so.
   *Done when* the lab's file works without `dns.sh`.
2. **onctl-templates: RustFS credentials.** `RUSTFS_ACCESS_KEY` and
   `RUSTFS_SECRET_KEY` in `rustfs.sh` and its manifest. The default stays, and
   the README says to set them on a cloud, through `dotEnvFile`.
   *Done when* the default login is refused after setting them.
3. **onctl: `env init`.** *Done when* tests cover the copy, `-n`, refusing to
   overwrite, and a name that isn't a stack.
4. **onctl-templates: `type: stack` and `web-store`.** `manifest.py` learns
   the type and checks, for each stack: only the keys allowed above; every
   `applyFiles` entry is in the repo; every variable is one that template's
   manifest declares, and required ones are set; `${NAME.ip}` names a VM in
   the file. Renaming a script then fails the PR instead of breaking a stack.
   Before merging, check that front ends reading `index.yaml` don't offer a
   stack as a script to run on one VM.
   *Done when* CI fails on a stack with each of those mistakes.
5. **Try it and document it.** Run the four commands at the top against the
   published site on aimax and on one cloud, store and read back a file
   through nginx, destroy. Then update `templates.md` here and "Adding a
   template" there.

Steps 1, 2 and 3 don't depend on each other. Step 4 needs 2; step 5 needs all
of them, and an onctl release for anyone else to use it.

## Not now

- **Questions or parameters in `env init`.** Editing the copy does it.
- **Versions.** Templates have none yet, and the copy keeps the stack's file
  stable, though not the scripts it names.
- **Azure DevOps Server as a stack.** It needs step 2 of
  [env-stacks.md](env-stacks.md) first; it's then one more directory.
