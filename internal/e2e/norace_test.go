//go:build unix && !race

package e2e

// raceEnabled is true when the test binary has the race detector.
const raceEnabled = false
