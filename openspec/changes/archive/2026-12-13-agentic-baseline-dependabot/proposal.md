## Why

The repository has OpenSpec and a full CI, but nothing that lets a coding agent work in it
without the maintainer's home configuration: no rules file, no committed skills, no reviewer or
specialist agents. Dependencies are not watched either: Go modules, GitHub Actions, the Docker
base images and the chart only move when someone remembers to bump them.

## What Changes

- Add self-contained agent rules: `CLAUDE.md` (workflow phases, diff base, development rules,
  coding style for Go, Shell, Helm and the Terraform fixture, specialist agents, PR discipline,
  no personal or sensitive data, with an exemption for the emulated VPC ranges), pointing at
  `DEEP.md`, `README.md` and `docs/` for the architecture instead of duplicating it; `AGENTS.md`,
  `.agents/rules/project.md` and the opencode / Antigravity compatibility notes.
- Commit the skills: chain skills `new-task`, `post-impl-check` (lint table matching the `checks`
  job of `ci.yml`), `push-pr`, and the project-scoped OpenSpec skills in `.agents/skills/`, each
  linked into `.claude/skills/`.
- Add agents `quality-reviewer`, `security-reviewer`, `go-ic`, `helm-ic` and `shell-ic` in the
  Claude Code, opencode 2.x and Antigravity formats.
- Add `.claude/settings.json` (narrow read-only allow rules, ask on push / PR creation, deny force push
  and Terraform apply/destroy, a Stop hook reminding of `post-impl-check`), the hook and the
  `.claude/scripts/base-ref` helper; ignore local agent state in `.gitignore`.
- Add `.github/dependabot.yml`: weekly `github-actions`, `gomod`, `docker` and `helm` updates,
  minor and patch grouped per ecosystem.
- CI: the `checks` job's shellcheck step lints every tracked shell script (it listed five by
  name) plus the extension-less `base-ref` helper. No new lint job: `checks` already runs
  golangci-lint, go vet, shellcheck and helm lint.
- README: an *Agent tooling* subsection under *Development*.

## Capabilities

### New Capabilities

- `agent-tooling`: what the repository provides so coding agents and dependency automation work
  in it on their own: rules, skills, agents, Dependabot coverage and lint coverage.

### Modified Capabilities

None.

## Impact

Repository tooling only: no Go code, chart template or API changes. `ci.yml`'s `checks` job
lints more shell scripts. Dependabot starts opening weekly PRs once merged.
