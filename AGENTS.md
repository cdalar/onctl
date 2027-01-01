# Agent Instructions

## Overview
`onctl` is a Go-based CLI and TUI for managing local microVMs and containers (Firecracker, Cloud Hypervisor, Apple container) and hosted boxes. It includes an AI Agent Sandbox (`onctl agent`) for orchestrating coding sessions.

## Development Workflow

### Branching & Isolation
- **Branch Prefix**: Use `ai/` (e.g., `ai/fix-issue-123`). Create the branch *before* making any changes.
- **Parallelism**: To work alongside other agents/sessions, **use isolated git worktrees**. Do NOT work in the same directory as another agent.
  ```bash
  git worktree add -b ai/my-task ../onctl-ai-my-task
  cd ../onctl-ai-my-task
  ```

### Verification
Build with `make`, not a bare `go build`. Before opening a PR, run:
- `make build` (also runs `go mod tidy` and `go fmt`)
- `make lint`
- `make test`

## Project Structure
- `cmd/`: CLI commands (Cobra) and TUI logic.
- `internal/`: Core business logic and provider adapters (`providerfc/`, `providerch/`, etc.).
- `pkg/cloud/`: Shared cloud interfaces.
- `docs/`: Project documentation.

## Pull Request Workflow
- **CI Checks**: Wait for all CI checks (build, lint, tests, etc.) to pass.
- **Conversation Resolution**: If the repo has branch protection requiring conversation resolution, you **must** manually click **"Resolve conversation"** on every thread (from Copilot, reviews, etc.) in the GitHub UI. Simply replying is not enough.
- **Merge**: Use `gh pr merge <number> --auto --squash --delete-branch` once checks are green and reviews are approved.
