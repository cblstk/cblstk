package markup

import (
	"errors"
	"fmt"
	"net/url"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// testSite shows the images of images.example.
var testSite = Site{
	Base: &url.URL{Scheme: "https", Host: "site.example", Path: "/"},
	Image: func(u *url.URL) (string, bool) {
		return "/image?path=" + u.Path, u.Scheme == "https" && u.Host == "images.example"
	},
}

var names = map[Kind]string{
	Break: "br", Rule: "hr", Heading: "h", Paragraph: "p", Block: "div", Center: "center", List: "ul", Numbered: "ol", Item: "li",
	Quote: "quote", Preformatted: "pre", Code: "code", Strong: "b", Emphasis: "i", Underline: "u", Strike: "s", Superscript: "sup",
	Subscript: "sub", Details: "details", Summary: "summary", Table: "table", TableHead: "thead", TableBody: "tbody", Row: "tr",
	HeadCell: "th", Cell: "td",
}

// outline writes nodes on one line, such as p(one |b(two)). The line breaks
// between blocks are left out.
func outline(nodes []Node) string {
	var parts []string
	for _, n := range nodes {
		switch n.Kind {
		case Text:
			if text := strings.Trim(n.Text, "\n"); text != "" {
				parts = append(parts, text)
			}
		case Image:
			parts = append(parts, fmt.Sprintf("img[%s %q %d]", n.URL, n.Text, n.Width))
		case Link:
			parts = append(parts, fmt.Sprintf("a[%s](%s)", n.URL, outline(n.Children)))
		case Heading:
			parts = append(parts, fmt.Sprintf("h%d(%s)", n.Level, outline(n.Children)))
		default:
			parts = append(parts, names[n.Kind]+"("+outline(n.Children)+")")
		}
	}
	return strings.Join(parts, "|")
}

func TestParse(t *testing.T) {
	tests := []struct {
		name, give, want string
	}{
		{"nothing", "", ""},
		{"text", "one *two* **three** `four` ~~five~~", "p(one |i(two)| |b(three)| |code(four)| |s(five))"},
		{"headings start below the page's", "# one\n## two\n### three\n#### four\n###### six", "h3(one)|h4(two)|h5(three)|h6(four)|h6(six)"},
		{"lists", "- one\n- two\n\n1. three", "ul(li(one)|li(two))|ol(li(three))"},
		{"tasks", "- [x] one\n- [ ] two", "ul(li([x]| one)|li([ ]| two))"},
		{"a quote, a rule and a break", "> one\n\n---\n\ntwo<br>three", "quote(p(one))|hr()|p(two|br()|three)"},
		{"code keeps its lines", "```java\na < b\n  c\n```", "pre(code(a < b\n  c))"},
		{"a table", "|a|b|\n|-|-|\n|c|d|", "table(thead(tr(th(a)|th(b)))|tbody(tr(td(c)|td(d))))"},
		{"HTML", `<div>one <b>two</b> <em>three</em> <u>four</u> <sup>5</sup> <sub>6</sub> <del>7</del></div>`,
			"div(one |b(two)| |i(three)| |u(four)| |sup(5)| |sub(6)| |s(7))"},
		{"a spoiler", "<details><summary>more</summary>\n\n**one**\n\n</details>", "details(summary(more)|p(b(one)))"},
		{"centred", `<center>one</center><p align="center">two</p><h2 align="center">three</h2><div style="text-align: center">four</div>`,
			"center(one)|center(p(two))|center(h4(three))|div(four)"},
		{"ends that are left out", "<ul><li>one<li>two</ul><table><tr><th>a<td>b<tr><td>c</table><p>three<p>four", "ul(li(one)|li(two))|table(tr(th(a)|td(b))|tr(td(c)))|p(three)|p(four)"},
		{"lists in lists", "<ul><li>one<ul><li>two</ul><li>three</ul>", "ul(li(one|ul(li(two)))|li(three))"},
		{"table parts without ends", "<table><thead><tr><th>a<tbody><tr><td>b</table>c", "table(thead(tr(th(a)))|tbody(tr(td(b))))|c"},
		{"a table in a cell", "<table><tr><td><table><tr><td>a</table>b<td>c</table>", "table(tr(td(table(tr(td(a)))|b)|td(c)))"},
		{"a block ends a paragraph", "<p>one<div>two</div>", "p(one)|div(two)"},
		{"but not the one around its table", "<div><p>a<b><table><tr><td><p>b</b>c</p></td></tr></table>", "div(p(a|b())|table(tr(td(p(b|c)))))"},
		{"ends that cross", "<div><b>one <i>two</b> three</i></div>", "div(b(one |i(two))| three)"},
		{"ends of nothing", "<div>one</b></p></li>two</div>", "div(one|two)"},
		{"a cell keeps what is around it open", "<table><tr><td>a</div></table></table>b", "table(tr(td(a)))|b"},
		{"what is no element is left out", "<font color=red>one</font> <minecraft>two</minecraft>", "p(one| |two)"},

		{"a link", "[one](https://a.example/b?c=d#e)", "p(a[https://a.example/b?c=d#e](one))"},
		{"a link without encryption", "[one](http://a.example/)", "p(a[http://a.example/](one))"},
		{"a bare link", "https://a.example/b", "p(a[https://a.example/b](https://a.example/b))"},
		{"a link on the site", "[one](/mod/two)", "p(a[https://site.example/mod/two](one))"},
		{"a link with no scheme", "[one](//a.example/two)", "p(a[https://a.example/two](one))"},
		{"a link into the page", "[one](#two)", "p(one)"},
		{"a link to nowhere", `<a>one</a>`, "p(one)"},

		{"an image", "![one](https://images.example/data/a.png)", `p(img[/image?path=/data/a.png "one" 0])`},
		{"an image with a width", `<img src="https://images.example/a.png" width="300">`, `img[/image?path=/a.png "" 300]`},
		{"widths that are none", `<img src="https://images.example/a.png" width="50%"><img src="https://images.example/a.png" width="-3"><img src="https://images.example/a.png" width="4097">`,
			`p(img[/image?path=/a.png "" 0]|img[/image?path=/a.png "" 0]|img[/image?path=/a.png "" 0])`},
		{"the narrowest image", `<img src="https://images.example/a.png" width="1">`, `img[/image?path=/a.png "" 1]`},
		{"the widest image", `<img src="https://images.example/a.png" width="4096px">`, `img[/image?path=/a.png "" 4096]`},
		{"an image that is a link", "[![one](https://images.example/a.png)](https://a.example/)", `p(a[https://a.example/](img[/image?path=/a.png "one" 0]))`},
		{"an image from elsewhere", "![one](https://b.example/a.png)", "p(a[https://b.example/a.png](one))"},
		{"one that says nothing", "![](https://b.example/a.png)", "p(a[https://b.example/a.png](Image on b.example))"},
		{"one from elsewhere that is a link", "[![one](https://b.example/a.png)](https://a.example/)", "p(a[https://a.example/](one))"},
		{"one that says nothing in a link", "[![](https://b.example/a.png)](https://a.example/)", "p(a[https://a.example/](Image on b.example))"},
		{"an image from nowhere", `<img alt="one">`, "one"},
		{"what is hidden", "<div>one<svg>two<svg>three</svg>four</svg>five<!-- six -->seven</div>", "div(one|five|seven)"},
		{"what is hidden and has other ends in it", "<div>one<svg>two</b><b>three<svg/>four</svg>five</div>", "div(one|five)"},
		{"drawings that end themselves", "<div>one<svg/>two<math/>three</div>", "div(one|two|three)"},
		{"what can't end itself", "<div>one<button/>two</button>three</div>", "div(one|three)"},
		{"a video", `<iframe src="https://video.example/embed/1" onload="alert(1)">no</iframe>`, "a[https://video.example/embed/1](Embedded from video.example)"},
		{"a video from nowhere", `<iframe srcdoc="<script>alert(1)</script>"></iframe>`, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := testSite.Parse(tt.give)
			if err != nil || outline(got) != tt.want {
				t.Errorf("Parse(%q) =\n%s, %v; want\n%s", tt.give, outline(got), err, tt.want)
			}
		})
	}
}

