//go:build race

package jsonata

// raceEnabled shortens the slowest tests under the race detector, which
// makes the reference in goja about ten times slower.
const raceEnabled = true
