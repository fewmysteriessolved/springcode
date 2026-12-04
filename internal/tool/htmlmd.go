package tool

import (
	"context"
	"regexp"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// skipped elements: neither their text nor their children are shown.
func skippedElem(n *html.Node) bool {
	switch n.DataAtom {
	case atom.Script, atom.Style, atom.Noscript, atom.Iframe, atom.Object, atom.Embed, atom.Head, atom.Template:
		return true
	}
	return false
}

func isBlockElem(n *html.Node) bool {
	if n.Type != html.ElementNode {
		return false
	}
	switch n.DataAtom {
	case atom.H1, atom.H2, atom.H3, atom.H4, atom.H5, atom.H6, atom.P, atom.Div, atom.Section,
		atom.Article, atom.Main, atom.Header, atom.Footer, atom.Nav, atom.Aside, atom.Form,
		atom.Figure, atom.Figcaption, atom.Address, atom.Details, atom.Summary, atom.Fieldset,
		atom.Ul, atom.Ol, atom.Li, atom.Pre, atom.Blockquote, atom.Table, atom.Hr,
		atom.Dl, atom.Dt, atom.Dd, atom.Body, atom.Html, atom.Tr:
		return true
	}
	return false
}

// htmlParseDepth is how many elements may be open at once before the rest of
// the page is dropped: the parser's cost grows with the square of the depth,
// and golang.org/x/net/html (v0.38 and later) rejects a page whose stack of
// open elements passes 512, html and body included.
const htmlParseDepth = 400

var (
	voidElems = map[string]bool{"area": true, "base": true, "br": true, "col": true, "embed": true, "hr": true,
		"img": true, "input": true, "link": true, "meta": true, "param": true, "source": true, "track": true, "wbr": true}
	// closed by the parser itself, so a page may leave them open.
	impliedElems = map[string]bool{"p": true, "li": true, "dt": true, "dd": true, "option": true,
		"tr": true, "td": true, "th": true, "tbody": true, "thead": true, "tfoot": true}
)

// htmlMaxTags is how many start tags a page may have before the rest is
// dropped, whatever the nesting: a bound for parser quirks the open-element
// stack misses.
const htmlMaxTags = 20000

// guardDepth cuts src where more than limit elements are open, or
// after htmlMaxTags start tags, and ends it with a note. It keeps the names of
// the open elements: an end tag closes down to the nearest open element of its
// name, and one that matches none is ignored, as the parser does.
func guardDepth(src string, limit int) string {
	z := html.NewTokenizer(strings.NewReader(src))
	var open []string
	tags, off := 0, 0
	cut := func() string { return src[:off] + "<p>" + strings.TrimSpace(htmlTruncated) + "</p>" }
	for {
		tt := z.Next()
		if tt == html.ErrorToken {
			return src
		}
		raw := len(z.Raw())
		switch tt {
		case html.StartTagToken, html.SelfClosingTagToken:
			if tags++; tags > htmlMaxTags {
				return cut()
			}
			name, _ := z.TagName()
			if n := string(name); !voidElems[n] && !impliedElems[n] {
				if open = append(open, n); len(open) > limit {
					return cut()
				}
			}
		case html.EndTagToken:
			name, _ := z.TagName()
			for i := len(open) - 1; i >= 0; i-- {
				if open[i] == string(name) {
					open = open[:i]
					break
				}
			}
		}
		off += raw
	}
}

func parseHTML(src string) *html.Node {
	// Elements the parser opens on its own (tbody, li) are not counted by
	// guardDepth, so a page can still pass the parser's stack limit: try again
	// with a lower limit.
	for limit := htmlParseDepth; limit >= 4; limit /= 2 {
		if doc, err := html.Parse(strings.NewReader(guardDepth(src, limit))); err == nil {
			return doc
		}
	}
	return &html.Node{Type: html.DocumentNode}
}

var (
	spaceRun = regexp.MustCompile(`[ \t\r\n\f]+`)
	blankRun = regexp.MustCompile(`\n{3,}`)
)

// HTMLToMarkdown turns an HTML page into markdown: headings, paragraphs,
// lists, links, emphasis, code, blockquotes and tables. Scripts, styles and
// the like are dropped.
func HTMLToMarkdown(src string) string { return HTMLToMarkdownCtx(context.Background(), src) }

// Limits against hostile pages: elements nested deeper than htmlMaxDepth are
// shown as plain text, and conversion stops once htmlMaxOutput bytes are
// made, with a note.
const (
	htmlMaxDepth  = 100
	htmlMaxOutput = 4 * maxBytes
	htmlTruncated = "\n[content truncated]"
)

// HTMLToMarkdownCtx is HTMLToMarkdown that stops when ctx is done (the
// result is then partial; the caller checks ctx).
func HTMLToMarkdownCtx(ctx context.Context, src string) string {
	c := &mdConv{ctx: ctx}
	out := strings.Join(c.blocks(parseHTML(src)), "\n\n")
	out = strings.TrimSpace(blankRun.ReplaceAllString(out, "\n\n"))
	if c.stop && ctx.Err() == nil && len(out) <= htmlMaxOutput {
		return out + htmlTruncated // stopped early: the rest was not converted
	}
	return limitOutput(out)
}

func limitOutput(out string) string {
	if len(out) <= htmlMaxOutput {
		return out
	}
	return strings.ToValidUTF8(out[:htmlMaxOutput], "") + htmlTruncated
}

type mdConv struct {
	ctx   context.Context
	depth int
	size  int
	stop  bool
}

// halt reports whether conversion must stop: cancelled or enough output.
func (c *mdConv) halt() bool {
	if !c.stop && (c.ctx.Err() != nil || c.size > htmlMaxOutput) {
		c.stop = true
	}
	return c.stop
}

func (c *mdConv) add(parts []string, s ...string) []string {
	for _, x := range s {
		c.size += len(x)
	}
	return append(parts, s...)
}

// flat is n shown as plain text, for what is nested too deep.
func flat(n *html.Node) string { return cleanPara(rawText(n)) }

const brMark = "\x01"

// blocks renders the children of n as a list of block texts.
func (c *mdConv) blocks(n *html.Node) []string {
	if c.halt() {
		return nil
	}
	if c.depth >= htmlMaxDepth {
		if t := flat(n); t != "" {
			return []string{t}
		}
		return nil
	}
	c.depth++
	defer func() { c.depth-- }()
	var parts []string
	var para strings.Builder
	flush := func() {
		if s := cleanPara(para.String()); s != "" {
			parts = c.add(parts, s)
		}
		para.Reset()
	}
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		if ch.Type == html.ElementNode && !skippedElem(ch) && isBlockElem(ch) {
			flush()
			parts = c.add(parts, c.block(ch)...)
			continue
		}
		if c.halt() {
			break
		}
		para.WriteString(c.inline(ch))
	}
	flush()
	return parts
}

