# quern

> Query JSON on standard input with SQL.

**Status: early.** This build filters and prints: a select list, `WHERE`,
`ORDER BY` and `LIMIT`. Counting, grouping and joining are not implemented yet.
`quern --help` says what the build you have runs.

quern takes one SQL query as its argument and runs it over the JSON it reads
from standard input, which the query names `stdin`:

```text
furrow ls --json | quern "select id, title from stdin where lane = 'ready'"
```

What quern is designed to do, and why: [docs/design.md](docs/design.md). The
dialect is that of DuckDB, except for
[the listed differences](docs/duckdb-differences.md).

A quern is a hand mill for grinding grain.

## Install

```sh
brew install akira-toriyama/tap/quern                          # Homebrew: the latest release
go install github.com/akira-toriyama/quern/cmd/quern@latest    # Go 1.27 or newer
nix run github:akira-toriyama/quern -- --version               # Nix, without installing it
```

- Homebrew needs a published [release](https://github.com/akira-toriyama/quern/releases).
  The other two build from source, and report their version as `dev`.
- Each release has archives for Linux and macOS (amd64 and arm64) and
  `checksums.txt`. To check that an archive was built by a workflow of this
  repository, run `gh attestation verify <archive> --repo akira-toriyama/quern`.

## Development

```sh
sh scripts/check.sh                      # build / vet / gofmt / test -race / lint / smoke / release dry run
sh build.sh                              # bin/quern, with the version stamped from git
nix develop                              # optional: go, golangci-lint, govulncheck, goreleaser
git config core.hooksPath scripts/hooks  # once per clone: commit-msg runs `glyph lint --stdin`
glyph lint --range origin/main..HEAD     # before pushing: the check CI runs
```

Commits follow the fleet
[commit convention](https://github.com/akira-toriyama/.github/blob/main/CONTRIBUTING.md);
this repository's `glyph.toml` is its machine-readable form.

## License

[MIT](LICENSE)
