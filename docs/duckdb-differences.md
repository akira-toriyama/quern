# Differences from DuckDB

Every place where quern gives a different result from DuckDB 2.0.1 for the same SQL. A difference that is not on
this page is a bug in quern. The user decided each one on the date in its entry, and the rule for adding one is
in [CLAUDE.md](../CLAUDE.md).

Each difference has one heading that starts with its id. The comparison tests read the ids from the headings.
An entry has one of three kinds. The further down this table, the more it costs a reader who knows SQL, and the
stronger the reason has to be:

| Kind | What quern does |
|---|---|
| add | Gives a meaning to something that DuckDB rejects or leaves undefined. No existing SQL changes its meaning. |
| stop | Makes an error of something that DuckDB accepts silently. It costs one more round trip, and never gives a wrong answer. |
| change | Returns a different result for the same SQL. |

## What is not listed

- Anything on stderr, and `--describe`. They do not change a result.
- The wording and the form of an error. Those of quern are in [design.md](design.md#errors).
- An `unsupported-syntax` error. It goes away as the range of SQL grows.
- The table name `stdin`. DuckDB is given the input under that name.

## The examples

Each DuckDB result below was measured on 2.0.1 on 2026-12-22. The input is this, unless an entry shows its own:

```json
[{"id":"a","lane":"ready","priority":1,"repos":["x","y"],"updated":"2026-12-16T17:10:00+09:00"},
 {"id":"b","lane":"done","repos":[],"updated":"2026-12-15T09:00:00+09:00"}]
```

With that in `input.json`, this runs an example on DuckDB. The header of
[`scripts/duckdb.sh`](../scripts/duckdb.sh) explains the options:

```sh
"$(sh scripts/duckdb.sh)" -no-init -json \
  -cmd "set autoinstall_known_extensions=false" \
  -cmd "create view stdin as select * from read_json('input.json', sample_size=-1)" \
  -c "select id from stdin"
```

## D-001 Empty input gives zero rows

- Kind: change
- Date: 2026-12-18
- Reason: a command that found nothing prints `[]`, which is a normal answer. DuckDB turns it into an error about
  a column that is spelled correctly.
- Example, with the input `[]`:

  ```sql
  select id, lane from stdin
  ```

  DuckDB: an error, `Referenced column "id" not found in FROM clause!`. It gives the empty input one column,
  `json`. quern: zero rows.

## D-002 A key that only the schema lists is a column of NULLs

- Kind: add
- Date: 2026-12-18
- Reason: a producer may leave out a key that has no value. When no row has the key, the query is still right, and
  the schema proves it. Without a schema quern stops with candidates, as DuckDB does.
- Example, with a schema that lists `due`:

  ```sql
  select id, due from stdin
  ```

  DuckDB: an error, `Referenced column "due" not found in FROM clause!`. quern: `due` is NULL in both rows.

## D-003 The type in the schema wins over the inferred type

- Kind: change
- Date: 2026-12-18
- Reason: the producer knows the type. Inference guesses it from the values that happen to be in this input.
- Example, with the input `[{"id":"a","code":"2026-12-16"}]` and a schema in which `code` is a string:

  ```sql
  select id from stdin where code < '2026-9-1'
  ```

  DuckDB: no row, because it infers a date. quern: the row `a`, because it compares strings. DuckDB gives the same
  row when `read_json` is told that `code` is a `VARCHAR`.

## D-004 A comparison with a value outside the schema's list is an error

- Kind: stop
- Date: 2026-12-18
- Reason: a misspelled value matches no row, and zero rows looks like an answer.
- Example, with a schema whose `enum` for `lane` is `ready` and `done`:

  ```sql
  select id from stdin where lane = 'redy'
  ```

  DuckDB: zero rows, exit 0. quern: the error `value-not-in-schema`, with the candidate `ready`.

## D-005 The list index `0` is an error

- Kind: stop
- Date: 2026-12-18
- Reason: lists start at 1 in DuckDB, and at 0 in JSON tools such as `jq`. In DuckDB the mistake
  silently gives NULL.
- Example:

  ```sql
  select id, repos[0] as first_repo from stdin
  ```

  DuckDB: `first_repo` is NULL in both rows. quern: the error `zero-index`. Only a `0` written in the query is an
  error, and only on a list. A column that mixes types has the type `JSON`, where `[0]` is the first element, as in
  DuckDB.

## D-006 A value inferred from a string is printed as the input wrote it

- Kind: change
- Date: 2026-12-18
- Reason: a value that the query did not touch should come out as it went in. DuckDB prints it in the form of the
  inferred type, and prints a time in the time zone of the machine.
- Example:

  ```sql
  select updated from stdin
  ```

  DuckDB on a machine in Tokyo: `2026-12-16 17:10:00+09` for the first row, and `2026-12-16 08:10:00+00` with
  `TZ=UTC`. quern: `2026-12-16T17:10:00+09:00`. The rule covers every such type: DuckDB also prints a UUID that
  the input wrote in capitals in lower case.

## D-007 Rows have a fixed order without `ORDER BY`

- Kind: add
- Date: 2026-12-18
- Reason: the same input and SQL should print the same output. DuckDB
  [guarantees no order](https://duckdb.org/docs/2.0/sql/dialect/order_preservation.html) for a join or for
  `GROUP BY`, so no order that it promises is changed.
- Example:

  ```sql
  select lane, count(*) as n from stdin group by lane
  ```

  DuckDB: `done`, then `ready`. quern: `ready`, then `done`, the order in which they first appear. Rows that are
  not grouped keep the order of the input.

## Not settled

The type of a column that is null in every row has no entry yet. DuckDB 2.0.1 gives it the type `"NULL"`. The
re-measurement (task `t-area`) settles whether quern differs.