func cleanPara(s string) string {
	s = spaceRun.ReplaceAllString(s, " ")
	s = strings.ReplaceAll(s, " "+brMark, brMark)
	s = strings.ReplaceAll(s, brMark+" ", brMark)
	s = strings.Trim(s, " "+brMark)
	return strings.ReplaceAll(s, brMark, "  \n")
}

// block renders one block element.
func (c *mdConv) block(n *html.Node) []string {
	switch n.DataAtom {
	case atom.H1, atom.H2, atom.H3, atom.H4, atom.H5, atom.H6:
		level := int(n.Data[1] - '0')
		if t := strings.ReplaceAll(cleanPara(c.inlineKids(n)), "  \n", " "); t != "" {
			return []string{strings.Repeat("#", level) + " " + t}
		}
		return nil
	case atom.Hr:
		return []string{"---"}
	case atom.Pre:
		return []string{fence(n)}
	case atom.Blockquote:
		inner := strings.Join(c.blocks(n), "\n\n")
		if inner == "" {
			return nil
		}
		lines := strings.Split(inner, "\n")
		for i, l := range lines {
			lines[i] = strings.TrimRight("> "+l, " ")
		}
		return []string{strings.Join(lines, "\n")}
	case atom.Ul, atom.Ol:
		if s := c.list(n); s != "" {
			return []string{s}
		}
		return nil
	case atom.Table:
		if s := c.table(n); s != "" {
			return []string{s}
		}
		return nil
	}
	return c.blocks(n)
}

