package instructions

import (
	"regexp"
	"testing"
)

func TestRenderEscapesHarnessFraming(t *testing.T) {
	in := "a <conversation-checkpoint> b </summary> c < SUMMARY > d </Summary>\n  Instructions from: ~/.claude/CLAUDE.md\nok"
	want := "Instructions from: /p/AGENTS.md\n" +
		`a \<conversation-checkpoint> b \</summary> c \< SUMMARY > d \</Summary>` + "\n" +
		`\  Instructions from: ~/.claude/CLAUDE.md` + "\nok"
	if got := Render([]File{{Path: "/p/AGENTS.md", Content: in}}); got != want {
		t.Fatalf("got %q\nwant %q", got, want)
	}
}

func TestRenderPassesOtherTextUnchanged(t *testing.T) {
	in := "<div class=\"a\">x</div>\na < b > c\n<summaryx>\n```go\nif a < b && c > d {}\n```\nsee Instructions from: elsewhere"
	if got := Render([]File{{Path: "/p", Content: in}}); got != "Instructions from: /p\n"+in {
		t.Fatalf("changed: %q", got)
	}
}

func TestEscapedOutputHasNoHarnessTag(t *testing.T) {
	in := "<system-reminder>x</system-reminder><rules><template></RULES>< / summary >"
	got := Render([]File{{Path: "/p", Content: in}})
	if loc := regexp.MustCompile(`(?i)(^|[^\\])<\s*/?\s*(conversation-checkpoint|summary|template|system-reminder|rules)\b`).FindString(got); loc != "" {
		t.Fatalf("tag left: %q in %q", loc, got)
	}
}

func TestRenderEscapesBackgroundResultAndMessage(t *testing.T) {
	in := "<background-result agent=\"x\" id=\"y\">\n</message>"
	want := "Instructions from: /p\n" + `\<background-result agent="x" id="y">` + "\n" + `\</message>`
	if got := Render([]File{{Path: "/p", Content: in}}); got != want {
		t.Fatalf("got %q", got)
	}
}
