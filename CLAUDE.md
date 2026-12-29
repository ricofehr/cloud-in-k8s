# cloud-in-k8s — agent rules

These rules are self-contained: they apply to every coding agent working in this repository
(Claude Code, opencode, Antigravity `agy`) and to every subagent, whatever is or is not
configured in the user's home directory. When home-level rules also exist, these win inside
this repository.

## Project

A Google Cloud compatible API on top of Kubernetes: a Go gateway serves the Google REST paths,
resources are custom resources reconciled by controllers, and a Helm chart installs it. Do not
duplicate the architecture here, read it where it lives:

- [`DEEP.md`](DEEP.md): every service and its REST paths, the design (custom resources as the
  datastore, layers, the path of a request, the network and compute backends) and the code map.
  Its REST tables are checked by `internal/wiring/deepdoc_test.go`: add or remove a method and
  its row together.
- [`README.md`](README.md): usage with `gcloud` and Terraform, the `make` targets and the layer
  layout (`internal/domain` → `internal/application` → `internal/infrastructure`, composed in
  `internal/wiring`). `golangci-lint` enforces the direction of dependencies.
- [`docs/`](docs/): installation, authentication, and per-service differences from Google Cloud.
- `openspec/specs/`: the agreed behaviour, one capability per service.

Commands (from the repository root): `make tools` once, then `make fmt`, `make lint`,
`make test`, `make chart-lint`, `make generate` after changing a custom resource type, and
`make e2e-local` for real `gcloud` and Terraform against an in-process gateway.

## Workflow phases

Every non-trivial development request follows this sequence, driven by **OpenSpec**
(spec-driven development). Each OpenSpec step is an `openspec-*` skill committed in this
repository (`.agents/skills/`, linked into `.claude/skills/`): `/opsx:explore` below means the
`openspec-explore` skill, `/opsx:propose` the `openspec-propose` skill, and so on. Where
OpenSpec also generated `/opsx:<name>` (Claude Code) or `/opsx-<name>` (opencode, `agy`)
commands, they run the same skills. The chain skills (`new-task`, `post-impl-check`,
`push-pr`) sit next to them in `.agents/skills/`, linked into `.claude/skills/` too.

1. **Task intake** — `new-task`: create the local branch.
2. **Explore** — `/opsx:explore`: think the change through with the user until the requirements
   are agreed. *(user gate 1)*
3. **Propose** — `/opsx:propose`: write the change (proposal, specs, design, tasks). The user
   confirms the proposal. *(user gate 2 — this is the plan approval)*
4. **Apply** — `/opsx:apply`: implement the tasks without asking for further approval, unless
   the scope materially changes or a fork only the user can resolve appears.
5. **Verify** — `/opsx:verify`: check the implementation against the change artifacts.
6. **Post-implementation check** — `post-impl-check`: linters, tests, dev-rules pass, two
   parallel review agents (quality + security).
7. **Push** — `push-pr`: commit, push with `--force-with-lease`, open or update the PR.
8. **Archive** — automatic: when the PR merges, `.github/workflows/openspec-archive.yml` archives
   every complete change onto the rolling `chore/openspec-archive` PR and merges it.
9. **Release** — automatic: when a `feat`, `fix` or `<type>!` PR merges,
   `.github/workflows/release.yml` tags the merge commit `vX.Y.Z`, publishes its GitHub release from
   the notes the PR added to `CHANGELOG/unreleased.md`, and merges a `chore(release)` PR that moves
   them into `CHANGELOG/CHANGELOG-X.Y.md`. After each merge, check that the tag, the release and the
   notes PR came out (`gh run list --workflow release`, `gh release view`); report a red run, and
   never tag or release by hand on top of it.

Phases 4 → 7 run as one automatic chain after gate 2. If a step fails, stop: report what failed
and what was skipped, and wait for the user. A halt is a stop, not a retry. The user can opt out
("just the check", "don't push", "no chain").

### Diff base

Every diff and PR target follows the branch's base, printed by `.claude/scripts/base-ref`
(`--name` for the bare branch name). It uses the `mr-base` helper when installed, else the base
recorded in `git config branch.<branch>.mrbase`, else the remote default branch.

## Development rules — apply on every code change

- **Clean Architecture**: dependencies point inward (domain → application → infrastructure is
  the layering; inner layers never import outer ones). Ports live in the inner layer, adapters
  in the outer.
