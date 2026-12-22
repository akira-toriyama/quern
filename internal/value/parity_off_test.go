//go:build !parity

package value

// withDuckDB: the plain `go test ./...` runs where there is no DuckDB, so the
// tests hold quern to the expectations and do not measure them again.
const withDuckDB = false
