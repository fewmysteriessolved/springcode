package compact

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// Every tag the harness writes in string literals of these packages must be
// in HarnessTags, so instruction files cannot forge it.
func TestSourcesUseOnlyHarnessTags(t *testing.T) {
	re := regexp.MustCompile("[\"`]\\s*</?([a-z][a-z-]*)[ >\"`\\\\]")
	allowed := []string{"think", "template", "line", "content", "div", "span", "br", "p", "b", "i", "a", "pre", "code", "ul", "li", "img", "details"}
	for _, dir := range []string{"../agent", "../session", "../compact"} {
		files, _ := filepath.Glob(filepath.Join(dir, "*.go"))
		for _, f := range files {
			if strings.HasSuffix(f, "_test.go") {
				continue
			}
			b, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			for _, m := range re.FindAllStringSubmatch(string(b), -1) {
				if !slices.Contains(HarnessTags, m[1]) && !slices.Contains(allowed, m[1]) {
					t.Errorf("%s: tag <%s> is not in HarnessTags", f, m[1])
				}
			}
		}
	}
}
