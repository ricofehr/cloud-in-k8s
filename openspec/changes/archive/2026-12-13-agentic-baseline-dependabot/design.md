## Context

The repository already has OpenSpec (`openspec/specs/`, the archive workflow) and a CI whose
`checks` job ("lint, tests and chart") runs `golangci-lint fmt --diff`, the generated-code check,
`make lint` (go vet + golangci-lint with the layering rules), shellcheck on five named scripts,
`make test` and `make chart-lint` (helm lint + kubeconform + chart validation). The other jobs run
the end-to-end suites on kind. Architecture is documented in `DEEP.md`, `README.md` and `docs/`.
The repository is public.

## Goals / Non-Goals

**Goals:** the agent baseline a new repository gets from the shared template, adapted to what
this one already has; Dependabot on every maintained manifest; no lint gap.

**Non-Goals:** changing Go code, the chart or the API; restructuring CI; branch rulesets (set
after merge, outside this change).

## Decisions

- **Rules reference, not copy.** `CLAUDE.md` takes the template's generic sections and adds a
  short *Project* section that points at `DEEP.md`, `README.md`, `docs/` and `openspec/specs/`
  and lists the `make` targets. Duplicating the architecture would drift.
- **Languages: Go, Helm, Shell.** The single `.tf` file is the end-to-end fixture driving the
  Terraform provider against the gateway, not infrastructure code: no `terraform-ic`, and the
  style table lists it as a fixture (`terraform fmt` + `validate`, as the `e2e` job does).
- **No new `lint` job.** `checks` already lints Go, Shell and Helm. The only gap was shellcheck's
  hard-coded list: it becomes `git ls-files '*.sh' '*.bash'` plus the extension-less `base-ref`.
  `CLAUDE.md` and `post-impl-check` name `checks` as the contract.
- **Dependabot ecosystems:** `github-actions` (`/`), `gomod` (`/`), `docker` (`/`, the
  Dockerfile's `golang` build image; the distroless runtime image has no version tag to bump),
  `helm` (`/deploy/chart/cloud-in-k8s`: no chart dependency today, covered so one added later is
  watched). Excluded: `test/e2e/terraform` (its `~> 7.0` provider constraint tracks the API
  surface the gateway emulates, and no lock file is committed), `test/crds` (vendored third-party
  CRDs, no package manifest). Tool versions in `ci.yml` `env:` and the `Makefile` are not a
  Dependabot ecosystem and stay manual.
- **opencode 2.x agent format** (`steps:` from `maxTurns`, `permissions:` list denying edits for
  read-only agents) rather than the 1.x map the template renderer emits.
- **Allow rules stay read-only.** The template's wildcard `helm lint:*`, `kubeconform:*`,
  `yamllint:*`, `gofmt:*` and `shfmt:*` rules are replaced by `golangci-lint fmt --diff`,
  `gofmt -l` and `shfmt -d`: a wildcard could fetch a URL, write a file or print one from outside
  the repository without a prompt. `make` targets are not pre-approved (a PR can change them).
  Deny rules also cover `git push … --force`/`+ref` and `terraform -chdir=… apply|destroy`.
- **Stop hook prints JSON on stdout** (`systemMessage`) so the reminder is shown; it watches
  `.go`, `.sh`, `.tf`, `.tpl`, `.yml`, `.yaml`.
- **Private-range exemption.** The product emulates VPCs, so `10.0.0.0/8` and `172.16.0.0/12`
  appear as data across code, tests, chart, specs and docs. `CLAUDE.md` and the three
  `security-reviewer` copies exempt them in those places; `192.168.0.0/16` and any address
  identifying a real network stay findings.

## Risks / Trade-offs

- Dependabot will propose `golang` image minor bumps (e.g. 1.27 → 1.28) separately from the
  `go` directive in `go.mod` → reviewers keep the two aligned; CI builds the image in every
  end-to-end job, so a mismatch fails visibly.
- The exemption could hide a real address in the `10/8` range → the rule names the places and
  keeps "identifies a real network" as an absolute finding.