// hostile are ways to get a script into a page.
var hostile = []string{
	`<script>alert(1)</script>`, `<scr<script>ipt>alert(1)</script>`, `<style>*{display:none}</style>`,
	`<img src=x onerror=alert(1)>`, `<img src="javascript:alert(1)">`, `<img src="data:image/svg+xml;base64,PHN2Zz4=" alt="x">`,
	`<a href="javascript:alert(1)">x</a>`, `<a href="jAvAsCrIpT:alert(1)">x</a>`, "<a href=\"java\nscript:alert(1)\">x</a>",
	`<a href="&#106;avascript:alert(1)">x</a>`, `<a href=" javascript:alert(1)">x</a>`, `<a href="data:text/html,<script>alert(1)</script>">x</a>`,
	`[x](javascript:alert(1))`, `[x](vbscript:alert(1))`, `<javascript:alert(1)>`, `![x](javascript:alert(1))`, `[x](file:///etc/passwd)`,
	`<a href="https://user:secret@a.example/">x</a>`,
	`<svg onload=alert(1)><script>alert(1)</script></svg>`, `<math><mtext><table><mglyph><style><img src=x onerror=alert(1)>`,
	`<form action="https://a.example"><input name=password><button>Log in</button></form>`, `<textarea><img src=x onerror=alert(1)></textarea>`,
	`<noscript><p title="</noscript><img src=x onerror=alert(1)>">`, `<iframe src="javascript:alert(1)"></iframe>`,
	`<object data="https://a.example/x.swf"></object><embed src="https://a.example/x.swf">`, `<base href="https://a.example/">`,
	`<meta http-equiv="refresh" content="0;url=https://a.example/">`, `<template><script>alert(1)</script></template>`,
	`<!--><script>alert(1)</script>-->`, `<title><img src=x onerror=alert(1)></title>`, `<select><option>x</select>`,
}

