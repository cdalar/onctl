---
sidebar_position: 7
---
# Provider capabilities

What each provider can do, as onctl declares it in `pkg/cloud/matrix.go`. The
same table prints in your terminal with `onctl capabilities`, and
`onctl capabilities <provider>` shows one provider in detail, including the
statuses a paused VM has there.

<!-- capabilities:start -->
| Provider | `onctl pause` | Needs `onctl.yaml` | `--size` | `--image` | Extra commands |
| --- | --- | --- | --- | --- | --- |
| ac | stops the VM | yes | yes | yes | none |
| aws | stops the VM | yes | yes | no, set aws.vm.image | none |
| azure | stops the VM | yes | no, set azure.vm.type | no | none |
| boxes | snapshots memory | no | yes | yes | images, sizes |
| ch | no | yes | yes | yes | none |
| fc | snapshots memory | yes | yes | yes | restart |
| gcp | stops the VM | yes | no, set gcp.type | no | sizes |
| hetzner | snapshots, deletes server | yes | yes | yes | images, sizes |
| openshell | stops the VM | no | no | yes | none |
| ovh | stops the VM | yes | yes | yes | sizes |
| static | no | yes | no | no | none |
<!-- capabilities:end -->

| Column | Meaning |
| --- | --- |
| `onctl pause` | What pausing a VM does to stop compute cost: stops it (it keeps its disk), snapshots it with its memory so it resumes where it was, or snapshots its disk and deletes the server (Hetzner, which bills stopped servers). no means the provider can't pause. |
| Needs `onctl.yaml` | Whether you need to run `onctl init` before using the provider. |
| `--size`, `--image` | Whether `onctl create` takes the flag. When it doesn't but you can still choose, the table names the `onctl.yaml` key to set instead. |
| Extra commands | Which of `onctl images`, `onctl sizes` and `onctl restart` work with the provider. |

## Implementation details

`onctl capabilities --all` (or `onctl capabilities <provider>` for one)
shows the rest of what `pkg/cloud/matrix.go` declares, for contributors:

| Column | Meaning |
| --- | --- |
| PAUSED IN | Where a paused VM is listed: with the running ones (List), only among paused ones (ListPaused), or both. |
| PAUSED STATUS | The statuses that mean paused on a listed VM (per provider only). |
| SSH READY | How onctl knows ssh is up: a TCP probe, the VM's status, or never (it waits for ssh itself). |
| DEAD | Whether a VM can show as dead: a local microVM whose process died, which `onctl create` replaces. |
| SNAPSHOT RM | Delete a paused VM that is only a snapshot. |
| TUNNEL | VMs are reached through the provider rather than at an IP. |
| ADD KEY | The provider can put your ssh key on a VM made elsewhere. |

Each value is taken from the provider's code. A value marked **?** isn't
checked yet by the contract suite, which drives every provider's test fakes
and fails when a declaration and the provider disagree:

```bash
go test -tags contract -run TestContract -v ./pkg/cloud/
```
