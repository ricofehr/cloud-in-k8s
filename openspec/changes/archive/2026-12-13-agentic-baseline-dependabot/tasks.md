## 1. Agent rules

- [x] 1.1 Write `CLAUDE.md` from the template with a Project section pointing at `DEEP.md`, `README.md`, `docs/` and the specs, a style table limited to Go, Shell, Helm and the Terraform fixture, `checks` as the lint contract, and the emulated-range exemption
- [x] 1.2 Add `AGENTS.md`, `.agents/rules/project.md`, `docs/agents/opencode-compat.md`, `docs/agents/antigravity-compat.md`

## 2. Skills

- [x] 2.1 Copy `new-task`, `post-impl-check`, `push-pr` into `.agents/skills/`; adapt `post-impl-check`'s buckets, lint table and tests to the `checks` job and the `make` targets
- [x] 2.2 Run `openspec init --tools claude,opencode,antigravity --scope project` and link every shared skill into `.claude/skills/` with relative links

## 3. Agents and settings

- [x] 3.1 Render `quality-reviewer`, `security-reviewer`, `go-ic`, `helm-ic`, `shell-ic` in the Claude Code, opencode 2.x and Antigravity formats
- [x] 3.2 Add the emulated-range exemption to the three `security-reviewer` copies
- [x] 3.3 Add `.claude/settings.json` (template rules + Go, Helm, Shell allow rules, Stop hook), `.claude/hooks/stop-lint-reminder.sh` (JSON on stdout) and `.claude/scripts/base-ref`, both executable
- [x] 3.4 Merge the template and language lines into `.gitignore`, keeping every existing line

## 4. Dependabot and CI

- [x] 4.1 Add `.github/dependabot.yml` with weekly `github-actions`, `gomod`, `docker`, `helm`, grouped minor+patch, and validate it against the Dependabot schema
- [x] 4.2 Make the `checks` job's shellcheck step lint every tracked shell script plus `base-ref`; validate with `actionlint`

## 5. Docs and checks

- [x] 5.1 Add an *Agent tooling* subsection to the README's *Development* section
- [x] 5.2 Run the privacy scan on the diff and the change folder
- [x] 5.3 `openspec validate agentic-baseline-dependabot --strict`
