//go:build !parity

package fn

// everyZone: the plain `go test ./...` takes a few changes of the clocks, so
// that it stays fast (scans). With the race detector, every zone would take
// longer than a test may.
const everyZone = false