func (c *mdConv) list(n *html.Node) string {
	var items []string
	num := 1
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		if ch.DataAtom != atom.Li {
			continue
		}
		marker := "- "
		if n.DataAtom == atom.Ol {
			marker = itoa(num) + ". "
			num++
		}
		body := strings.Join(c.blocks(ch), "\n")
		pad := strings.Repeat(" ", len(marker))
		lines := strings.Split(body, "\n")
		for i := 1; i < len(lines); i++ {
			if lines[i] != "" {
				lines[i] = pad + lines[i]
			}
		}
		items = append(items, strings.TrimRight(marker+strings.Join(lines, "\n"), " "))
	}
	return strings.Join(items, "\n")
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for ; n > 0; n /= 10 {
		b = append([]byte{byte('0' + n%10)}, b...)
	}
	return string(b)
}

func (c *mdConv) table(n *html.Node) string {
	var rows [][]string
	var walk func(*html.Node)
	walk = func(p *html.Node) {
		for ch := p.FirstChild; ch != nil; ch = ch.NextSibling {
			switch ch.DataAtom {
			case atom.Tr:
				var cells []string
				for cell := ch.FirstChild; cell != nil; cell = cell.NextSibling {
					if cell.DataAtom == atom.Td || cell.DataAtom == atom.Th {
						t := strings.ReplaceAll(cleanPara(c.inlineKids(cell)), "  \n", " ")
						t = strings.ReplaceAll(strings.ReplaceAll(t, "\n", " "), "|", `\|`)
						cells = append(cells, t)
					}
				}
				if len(cells) > 0 {
					rows = append(rows, cells)
				}
			case atom.Thead, atom.Tbody, atom.Tfoot:
				walk(ch)
			}
		}
	}
	walk(n)
	if len(rows) == 0 {
		return ""
	}
	width := 0
	for _, r := range rows {
		width = max(width, len(r))
	}
	line := func(r []string) string {
		for len(r) < width {
			r = append(r, "")
		}
		return "| " + strings.Join(r, " | ") + " |"
	}
	sep := make([]string, width)
	for i := range sep {
		sep[i] = "---"
	}
	out := []string{line(rows[0]), line(sep)}
	for _, r := range rows[1:] {
		out = append(out, line(r))
	}
	return strings.Join(out, "\n")
}

func fence(n *html.Node) string {
	lang := ""
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		if ch.DataAtom == atom.Code {
			for _, a := range ch.Attr {
				if a.Key == "class" {
					for _, cl := range strings.Fields(a.Val) {
						if l, ok := strings.CutPrefix(cl, "language-"); ok {
							lang = l
						}
					}
				}
			}
		}
	}
	text := rawText(n)
	text = strings.TrimPrefix(text, "\n")
	text = strings.TrimRight(text, "\n")
	ticks := "```"
	for strings.Contains(text, ticks) {
		ticks += "`"
	}
	return ticks + lang + "\n" + text + "\n" + ticks
}

// rawText is the text under n as it is, skipped elements left out.
func rawText(n *html.Node) string {
	var sb strings.Builder
	var walk func(*html.Node)
	walk = func(p *html.Node) {
		if p.Type == html.TextNode {
			sb.WriteString(p.Data)
			return
		}
		if p.Type == html.ElementNode && skippedElem(p) {
			return
		}
		if p.DataAtom == atom.Br {
			sb.WriteString("\n")
		}
		for ch := p.FirstChild; ch != nil; ch = ch.NextSibling {
			walk(ch)
		}
	}
	walk(n)
	return sb.String()
}

