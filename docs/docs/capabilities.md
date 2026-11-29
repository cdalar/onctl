---
sidebar_position: 7
---
# Provider capabilities

What each provider can do, as onctl declares it in `pkg/cloud/matrix.go`. The
same table prints in your terminal with `onctl capabilities`, and
`onctl capabilities <provider>` shows one provider in detail, including the
statuses a paused VM has there.

<!-- capabilities:start -->
| PROVIDER | PAUSE | PAUSED IN | SSH READY | DEAD | NO CONFIG | --SIZE | --IMAGE | IMAGES | SIZES | RESTART | SNAPSHOT RM | TUNNEL | ADD KEY |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| ac | stop | List | status | — ? | — ? | ✅ | ✅ | — | — | — | — | — | — |
| aws | stop | List | never | — ? | — ? | ✅ ? | via aws.vm.image ? | — | — | — | — | — | — |
| azure | stop | List | never | — ? | — ? | via azure.vm.type ? | — ? | — | — | — | — | — | — |
| boxes | snapshot memory ? | List | status | — ? | ✅ ? | ✅ | ✅ | ✅ | ✅ | — | — | ✅ | ✅ |
| ch | — | — | probe ? | ✅ | — ? | ✅ ? | ✅ ? | — | — | — | — | — | — |
| fc | snapshot memory | ListPaused | status | ✅ | — ? | ✅ ? | ✅ ? | — | — | ✅ | — | — | — |
| gcp | stop | List ? | never ? | — ? | — ? | via gcp.type ? | — ? | — | ✅ | — | — | — | — |
| hetzner | snapshot, delete | ListPaused | never ? | — ? | — ? | ✅ ? | ✅ ? | ✅ | ✅ | — | ✅ | — | — |
| openshell | stop | List | status | — ? | ✅ ? | — ? | ✅ ? | — | — | — | — | ✅ | — |
| ovh | stop | both | never | — ? | — ? | ✅ ? | ✅ ? | — | ✅ | — | — | — | — |
| static | — | — | never ? | — ? | — ? | — | — | — | — | — | — | — | — |

? = declared from the provider's code, not yet proven by the contract suite.
<!-- capabilities:end -->

| Column | Meaning |
| --- | --- |
| PAUSE | What `onctl pause` does: stop the VM (it keeps its disk), snapshot its memory and keep it, or snapshot the disk and delete the server (Hetzner, which bills stopped servers). — means pause isn't supported. |
| PAUSED IN | Where a paused VM is listed: with the running ones (List), only among paused ones (ListPaused), or both. |
| SSH READY | How onctl knows ssh is up: a TCP probe, the VM's status, or never (it waits for ssh itself). |
| DEAD | Whether a VM can show as dead: a local microVM whose process died, which `onctl create` replaces. |
| NO CONFIG | Whether the provider works without an `onctl.yaml`. |
| --SIZE, --IMAGE | Whether a size or image you ask for is used, and through which config key when it isn't read from the request. — means asking for one fails. |
| IMAGES, SIZES | Whether `onctl images` and `onctl sizes` can list them. |
| RESTART | Cold-boot a VM from its own disk (`onctl restart`). |
| SNAPSHOT RM | Delete a paused VM that is only a snapshot. |
| TUNNEL | VMs are reached through the provider rather than at an IP. |
| ADD KEY | The provider can put your ssh key on a VM made elsewhere. |

Each value is taken from the provider's code. A value marked **?** isn't
checked yet by the contract suite, which drives every provider's test fakes
and fails when a declaration and the provider disagree:

```bash
go test -tags contract -run TestContract -v ./pkg/cloud/
```
