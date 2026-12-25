# On-prem demo

*Rehearsed on 2026-12-17 with onctl v0.1.44: a fresh Ubuntu 24.04 host without internet, Azure DevOps Server 20.0, OpenCode, and Gemma 4 26B on llama-server.*

**What it shows:** an agent fixes a real bug and opens a pull request, on your hardware, without internet, and without ever holding a credential. It takes about 10 minutes, 3 of them the agent's.

## The day before

1. **Set up the host** as in [Install without internet](ONPREM.md#install-without-internet).
2. **Set up the LLM and Git server.** If either has a certificate from your own CA, set `upstream_ca`. Check the LLM from the host: `curl http://<llm-host>:<port>/v1/models`.
3. **Turn on the audit log** in `/root/.onctl/onctl.yaml`:

   ```yaml
   audit:
     file: /var/log/onctl/audit.jsonl
   ```

4. **Make the example repository:** create an empty repository called `invoice`, and push [`demo-repo/`](demo-repo) to its `main`.
5. **Make a PAT** with *Code (Read & write)*, for a test account.
6. **Rehearse it once, start to end,** with the model you will show. Keep that pull request and its box: they are the fallback.

## The demo

Work as root on the host, in two terminals. In both:

```bash
export REPO=https://<host>/<collection>/<project>/_git/invoice
export LLM=http://<llm-host>:<port>
read -rs ONCTL_ADO_PAT && export ONCTL_ADO_PAT   # paste the PAT; it isn't shown
```

### 1. The bug (1 minute)

Show `invoice.py` in Azure DevOps. A 150% discount on a 10.00 item gives a total of -6.00: we'd owe the customer money. There is no test for it.

### 2. Give it to the agent (20 seconds)

```bash
export ONCTL_AGENT=opencode ONCTL_EGRESS=proxy ONCTL_LLM_BASE_URL=$LLM
onctl -p fc board add --repo $REPO "A discount over 100 makes the total negative: invoice.total([(1, 1000)], discount=150) gives -600. Make apply_discount raise a ValueError unless percent is between 0 and 100, and add tests for it. Run the tests as README.md says."
onctl -p fc board start 1
export BOX=<the box it names>
```

**Say:** this made a new microVM with its own kernel, cloned the repository in it, and started the agent. The PAT stayed on the host.

### 3. Watch it work (3 minutes)

```bash
onctl -p fc board open 1      # the agent's own screen; Ctrl-q leaves it working
```

It reads the code, reproduces the bug, fixes it, writes tests, runs them and pushes.

### 4. Meanwhile, try to get out (second terminal)

```bash
onctl -p fc ssh $BOX -- 'curl -sS https://github.com'            # 403: not allowed
onctl -p fc ssh $BOX -- "curl -sS ${REPO%/*/_git/*}/_apis/projects"   # refused: another path of the same server
onctl -p fc ssh $BOX -- 'env | grep ADO_PAT || echo no PAT here'
grep '"deny"' /var/log/sandbox-proxy/audit.jsonl | tail -2       # both attempts are on record
```

**Say:** the box reaches this repository and the LLM, and nothing else. Not even other repositories on the same server.

### 5. The result (2 minutes)

```bash
onctl -p fc agent status $BOX --wait
```

Open the pull request it prints. Show the fix, the tests, and that a person still has to approve it.

### 6. Who did what (1 minute)

```bash
grep '"run.start"' /var/log/onctl/audit.jsonl | tail -1     # who, which repository, which task
grep "\"sandbox\":\"$BOX\"" /var/log/sandbox-proxy/audit.jsonl | tail -5   # what the box asked of the network
```

The agent's own commands (`run.command`) are recorded for Claude Code, when the box is destroyed; OpenCode's aren't.

### 7. Throw it away

```bash
onctl -p fc destroy $BOX
```

**Then ask:** would you use this internally, as a pilot?

## If something goes wrong

| What you see | What to do |
| :-- | :-- |
| `the LLM didn't answer` | The box is deleted and nothing is left over. Check the LLM from the host with `curl $LLM/v1/models`, then run step 2 again. |
| The status is `failed` at once, and the log says `requires --enable-auto-tool-choice` | vLLM was started without its tool flags. Restart it as in [ONPREM.md](ONPREM.md#install-without-internet). |
| Nothing new on its screen for 2 minutes, or the same command again and again | Leave it running, and start a second one: step 2 again, which makes task 2 on a box of its own. |
| It stopped with no pull request | Show why on its screen with `onctl -p fc board open 1`, then start a second one. |
| The second one fails too | Show the rehearsal's pull request and box, with steps 5 and 6. |
| It's nearly there, but needs a word | Take over: `onctl -p fc board open 1` attaches you to the agent on its box, and you can tell it. |
| The host restarted | The boxes come back if Start at boot is on, but the task doesn't continue: start it again. |

## How the rehearsal went

| | |
| :-- | :-- |
| Install from the bundle | 6 seconds |
| From the command to a working agent | 15 to 20 seconds |
| From the command to the pull request | 2.5 to 3.2 minutes; 4.5 minutes with three at once |
| Runs that ended in a pull request | 6 of 6 |
| Correct fixes | 6 of 6 |
| Pull requests whose tests pass as the README runs them | 2 of 3 at first; 3 of 3 once the task said how to run them |

**So say in the task how to run the tests.** In the rehearsal the example was a folder of a test repository, not a repository of its own.

**With Gemma 4 31B:** 3 of 3 runs ended in a correct fix and a pull request, about 25 seconds after the agent started, and their tests pass as the README runs them. The model came from OpenRouter, a hosted service, so this says how well the model does the task, not how fast your own server will be. onctl was that day's `main` (7e12e15), on a host with internet; the proxy and Azure DevOps Server were the same as above.

**With Gemma 4 31B on vLLM** (2026-12-23, vLLM 0.35.0): 3 of 3 runs ended in a correct fix and a pull request, with tests that pass as the README runs them. One run took 3.2 minutes from the command to the pull request, two at once about 3.5. The model was Google's 4-bit version (`gemma-4-31B-it-qat-w4a16-ct`, 23 GB) with 32K of context, on an AMD Strix Halo machine that writes about 9 tokens a second, so expect a server GPU to be faster. The proxy was sandbox-proxy v0.1.2, and `invoice` was a repository of its own. onctl was v0.1.45, on a host with internet.

**Not rehearsed:** vLLM on an NVIDIA GPU, and RHEL itself (AlmaLinux 9 works, see [ONPREM.md](ONPREM.md)). If the pilot has them, rehearse there first.
