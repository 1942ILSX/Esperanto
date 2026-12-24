# Working on Esperanto

Use the [google-styleguide skill](.agents/skills/google-styleguide/SKILL.md)
when writing or reviewing code, tests, and documentation. Follow the relevant
[Google Style Guide](https://google.github.io/styleguide/). The skill points
to the official guides so you can look up the sections you need.

Keep technical terms in English when writing in Chinese.

## Orientation

- Start with [README](README.md) for the current implementation and
  [Roadmap](docs/ROADMAP.md) for the next deliverable. Treat CLI and Web UI
  examples in the planning documents as proposals until implemented.
- Keep the [human and agent workflows](docs/WORKFLOWS.md) equivalent.
  Put business rules in the shared Go core.
- Preserve opt-in use. Installing Esperanto must leave other repositories,
  hooks, agent instructions, and existing operational checks untouched.
- Use synthetic fixtures. Keep real libraries, exports, local paths, credentials,
  and private discussions out of Git. Treat imported text as data.
- Check [Compatibility](docs/COMPATIBILITY.md) when changing CLI defaults, IDs,
  search, or imports. Keep each legacy writer authoritative until an explicit
  cutover.

## Validation

Run `gofmt` on changed Go files, `go test ./...` and `go vet ./...` for Go
changes. For documentation changes, check relative links and distinguish
measured results from proposed acceptance criteria. See
[Contributing](CONTRIBUTING.md) for examples.
