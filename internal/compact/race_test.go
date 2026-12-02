//go:build race

package compact

// slowdown scales the time limits of the property tests: the race detector
// makes everything several times slower.
const slowdown = 20