// harmless reports what in nodes is not, if anything. A Node has no place
// for most of it, so what is left are the addresses.
func harmless(nodes []Node, depth int) error {
	if depth > 2*maxDepth+1 { // what is centred counts twice, and a link to a video has a label
		return errors.New("too deep")
	}
	for _, n := range nodes {
		switch {
		case n.Kind == Link:
			u, err := url.Parse(n.URL)
			if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Host == "" || u.User != nil {
				return fmt.Errorf("a link to %q", n.URL)
			}
		case n.Kind == Image:
			if !strings.HasPrefix(n.URL, "/image?path=") {
				return fmt.Errorf("an image at %q", n.URL)
			}
		case n.URL != "":
			return fmt.Errorf("a %s with the address %q", names[n.Kind], n.URL)
		case n.Kind != Text && names[n.Kind] == "":
			return fmt.Errorf("a node of kind %d", n.Kind)
		}
		if err := harmless(n.Children, depth+1); err != nil {
			return err
		}
	}
	return nil
}

func TestParseHostileText(t *testing.T) {
	for _, give := range hostile {
		got, err := testSite.Parse(give)
		if err != nil {
			t.Errorf("Parse(%q): %v", give, err)
		}
		if err := harmless(got, 0); err != nil {
			t.Errorf("Parse(%q) has %v", give, err)
		}
	}
	for _, hidden := range []string{"<script>one</script>", "<style>one</style>", "<svg><text>one</text></svg>", "<textarea>one</textarea>", "<title>one</title>",
		"<svg><svg>one</svg>one</svg>", "<svg/>", "<select><option>one</select>"} {
		if got, err := testSite.Parse(hidden + "\n\ntwo"); err != nil || strings.TrimPrefix(outline(got), "p()|") != "p(two)" {
			t.Errorf("Parse(%q) = %s, %v; want only two", hidden, outline(got), err)
		}
	}
}

