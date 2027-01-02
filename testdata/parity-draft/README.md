# Draft cases for date and time arithmetic

A draft, on a branch that is not meant to be merged. `datetime-calc.json` holds cases for the stage that adds `INTERVAL`,
`+` and `-` of dates and times, `extract(… from …)`, the clock (`now()`, `current_date` and the like), `AT TIME ZONE`
and `age`. quern stops at every one of them today with `unsupported-syntax`, so the file is outside `testdata/parity/`,
where the test would read it.

A case has the keys of a case of `testdata/parity/` (`name`, `input`, `sql`, `zone`, `expect`, `error`, `duckdb`), as
the doc comment of package `test/parity` describes them, and these more:

| Key | What it is |
|---|---|
| `group` | The part of the stage that the case belongs to |
| `note` | What the case is about, and what is still to be decided |
| `measured` | `duckdb` is what DuckDB 2.0.1 gave on 2027-01-02, with the options of `test/oracle`, in the time zone `zone`: the rows, or the first line of its error |
| `now` | The instant that the query takes for the clock. The harness has no such key yet: it would give the instant to quern, and run the SQL of `duckdb`, which has that instant as a literal, on DuckDB |
| `error_in_duckdb` | DuckDB refuses the query and quern is to answer, so the case needs `returns` before it goes in |

`expect` and `error` are what the case is to say once the stage is in. An `error` is the kind that the draft proposes
for quern, and not one that was run.

To move a case into `testdata/parity/datetime.json`, drop `group`, `note`, `measured` and `error_in_duckdb`. Six of
the cases have the name of a case that is there today as `unsupported`: `extract`, `difference-of-dates`,
`difference-of-times`, `add-an-interval`, `older-than-an-interval`, `now`, and they replace it.

The inputs are made up. The base is the commit 69172b4 of `main`.
