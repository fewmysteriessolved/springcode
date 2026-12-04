package tool

import (
	"context"
	"strings"
	"testing"
	"time"
)

const mdPage = `<!doctype html><html><head><title>T</title><style>p{color:red}</style></head><body>
<!-- a comment -->
<h1>Title</h1>
<p>Hello <strong>bold</strong> and <em>it</em> with <a href="https://x.test/a">a link</a> &amp; <code>code()</code>.<br>Next line</p>
<ul><li>one</li><li>two<ul><li>nested</li></ul></li></ul>
<ol><li>first</li><li>second</li></ol>
<pre><code class="language-go">func main() {
	x := 1
}</code></pre>
<blockquote><p>quoted</p></blockquote>
<table><tr><th>A</th><th>B</th></tr><tr><td>1</td><td>2</td></tr></table>
<script>alert("SECRET")</script>
<noscript>NOSCRIPT</noscript><iframe src="x">IFRAME</iframe>
<p>caf&eacute; &lt;ok&gt;</p>
</body></html>`

func TestHTMLToMarkdownGolden(t *testing.T) {
	got := HTMLToMarkdown(mdPage)
	want := "# Title\n\n" +
		"Hello **bold** and *it* with [a link](https://x.test/a) & `code()`.  \nNext line\n\n" +
		"- one\n- two\n  - nested\n\n" +
		"1. first\n2. second\n\n" +
		"```go\nfunc main() {\n\tx := 1\n}\n```\n\n" +
		"> quoted\n\n" +
		"| A | B |\n| --- | --- |\n| 1 | 2 |\n\n" +
		"café <ok>"
	if got != want {
		t.Errorf("got:\n%q\nwant:\n%q", got, want)
	}
	for _, bad := range []string{"SECRET", "NOSCRIPT", "IFRAME", "comment", "color:red"} {
		if strings.Contains(got, bad) {
			t.Errorf("%q leaked into output", bad)
		}
	}
	if strings.Contains(got, "\n\n\n") {
		t.Error("blank lines not collapsed")
	}
}

func TestHTMLToText(t *testing.T) {
	got := HTMLToText(mdPage)
	for _, want := range []string{"Title", "Hello bold and it with a link & code().", "one", "café <ok>"} {
		if !strings.Contains(got, want) {
			t.Errorf("text lacks %q:\n%s", want, got)
		}
	}
	for _, bad := range []string{"SECRET", "NOSCRIPT", "IFRAME", "<h1>", "**", "color:red"} {
		if strings.Contains(got, bad) {
			t.Errorf("%q in text:\n%s", bad, got)
		}
	}
}

func TestHTMLHostileNesting(t *testing.T) {
	cases := map[string]string{
		"div":        strings.Repeat("<div>x", 50000),
		"blockquote": strings.Repeat("<blockquote>x", 3000),
		"list":       strings.Repeat("<ul><li>x", 3000),
		"inline":     strings.Repeat("<b>x", 20000),
	}
	for name, src := range cases {
		for _, f := range []string{"markdown", "text"} {
			start := time.Now()
			var out string
			if f == "markdown" {
				out = HTMLToMarkdown(src)
			} else {
				out = HTMLToText(src)
			}
			if d := time.Since(start); d > time.Second {
				t.Errorf("%s/%s took %v", name, f, d)
			}
			if len(out) > htmlMaxOutput+len(htmlTruncated) {
				t.Errorf("%s/%s output %d bytes", name, f, len(out))
			}
			if !strings.Contains(out, "x") {
				t.Errorf("%s/%s lost its text", name, f)
			}
		}
	}
}

func TestHTMLOutputCapNote(t *testing.T) {
	src := strings.Repeat("<p>"+strings.Repeat("word ", 40)+"</p>", 5000)
	out := HTMLToMarkdown(src)
	if len(out) > htmlMaxOutput+len(htmlTruncated) || !strings.HasSuffix(out, htmlTruncated) {
		t.Errorf("len %d, tail %q", len(out), out[len(out)-30:])
	}
}

func TestHTMLConversionStopsOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	out := HTMLToMarkdownCtx(ctx, strings.Repeat("<p>hello</p>", 1000))
	if len(out) > 100 {
		t.Errorf("converted %d bytes after cancel", len(out))
	}
}

func hostileMix() string {
	seed := uint32(12345)
	next := func(n int) int {
		seed = seed*1664525 + 1013904223
		return int(seed>>16) % n
	}
	pieces := []string{"<div>", "</p>", "</span>", "<div/>", "<a>", "<b>", "<font>", "<table>", "</div>", "<td>", "<i>", "</b>", "x", "<span/>", "<table><tr>"}
	var sb strings.Builder
	for sb.Len() < 300000 {
		sb.WriteString(pieces[next(len(pieces))])
	}
	return sb.String()
}

func TestHTMLParserBypasses(t *testing.T) {
	cases := map[string]string{
		"stray p close":    strings.Repeat("<div></p>", 20000),
		"stray span close": strings.Repeat("<div></span>", 20000),
		"self-closing div": strings.Repeat("<div/>", 20000),
		"pseudo-random":    hostileMix(),
	}
	for name, src := range cases {
		for _, f := range []string{"markdown", "text"} {
			start := time.Now()
			var out string
			if f == "markdown" {
				out = HTMLToMarkdown(src)
			} else {
				out = HTMLToText(src)
			}
			if d := time.Since(start); d > time.Second {
				t.Errorf("%s/%s took %v", name, f, d)
			}
			if len(out) > htmlMaxOutput+len(htmlTruncated) {
				t.Errorf("%s/%s output %d bytes", name, f, len(out))
			}
		}
	}
}

func TestHTMLNormalPageNotTruncated(t *testing.T) {
	var sb strings.Builder
	sb.WriteString("<table>")
	for i := 0; i < 500; i++ {
		sb.WriteString("<tr><td>cell<td>two")
	}
	sb.WriteString("</table><ul>")
	for i := 0; i < 1500; i++ {
		sb.WriteString("<li>item")
	}
	sb.WriteString("</ul>")
	for i := 0; i < 1500; i++ {
		sb.WriteString("<p>para")
	}
	if got := guardDepth(sb.String(), htmlParseDepth); got != sb.String() {
		t.Error("a normal page with unclosed p, li, td was cut")
	}
	if out := HTMLToMarkdown(sb.String()); strings.Contains(out, "truncated") {
		t.Error("normal page reported truncated")
	}
}
