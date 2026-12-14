# Published stacks

`onctl stack create -f` builds several VMs from one file
([stacks.md](stacks.md)), but everyone has to write that file. This
plan puts ready ones in
[onctl-templates](https://github.com/cdalar/onctl-templates), next to the
single-VM templates they're made of. The first is `web-store`: nginx in front
of RustFS.

## What it looks like

```bash
onctl templates list                  # web-store, type "stack"
onctl stack create web-store
onctl stack create web-store -n test2 # a second one
onctl stack ls
onctl stack destroy web-store
```

In onctl-templates:

```
web-store/
  template.yaml    # the manifest every template has, with type: stack
  stack.yaml       # the file onctl stack create reads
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

- **A stack is a template with `type: stack`**, in a directory like the
  others. The manifest, the site and `onctl templates list` then work nearly as
  they are.
- **`index.yaml` lists stacks under their own `stacks:` key**, not among
  `templates:`. Front ends reading `templates:` ignore the type, and would
  offer a stack as a script to run on one VM.
- **`stack create NAME` keeps a copy of the file** in onctl's configuration
  directory, and `destroy` and `status` read that. They find VMs by the names in
  the file: reading the published one, they would miss a VM renamed there since,
  and leave it running. The copy is only on the machine that made the stack.
- **No `init` command.** To change sizes or add a VM, save the published file
  and use `-f`.
- **The file is always called `stack.yaml`**, so `create` needs no index
  lookup: it's `box.ResolveFile("<name>/stack.yaml")`, which also finds a local
  one while you're writing it.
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
3. **onctl: `stack create NAME`**, `stack ls`, and names for `status` and
   `destroy`. *Done when* tests cover the copy, `-n`, a name already in use, and
   a name that isn't a stack.
4. **onctl-templates: `type: stack` and `web-store`.** `manifest.py` learns
   the type and checks, for each stack: only the keys allowed above; every
   `applyFiles` entry is in the repo; every variable is one that template's
   manifest declares, and required ones are set; `${NAME.ip}` names a VM in
   the file. Renaming a script then fails the PR instead of breaking a stack.
   `generate_index.py` writes the `stacks:` key, and `onctl templates list`
   reads it.
   *Done when* CI fails on a stack with each of those mistakes.
5. **Try it and document it.** Run the commands at the top against the
   published site on aimax and on one cloud, store and read back a file
   through nginx, destroy. Then update `templates.md` here and "Adding a
   template" there.

Steps 1, 2 and 3 don't depend on each other. Step 4 needs 2; step 5 needs all
of them, and an onctl release for anyone else to use it.

## Not now

- **Questions or parameters in `stack create`.** `-f` with your own file does it.
- **Versions.** Templates have none yet, and the copy keeps the stack's file
  stable, though not the scripts it names.
- **Azure DevOps Server as a stack.** It needs step 2 of
  [stacks.md](stacks.md) first; it's then one more directory.
