# agent-tooling Specification

## Purpose
Defines what the repository itself provides so that coding agents (Claude Code, opencode,
Antigravity) and dependency automation work in it without any configuration in a user's home
directory.

## Requirements

### Requirement: Self-contained agent rules

The repository SHALL carry its own rules for coding agents in `CLAUDE.md`, with `AGENTS.md` and
`.agents/rules/project.md` pointing to it, covering the spec-driven workflow, the diff base,
the development rules, the coding style of the languages the repository uses, the specialist
agents, PR discipline and the ban on personal or sensitive data. The rules SHALL NOT depend on or
reference files in a user's home directory.

#### Scenario: Agent starts in a fresh clone

- **WHEN** an agent opens a clone of the repository on a machine with no home-level agent configuration
- **THEN** `CLAUDE.md` gives it the workflow, development rules and style, and refers to `DEEP.md`, `README.md` and `docs/` for the architecture

#### Scenario: No home paths in the rules

- **WHEN** the committed rules, skills and agents are searched for absolute home paths
- **THEN** none is found

#### Scenario: Emulated network ranges are allowed, real networks are not

- **WHEN** a reviewer finds a `10.0.0.0/8` or `172.16.0.0/12` address used as emulated VPC data in code, tests, chart, specs or docs
- **THEN** the rules and the security reviewer treat it as product data, while any `192.168.0.0/16` address or address identifying a real network remains a finding

### Requirement: Committed skills

The repository SHALL commit the chain skills (`new-task`, `post-impl-check`, `push-pr`) and the
OpenSpec skills in `.agents/skills/`, with a relative link for each in `.claude/skills/`. The
`post-impl-check` skill SHALL name the CI job that lints the repository and the linters of its
languages.

#### Scenario: Skills resolve in every harness

- **WHEN** Claude Code reads `.claude/skills/<name>` or opencode / Antigravity read `.agents/skills/<name>`
- **THEN** both resolve to the same skill files, and each link is relative

#### Scenario: Gate matches CI

- **WHEN** `post-impl-check` lists what to run before a push
- **THEN** it matches the steps of the `checks` job of `.github/workflows/ci.yml`

### Requirement: Specialist agents in three harness formats

The repository SHALL provide `quality-reviewer`, `security-reviewer` and one implementation
agent per language it uses (Go, Helm, Shell) in the Claude Code (`.claude/agents/`), opencode
(`.opencode/agents/`) and Antigravity (`.agents/agents/<name>/agent.md`) formats. Reviewers SHALL
be read-only in every format.

#### Scenario: Reviewer cannot edit in opencode

- **WHEN** opencode loads `.opencode/agents/quality-reviewer.md` or `security-reviewer.md`
- **THEN** its permissions deny edits

#### Scenario: One agent per language

- **WHEN** the agent directories are listed
- **THEN** each holds `go-ic`, `helm-ic`, `shell-ic`, `quality-reviewer` and `security-reviewer`

### Requirement: Local agent state is never committed

The repository SHALL ignore local agent state: `.claude/settings.local.json`,
`.claude/worktrees/` and `.claude/agent-memory/`.

#### Scenario: Local settings stay local

- **WHEN** an agent writes `.claude/settings.local.json`
- **THEN** `git status` does not list it

### Requirement: Dependabot covers every manifest ecosystem

`.github/dependabot.yml` SHALL schedule weekly version updates for every ecosystem with a
manifest the repository maintains: GitHub Actions, Go modules, the Dockerfile and the Helm chart.
Minor and patch updates SHALL be grouped per ecosystem; major updates SHALL open separate PRs.
Test fixtures that pin on purpose and vendored third-party files SHALL be excluded.

#### Scenario: Grouped minor updates

- **WHEN** several Go modules publish minor or patch releases in the same week
- **THEN** Dependabot opens one grouped PR for them

#### Scenario: Fixture left alone

- **WHEN** a new major version of the Terraform Google provider is released
- **THEN** Dependabot does not change the end-to-end Terraform fixture

### Requirement: Lint coverage of every language

CI SHALL lint every language the repository uses: Go with `golangci-lint` and `go vet`, every
tracked shell script with `shellcheck`, and the Helm chart with `helm lint` and `kubeconform`.

#### Scenario: New shell script is linted

- **WHEN** a PR adds a shell script anywhere in the repository
- **THEN** the `checks` job runs `shellcheck` on it without a workflow change
