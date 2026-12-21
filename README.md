# quern

> Query JSON on standard input with SQL.

**Status: a skeleton.** The binary prints its help and its version. Running a
query is not implemented yet.

quern will take one SQL query as its argument and run it over the JSON it reads
from standard input, which the query names `stdin`:

```text
furrow ls --json | quern "select id, title from stdin where lane = 'ready'"
```

The design in short:

- The dialect follows DuckDB. A query that quern does not support is an error,
  never a wrong answer.
- quern only reads. It writes no file and opens no network connection.
- It is one binary with no runtime dependencies and no configuration.

A quern is a hand mill for grinding grain.

## Development

```sh
sh scripts/check.sh                      # build / vet / gofmt / test -race / lint / smoke
git config core.hooksPath scripts/hooks  # once per clone: commit-msg runs `glyph lint --stdin`
glyph lint --range origin/main..HEAD     # before pushing: the check CI runs
```

Commits follow the fleet
[commit convention](https://github.com/akira-toriyama/.github/blob/main/CONTRIBUTING.md);
this repository's `glyph.toml` is its machine-readable form.

## License

[MIT](LICENSE)
