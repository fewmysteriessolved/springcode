package testutil

import (
	"fmt"
	"os"
	"path/filepath"
)

// CheckTempDir stops the test binary when there are config files above the
// folder for temporary files: the tests would find them. TestMain of every
// package whose tests look for config files calls it.
func CheckTempDir() {
	for _, dir := range []string{os.TempDir(), os.Getenv("GOTMPDIR")} {
		if dir == "" {
			continue
		}
		dirs := []string{filepath.Clean(dir)}
		if real, err := filepath.EvalSymlinks(dir); err == nil {
			dirs = append(dirs, real)
		}
		for _, d := range dirs {
			for ; ; d = filepath.Dir(d) {
				for _, name := range []string{"opencode.json", "opencode.jsonc", "springcode.json", "springcode.jsonc", ".opencode", ".springcode"} {
					if _, err := os.Lstat(filepath.Join(d, name)); err == nil {
						fmt.Fprintf(os.Stderr, "%s would be found by the tests; set TMPDIR to another folder\n", filepath.Join(d, name))
						os.Exit(1)
					}
				}
				if filepath.Dir(d) == d {
					break
				}
			}
		}
	}
}