func TestParseLimits(t *testing.T) {
	if _, err := testSite.Parse(strings.Repeat("a", MaxBytes)); err != nil {
		t.Errorf("the longest text: %v", err)
	}
	if _, err := testSite.Parse(strings.Repeat("a", MaxBytes+1)); !errors.Is(err, ErrTooBig) {
		t.Errorf("one byte more: %v, want ErrTooBig", err)
	}
	nested := func(n int) string { return strings.Repeat("<div>", n) + "x" }
	if _, err := testSite.Parse(nested(maxDepth)); err != nil {
		t.Errorf("nested as deep as it may be: %v", err)
	}
	for _, give := range []string{nested(maxDepth + 1), nested(5000), strings.Repeat("<b>", 5000), strings.Repeat("> ", 5000) + "x"} {
		if _, err := testSite.Parse(give); !errors.Is(err, ErrTooDeep) {
			t.Errorf("Parse(%.12q...): %v, want ErrTooDeep", give, err)
		}
	}
}

// TestParseTakesNoTime reads what is the hardest to read. The time may grow
// with the square of the length, which MaxBytes bounds, but no faster: then
// even these short texts would take forever.
func TestPageHasALimit(t *testing.T) {
	var p page
	for _, size := range []int{maxPage - 1, 1} {
		if n, err := p.Write(make([]byte, size)); err != nil || n != size {
			t.Fatalf("Write of %d bytes = %d, %v", size, n, err)
		}
	}
	if n, err := p.Write([]byte("a")); !errors.Is(err, ErrTooBig) || n != 0 || p.Len() != maxPage {
		t.Errorf("Write to a full page = %d, %v; want 0 and ErrTooBig", n, err)
	}
}

func TestParseTakesNoTime(t *testing.T) {
	for _, unit := range []string{"[", "*a ", "**a", "`", "<", "<a ", "[a](", "![", "> ", "- ", "|", "_a_", "\\", "&", "<b>", "<table>", "~~a", "\n#", "<p>", "<!--", "[a]: b\n", "a@b.c "} {
		t.Run(unit, func(t *testing.T) {
			t.Parallel()
			start := time.Now()
			nodes, err := testSite.Parse(strings.Repeat(unit, MaxBytes/16/len(unit)))
			if took := time.Since(start); took > 5*time.Second {
				t.Errorf("%q takes %v", unit, took)
			}
			if err != nil && !errors.Is(err, ErrTooDeep) {
				t.Errorf("%q: %v", unit, err)
			}
			if err := harmless(nodes, 0); err != nil {
				t.Errorf("%q has %v", unit, err)
			}
		})
	}
}

// TestParseTakesNoSpace: a small text can't become a big tree. HTML has
// formatting that was never closed opened again in every paragraph, and in
// Markdown one long address serves any number of links.
func TestParseTakesNoSpace(t *testing.T) {
	var unclosed strings.Builder
	for i := range 60 {
		fmt.Fprintf(&unclosed, "<b a%d>", i)
	}
	for name, give := range map[string]string{
		"formatting": "<div>" + unclosed.String() + "</div>" + strings.Repeat("<p>x", 6000),
		"addresses":  "[a]: http://a.example/" + strings.Repeat("a", 8000) + "\n\n" + strings.Repeat("[a]", 6000),
		"nodes":      strings.Repeat("<br>", 16000),
	} {
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		_, err := testSite.Parse(give)
		runtime.ReadMemStats(&after)
		if took := (after.TotalAlloc - before.TotalAlloc) >> 20; took > 48 { // the race detector takes some too
			t.Errorf("%s: %d bytes take %d MiB (%v)", name, len(give), took, err)
		}
	}
	const around = 2 // the paragraph they are in, and the line break after it
	if _, err := testSite.Parse(strings.Repeat("<br>", maxNodes-around)); err != nil {
		t.Errorf("as many nodes as there may be: %v", err)
	}
	if _, err := testSite.Parse(strings.Repeat("<br>", maxNodes-around+1)); !errors.Is(err, ErrTooBig) {
		t.Errorf("one more: %v, want ErrTooBig", err)
	}
}

func FuzzParse(f *testing.F) {
	for _, seed := range slices.Concat(hostile, []string{"# a\n\n|a|\n|-|\n|b|", "- [x] a\n  > b", "<details><summary>a</summary>b</details>"}) {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, document string) {
		nodes, err := testSite.Parse(document)
		if err != nil {
			return
		}
		if err := harmless(nodes, 0); err != nil {
			t.Errorf("%q has %v", document, err)
		}
	})
}
