# Dot folders in the repository root

Tooling and configuration for the repo itself. None of it ships in the `onctl` binary.

| Path | What it is |
|------|------------|
| `.github/` | GitHub config. `workflows/` holds the CI/CD pipelines: build, lint, vuln, CodeQL, Snyk, Scorecard, release and edge builds, docs deploy, the Dependabot auto-merge and runner benchmarks. `dependabot.yml` sets daily dependency updates (Go modules, Actions) and weekly Docker updates. `release.yml` configures generated release notes. |
| `.claude/` | Claude Code project config. `settings.json` is shared. `hooks/lint-on-change.sh` is a PostToolUse hook that runs `golangci-lint` on the package of any edited `.go` file. `settings.local.json` holds a local permissions allowlist. |
| `.claude-plugin/` | `marketplace.json` makes the repo a Claude Code plugin marketplace. It lists the `onctl` plugin in `./claude-plugin`, which runs Claude's Bash commands on an onctl box. |
| `.clinerules/` | Rules for the Cline AI assistant (`onctl-development.md`): Go conventions, linting and error handling. |
| `.devcontainer/` | Dev container / Codespaces setup (`devcontainer.json`, `Dockerfile`). Dependabot keeps its base image current. |
| `.vscode/` | Shared VS Code settings and Go debug launch configs (`launch.json`). |

Dot **files** next to them: `.golangci.yml` (lint rules), `.codecov.yml` (coverage, informational only), `.bestpractices.json` (OpenSSF Best Practices answers) and `.gitignore`.