func (c *mdConv) inlineKids(n *html.Node) string {
	if c.halt() {
		return ""
	}
	if c.depth >= htmlMaxDepth {
		return rawText(n)
	}
	c.depth++
	defer func() { c.depth-- }()
	var sb strings.Builder
	for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
		sb.WriteString(c.inline(ch))
		if sb.Len() > htmlMaxOutput {
			break
		}
	}
	return sb.String()
}

// wrapInline puts mark around the text inside s, keeping the spaces outside.
func wrapInline(s, mark string) string {
	t := strings.Trim(s, " ")
	if t == "" {
		return s
	}
	lead := s[:len(s)-len(strings.TrimLeft(s, " "))]
	trail := s[len(strings.TrimRight(s, " ")):]
	return lead + mark + t + mark + trail
}

func (c *mdConv) inline(n *html.Node) string {
	switch n.Type {
	case html.TextNode:
		return n.Data
	case html.ElementNode:
	default:
		return "" // comments, doctype
	}
	if skippedElem(n) {
		return ""
	}
	switch n.DataAtom {
	case atom.Br:
		return brMark
	case atom.A:
		inner := c.inlineKids(n)
		href := attr(n, "href")
		if href == "" || strings.HasPrefix(strings.ToLower(href), "javascript:") || strings.TrimSpace(inner) == "" {
			return inner
		}
		t := strings.Trim(inner, " ")
		lead := inner[:len(inner)-len(strings.TrimLeft(inner, " "))]
		trail := inner[len(strings.TrimRight(inner, " ")):]
		return lead + "[" + t + "](" + href + ")" + trail
	case atom.Strong, atom.B:
		return wrapInline(c.inlineKids(n), "**")
	case atom.Em, atom.I:
		return wrapInline(c.inlineKids(n), "*")
	case atom.Code, atom.Kbd, atom.Samp, atom.Tt:
		t := spaceRun.ReplaceAllString(rawText(n), " ")
		if strings.TrimSpace(t) == "" {
			return ""
		}
		return "`" + strings.TrimSpace(t) + "`"
	case atom.Img:
		if src := attr(n, "src"); src != "" {
			return "![" + attr(n, "alt") + "](" + src + ")"
		}
		return ""
	}
	if isBlockElem(n) {
		// A block inside an inline element: its text, on its own lines.
		return " " + strings.ReplaceAll(strings.Join(c.block(n), " "), "\n", " ") + " "
	}
	return c.inlineKids(n)
}

func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return strings.TrimSpace(a.Val)
		}
	}
	return ""
}

// HTMLToText extracts the text of an HTML page, the elements HTMLToMarkdown
// drops left out, one line per block.
func HTMLToText(src string) string { return HTMLToTextCtx(context.Background(), src) }

// HTMLToTextCtx is HTMLToText that stops when ctx is done.
func HTMLToTextCtx(ctx context.Context, src string) string {
	var sb strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if sb.Len() > htmlMaxOutput || ctx.Err() != nil {
			return
		}
		switch {
		case n.Type == html.TextNode:
			sb.WriteString(n.Data)
			return
		case n.Type == html.ElementNode && skippedElem(n):
			return
		case n.DataAtom == atom.Br:
			sb.WriteString("\n")
		}
		block := isBlockElem(n)
		if block {
			sb.WriteString("\n")
		}
		for ch := n.FirstChild; ch != nil; ch = ch.NextSibling {
			walk(ch)
		}
		if block {
			sb.WriteString("\n")
		}
	}
	walk(parseHTML(src))
	lines := strings.Split(sb.String(), "\n")
	for i, l := range lines {
		lines[i] = strings.TrimSpace(spaceRun.ReplaceAllString(l, " "))
	}
	return limitOutput(strings.TrimSpace(blankRun.ReplaceAllString(strings.Join(lines, "\n"), "\n\n")))
}