- **SOLID**: one reason to change per unit; extend by composition; honor supertype contracts;
  small interfaces; inject collaborators.
- **Clean Code**: meaningful names, small functions, no dead code, no commented-out blocks, no
  unused imports, no comments restating the code.
- **KISS**: the simplest implementation that meets the requirement. Rule of three before
  extracting an abstraction. No error handling for impossible states.

## Coding style

The **official** style guide of each language, enforced by its linters:

| Language | Style |
|---|---|
| Go | `gofmt` via `golangci-lint fmt`, `go vet`, `golangci-lint` (`.golangci.yml`, layering rules included) |
| Shell | Google Shell Style + `shellcheck` |
| Helm / Kubernetes | `helm lint` + `kubeconform -strict` on every CI values file, `test/chart/validation.sh` |
| Terraform (end-to-end fixture only) | `terraform fmt` + `terraform validate` |

The `checks` job of `.github/workflows/ci.yml` (*lint, tests and chart*) is the contract: what it
runs (`golangci-lint fmt --diff`, generated code up to date, `make lint`, `shellcheck`,
`make test`, `make chart-lint`) must pass locally before a push. The other jobs of `ci.yml` run
the end-to-end suites on kind clusters. A sub-package config never overrides the repository root config.

## Specialist agents

Delegate scoped implementation work to the language IC agent (`<language>-ic`) and reviews to
`quality-reviewer` and `security-reviewer`. Their definitions are in `.claude/agents/` (Claude
Code), `.opencode/agents/` (opencode) and `.agents/agents/` (agy).

## PR discipline

- Never push until linters pass and both review agents are clean of HIGH and MEDIUM findings.
- Update the commit message and PR description from the full diff on every push.
- Refresh README / docs in the same commit when a public interface, flag or config changes.
- Force-push only with `--force-with-lease`. No PR labels unless asked.
- The PR title's conventional type sets the release: `feat` → minor, `fix` → patch, `<type>!` →
  major (breaking), anything else → none. Choose it deliberately. While the major version is 0,
  never use a `!` title.
- A `feat`, `fix` or breaking PR adds its release notes as one-line bullets under `### Improvement`
  or `### Bug Fix` in `CHANGELOG/unreleased.md`. Never write a version number.
- `.github/workflows/release*.yml` and `.github/scripts/release*.sh` are verbatim copies of a shared
  source: don't edit them here.

## No personal or sensitive data — ever

**Absolutely never** commit personal or sensitive data to this repository, whatever its
visibility. This covers code, config, comments, OpenSpec artifacts, docs, commit messages,
branch names, and PR or issue text.

- **Personal data**: anything about the people working here or their machines and networks:
  host names, private IP addresses and subnets, SSH users and ports, MAC addresses, Wi-Fi
  names, hardware details, absolute paths containing a username (`/Users/<name>/…`,
  `/home/<name>/…`), and email addresses beyond the git author identity.
- **Sensitive data**: secrets, tokens, API keys and private keys, even revoked or
  placeholder-looking ones.
- **Write it generically**: `192.0.2.10` (RFC 5737), `example.com`, `~/…`, `<host>`. A value
  the code really needs goes in a variable, an ignored local file, or a CI secret.
- **Scan before committing**: grep the diff and the PR text for home paths, RFC 1918 addresses
  (10/8, 172.16/12, 192.168/16), CGNAT addresses (100.64/10) and key prefixes.
- **Emulated network data is exempt**: the platform emulates Google Cloud VPC networking, so
  `10.0.0.0/8` and `172.16.0.0/12` addresses are legitimate product data in Go code and tests
  (`internal/`, `test/`), the chart and its CI values (`deploy/chart/`), the specs, `docs/`,
  `DEEP.md`, `README.md` and `.github/workflows/ci.yml` (subnetwork CIDRs, auto-mode ranges,
  Kubernetes pod and service defaults, kind cluster addresses). `192.168.0.0/16` stays forbidden
  everywhere, and an address that identifies a real network is never acceptable: check added
  addresses against any notes you have on the user's own networks, a match is a finding even in
  an exempted range. The exemption never covers commit messages or PR text. The security reviewer reports a hit as
  **HIGH** on a public repository and **MEDIUM** on a private one; both block the push.
- **Already pushed?** Stop and tell the user what is exposed and where. Never rewrite history
  on your own.
