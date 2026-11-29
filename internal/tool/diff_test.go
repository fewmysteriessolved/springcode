package tool

import (
	"strings"
	"testing"
)

func TestUnifiedDiffHunks(t *testing.T) {
	var a, b []string
	for i := 1; i <= 30; i++ {
		a = append(a, "l"+string(rune('a'+i%26))+string(rune('0'+i/10))+string(rune('0'+i%10)))
	}
	b = append(b, a...)
	b[1] = "CHANGED"
	b = append(b[:25], b[26:]...) // delete line 26
	d, add, del := unifiedDiff("f", strings.Join(a, "\n")+"\n", strings.Join(b, "\n")+"\n")
	if add != 1 || del != 2 || strings.Count(d, "@@ -") != 2 {
		t.Fatalf("add=%d del=%d\n%s", add, del, d)
	}
	if !strings.Contains(d, "\n-"+a[1]) || !strings.Contains(d, "\n+CHANGED") || !strings.Contains(d, "@@ -1,5 +1,5 @@") {
		t.Fatalf("diff\n%s", d)
	}
}
