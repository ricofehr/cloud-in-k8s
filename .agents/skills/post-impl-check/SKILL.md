---
name: post-impl-check
description: Run linters, tests, a dev-rules pass and two parallel review agents (quality + security) on the current branch diff of this repository, fixing and iterating until clean (max 5 attempts per phase), then chain into push-pr. Use when the user says the work is "done", "ready", "let's review", invokes /post-impl-check, or automatically after /opsx:verify. Do NOT use during active implementation.
---

# post-impl-check — verify before push

This repository's own copy of the gate: it needs nothing from the user's home directory. It is
idempotent.

## Step 1 — Scope

```
BASE="$(git merge-base HEAD "$(.claude/scripts/base-ref)")"
git diff --name-only "$BASE"...HEAD
git status --porcelain
```

Bucket the changed files: Go (`.go`, `go.mod`, `go.sum`, `.golangci.yml`, the custom resource
types under `internal/infrastructure/kube/apis/`), Shell (`.sh`, `.bash`, `.claude/scripts/base-ref`),
Helm / Kubernetes (`deploy/chart/`, `deploy/argocd/`, `test/chart/`), the Terraform fixture of the
end-to-end suite (`test/e2e/terraform/`), and OpenSpec — the changes this branch adds or edits:

```
{ git diff --name-only "$BASE" -- ':/openspec/changes/'
  git ls-files --others --exclude-standard --full-name -- ':/openspec/changes/'; } |
  sed -n 's|^openspec/changes/\([^/]*\)/.*|\1|p' | grep -vx archive | sort -u
```

## Step 2 — Lint per bucket (from the repository root)

| Bucket | Auto-fix | Verify |
|---|---|---|
| Go | `make fmt` (`golangci-lint fmt`) | `golangci-lint fmt --diff`, `make lint` (`go vet` + `golangci-lint run`, layering rules included); after an API type change, `make generate` then `git diff --exit-code` |
| Shell | — | `git ls-files -z --cached --others --exclude-standard '*.sh' '*.bash' \| xargs -0 -r shellcheck` (new scripts are still untracked here), `shellcheck .claude/scripts/base-ref` |
| Helm / Kubernetes | — | `make chart-lint` (`helm lint`, `kubeconform` on every CI values file, `test/chart/validation.sh`) |
| Terraform fixture | `terraform fmt test/e2e/terraform` | `terraform -chdir=test/e2e/terraform validate` (after `init -backend=false`) |
| OpenSpec | — | `openspec validate <change> --strict` |

The `checks` job of `.github/workflows/ci.yml` (*lint, tests and chart*) is the reference: run
what it runs. Fix what the verifiers report and re-run, **at most 5 iterations per bucket**.
Still failing → stop, report, do not push. Never silence a rule (`# noqa`, `//nolint`, `# shellcheck disable`) unless it is
demonstrably wrong for that line, and say so.

## Step 3 — Tests

Run `make test` (`go test -race ./...` against a local test API server; `make tools` installs
it once). When the diff touches the gateway, the HTTP API or the Terraform fixture, also run
`make e2e-local` (real `gcloud` and Terraform against an in-process gateway). The kind-based
suites (`e2e`, `network`, `storage`, `instances` jobs) run in CI only. Fix and re-run, at most 5
attempts; still failing → stop and report.

## Step 4 — Dev-rules pass (inline)

Re-read the diff against the development rules in `CLAUDE.md` (Clean Architecture, SOLID, Clean
Code, KISS). Fix clear violations; list judgment calls for the user. Grep the diff, the OpenSpec
change folder and the commit messages for personal or sensitive data as `CLAUDE.md` defines it.

## Step 5 — Dual review (two subagents, in parallel)

Spawn `quality-reviewer` and `security-reviewer` **in one message** so they run concurrently, in
the foreground, without a team name. Reviewing the diff yourself does not count: you wrote it.
Their prompt gives only what their definitions cannot know: the scope (`git diff
"$BASE"...HEAD` plus uncommitted changes — let them read it), the branch's OpenSpec
`proposal.md` and delta specs as acceptance criteria (each WHEN/THEN scenario needs a test or an
explicit check, else MEDIUM), and any WARNING from `/opsx:verify`.

| Severity | Action |
|---|---|
| HIGH / MEDIUM | Fix, re-run linters and tests, tell the user what changed. |
| LOW / NIT | Ask the user before changing. |
| INFO | Mention only. |

## Step 6 — Mark success

Only when every phase is clean:

```
touch "$(git rev-parse --absolute-git-dir)/.claude-post-impl-ok"
```

The marker is per worktree and never tracked. Report one line per phase and the files auto-fixes
touched.

## Chain

- Marker written → invoke `push-pr` without asking.
- Marker not written → stop the chain, report what is unresolved, state that nothing was pushed.
- The user opted out ("just the check", "don't push") → stop here.
