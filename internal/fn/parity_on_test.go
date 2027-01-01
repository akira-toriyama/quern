//go:build parity

package fn

// everyZone: with the build tag parity, which scripts/parity.sh passes, the tests
// that go around the changes of the clocks take every time zone and every change
// (scans).
const everyZone = true
