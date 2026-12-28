# Contributing

## Workflow

1. Open an issue first that describes the problem or the behaviour you want.
2. Branch from `main` (`fix/...`, `feat/...`, `test/...`, `docs/...`, `ci/...`).
3. Work test-first (TDD):
   - commit a failing test first (`test: ...`), failing for the right reason;
   - then the smallest change that makes it pass (`fix: ...` / `feat: ...`);
   - then refactor if needed (`refactor: ...`).
4. Describe tool behaviour as BDD scenarios in `features/*.feature` (Gherkin,
   run by godog) and tag each scenario with its issue, e.g. `@issue-3`.
5. Keep coverage at 100% of statements. Remove unreachable code instead of
   excluding it.
6. Open a pull request with `Closes #<issue>`. It is merged (rebase) once CI is green.

## Commits

Semantic, atomic, one line: `type: summary` with type one of `feat`, `fix`,
`test`, `refactor`, `docs`, `ci`, `chore`.

## Tests

```bash
gofmt -l .          # must print nothing
go vet ./...
scripts/coverage.sh  # all tests incl. BDD scenarios, fails below 100%
```

Tests never touch the network: they use fixtures in `internal/evdb/testdata`
(trimmed copies of real pages) and `httptest` servers. Do not add full copies of
ev-database.org pages; keep fixtures to the parts the parser needs.

Be careful with the live site: it blocks clients after about 20 quick requests.
Do not script bulk downloads against ev-database.org or the Wayback Machine.

## Releases

See [Releasing](#releasing) below.

### Releasing

Releases are cut from `main` by pushing a semantic version tag. The release
workflow is described in the README once it exists.
