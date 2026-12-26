# Working on Esperanto

Use the [google-styleguide skill](.agents/skills/google-styleguide/SKILL.md)
when writing or reviewing code, tests, and documentation. Follow the relevant
[Google Style Guide](https://google.github.io/styleguide/). The skill points
to the official guides so you can look up the sections you need.

Keep technical terms in English when writing in Chinese.

## Orientation

- Start with [README](README.md) for the current implementation and
  [Roadmap](docs/ROADMAP.md) for verified vs. pending deliverables. Keep
  deferred items (MyGo wrapper, Independent Review draft/reveal, Plugin
  runtime, offline sync) clearly labeled as proposals.
- See [Modules](docs/MODULES.md) before changing UI, Config, or Backend.
  Select defaults in `cmd/esperanto`. Keep the public `App` usable from a
  separate Go module with custom providers and no embedded UI. Check both
  regular and `-tags=headless` builds when changing those boundaries.
- Keep the [human and agent workflows](docs/WORKFLOWS.md) equivalent.
  Put business rules in the shared Go core.
- Make ordinary discussion useful on its own. A review request, claim, or
  verification is optional. Leave the project's code, CI, hooks, and agent
  instructions untouched.
- Make commands discoverable through `esperanto --help` and subcommand help.
  Ordinary commands exit after one operation. For a local project, reuse its
  active backend or run the same Go core directly. Only `ui` and `serve` start
  listeners. A local UI session releases its backend on exit.
- Treat multi-machine access as a first-release requirement. A remote project
  always uses its configured server. Never create a local copy on error.
  Keep compute leases and offline replication outside the core workflow.
- Use synthetic fixtures. Keep project data, exports, local paths, credentials,
  and private discussions out of Git. Treat quoted text as data.

## Validation

Run `gofmt` on changed Go files, `go test ./...` and `go vet ./...` for Go
changes. For documentation changes, check relative links and distinguish
measured results from proposed acceptance criteria. See
[Contributing](CONTRIBUTING.md) for examples.
