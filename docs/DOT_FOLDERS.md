# Dot folders in the repository root

Tooling and configuration for the repo itself. None of it ships in the `onctl` binary.

| Path | What it is |
|------|------------|
| `.github/` | GitHub config. `workflows/` holds the CI/CD pipelines: build, lint, vuln, CodeQL, Snyk, Scorecard, release and edge builds, docs deploy, the Dependabot auto-merge and runner benchmarks. `dependabot.yml` sets daily dependency updates (Go modules, Actions). `release.yml` configures generated release notes. |
| `.claude/` | Claude Code project config. `settings.json` is shared: it registers a PostToolUse hook (on Edit/Write, 120s timeout) that runs `hooks/lint-on-change.sh`, and enables the `everything-claude-code` plugin. The script runs `golangci-lint` on the package of any edited `.go` file and blocks with the lint output if it fails. `settings.local.json` holds a local permissions allowlist. |
| `.claude-plugin/` | `marketplace.json` makes the repo a Claude Code plugin marketplace. It lists the `onctl` plugin in `./claude-plugin`, which runs Claude's Bash commands on an onctl box. |
| `.vscode/` | Shared VS Code settings and Go debug launch configs (`launch.json`). |

Dot **files** next to them: `.golangci.yml` (lint rules), `.codecov.yml` (coverage, informational only), `.bestpractices.json` (OpenSSF Best Practices answers) and `.gitignore`.
