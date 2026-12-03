package compact

import (
	"regexp"
	"slices"
	"testing"
)

func TestCheckpointTagsAreHarnessTags(t *testing.T) {
	for _, tag := range regexp.MustCompile(`</?([a-z-]+)>`).FindAllStringSubmatch(Checkpoint("x"), -1) {
		if !slices.Contains(HarnessTags, tag[1]) {
			t.Errorf("checkpoint writes <%s>, not in HarnessTags", tag[1])
		}
	}
	if got := CheckpointSummary(Checkpoint("sum")); got != "sum" {
		t.Fatalf("round trip: %q", got)
	}
	if Checkpoint("s") != "<conversation-checkpoint>\n<summary>\ns\n</summary>\n</conversation-checkpoint>" {
		t.Fatal("checkpoint text changed")
	}
}

func TestTagPatternAndEscapeTags(t *testing.T) {
	re := regexp.MustCompile(TagPattern(HarnessTags))
	for _, s := range []string{"<rules>", "</Rules>", "< SUMMARY >", "<system-reminder>"} {
		if !re.MatchString(s) {
			t.Errorf("%q not matched", s)
		}
	}
	if re.MatchString("<summaryx>") || re.MatchString("<div>") {
		t.Error("over-matched")
	}
	if got := escapeTags("<Summary> <rules>"); got != "&lt;Summary> <rules>" {
		t.Fatalf("escapeTags: %q", got)
	}
}
