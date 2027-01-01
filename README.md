# quern

> Query JSON on standard input with SQL. A quern is a hand mill for grinding grain.

```console
$ cat tasks.json
[{"id":"t-1","title":"Fix the login page","lane":"ready","tags":["web"],"due":"2026-12-20"},
 {"id":"t-2","title":"Rotate the API key","lane":"done","tags":["api","ops"],"due":"2026-12-18"},
 {"id":"t-3","title":"Write the changelog","lane":"ready","tags":[],"due":null}]
$ quern "select id, title, due from stdin where lane = 'ready' order by due" < tasks.json
rows: 2 (read 3)
id	title	due
t-1	Fix the login page	2026-12-20
t-3	Write the changelog	\N
```

The result goes to stdout, and the line with the number of rows to stderr. NULL is `\N`.

```sh
quern "select id from stdin where 'web' = any(tags)" < tasks.json       # the rows whose array has a value
quern --json "select id, tags[1] as first_tag from stdin" < tasks.json  # JSON, for the next command
gh api repos/cli/cli/actions/runs | quern "select id, name from stdin.workflow_runs limit 5"  # rows inside an object
quern --describe < tasks.json                                           # each column, its type and its values
```

`quern --describe` lists every column and every place inside one before a query is written: its type, how many values
are missing, null or empty, the values that are there, and a note where the type alone would mislead.

## What quern stands for

The goal: Claude Code writes the SQL that it already knows, and uses what comes back as it is, which is the answer or an
error that says what to do next.

**quern only reads.** It reads standard input. It writes no file, opens no network connection, and has no configuration
file and no dependency, so it can be allowed to run without a prompt.

It keeps three rules. Where two of them conflict, the first one wins:

1. **It does not give a wrong answer silently.** Broken input and SQL that it cannot run are errors. A query that is easy
   to get wrong is an error, or gets a line on stderr, or has an entry in [the limits](docs/limits.md).
2. **SQL that it can run gives the result of DuckDB.** Every exception is on a list, with its reason. SQL that it cannot
   run yet stops with the error `unsupported-syntax`.
3. **An error says what to type next**, after what quern cannot do and what happened in this run.

[docs/design.md](docs/design.md) has the decisions behind these rules. Before v1.0.0, what a query does can change.

## How close is it to DuckDB?

SQL that quern can run gives the result of DuckDB 2.0.1, and CI runs the same SQL on both to compare them. Three things
are not the same:

1. **Some results differ on purpose.** [The list of differences](docs/duckdb-differences.md) has all of them, more than
   50, each with its reason and an example, and its table says in one line why each one differs, such as a defect of
   DuckDB. Some return another result, some run SQL that DuckDB rejects, and some make an error of a mistake that DuckDB
   runs. These are the ones to know first:
   - `[]` is an input without rows. DuckDB stops, because it finds no column.
   - `22-12-2026` is a text. quern reads only dates that begin with a year of four digits, and `strptime` reads the
     others. DuckDB guesses the format.
   - In a column that holds both `"10"` and `10`, `port = '10'` finds both. DuckDB finds only the number.
   - A value that the query does not change is printed as the input wrote it: `12.50` stays `12.50`.
   - `tags[0]` and `lane in 'ready'` are errors. DuckDB returns NULL for the first, and for the second it looks for the
     lane inside the text `ready`.
2. **quern cannot run all of the SQL yet.** It filters, sorts, counts, groups, opens lists with `unnest`, reads the
   result of another query (`from (select …)`, `with`), runs a query over the lists of each row
   (`exists (select … from unnest(tags) …)`) and prints. It does not join two tables.
   `quern --help` lists what it can run. All other SQL of DuckDB stops with `unsupported-syntax` and never gives another
   result.
3. **quern is not a database.** It reads one input into memory, opens no files and has no tables of its own.
   [The page on the limits](docs/limits.md) says what to do instead.

[docs/examples.md](docs/examples.md) shows the queries that are easy to get wrong, each with its input and its output.

## When quern fits

- Use quern to pick, filter, sort and count values in JSON whose keys you know, such as the output of `gh --json`.
  `quern --describe` shows the keys of JSON that you do not know yet.
- Use `jq` to search JSON whose shape you do not know, to change one part of a document, or to build nested JSON.
- Use DuckDB for SQL that quern cannot run, for files, and for inputs that do not fit into memory.

## Install

```sh
brew install akira-toriyama/tap/quern                          # Homebrew: the latest release
go install github.com/akira-toriyama/quern/cmd/quern@latest    # Go 1.27 or newer
nix run github:akira-toriyama/quern -- --version               # Nix, without installing it
```

- Homebrew needs a published [release](https://github.com/akira-toriyama/quern/releases).
  The other two build from source. `quern --version` then prints the module version for `go install`, and `dev` with the
  commit for Nix.
- Each release has archives for Linux and macOS (amd64 and arm64) and
  `checksums.txt`. To check that an archive was built by a workflow of this
  repository, run `gh attestation verify <archive> --repo akira-toriyama/quern`.

## The contract is `quern --help`

It lists the SQL and the functions that the build you have can run, the flags, the lines on stderr, the form of an error
and the exit codes. This page describes the `main` branch. Where the two differ, follow the help.

## Development

```sh
sh scripts/check.sh                      # build / vet / gofmt / test -race / lint / smoke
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
