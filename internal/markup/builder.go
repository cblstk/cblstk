package markup

import (
	"errors"
	"io"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// kinds are the elements that become a node and nothing more.
var kinds = map[atom.Atom]Kind{
	atom.P: Paragraph, atom.Div: Block, atom.Center: Center, atom.Ul: List, atom.Ol: Numbered, atom.Li: Item, atom.Blockquote: Quote,
	atom.Pre: Preformatted, atom.Code: Code, atom.Strong: Strong, atom.B: Strong, atom.Em: Emphasis, atom.I: Emphasis,
	atom.U: Underline, atom.Ins: Underline, atom.Del: Strike, atom.S: Strike, atom.Strike: Strike, atom.Sup: Superscript,
	atom.Sub: Subscript, atom.Details: Details, atom.Summary: Summary, atom.Table: Table, atom.Thead: TableHead,
	atom.Tbody: TableBody, atom.Tr: Row, atom.Th: HeadCell, atom.Td: Cell,
	atom.H1: Heading, atom.H2: Heading, atom.H3: Heading, atom.H4: Heading, atom.H5: Heading, atom.H6: Heading,
}

// levels are the headings'. The page around a document has the first two.
var levels = map[atom.Atom]int{atom.H1: 3, atom.H2: 4, atom.H3: 5, atom.H4: 6, atom.H5: 6, atom.H6: 6}

// hidden are the elements whose content is not for reading.
var hidden = []atom.Atom{
	atom.Script, atom.Style, atom.Template, atom.Title, atom.Noscript, atom.Noembed, atom.Noframes, atom.Object, atom.Textarea,
	atom.Select, atom.Button, atom.Xmp, atom.Iframe, atom.Svg, atom.Math,
}

// blocks end the paragraph they are in.
var blocks = []atom.Atom{
	atom.P, atom.Div, atom.Center, atom.Ul, atom.Ol, atom.Li, atom.Blockquote, atom.Pre, atom.Details, atom.Summary, atom.Table,
	atom.Hr, atom.H1, atom.H2, atom.H3, atom.H4, atom.H5, atom.H6,
}

// ends says which open elements one ends that begins, as HTML lets authors
// leave out the end of these, and which it does not look beyond.
var ends = map[atom.Atom]struct{ these, within []atom.Atom }{
	atom.Li:    {these: []atom.Atom{atom.Li}, within: []atom.Atom{atom.Ul, atom.Ol, atom.Table}},
	atom.Tr:    {these: []atom.Atom{atom.Tr}, within: []atom.Atom{atom.Table}},
	atom.Td:    {these: []atom.Atom{atom.Td, atom.Th}, within: []atom.Atom{atom.Tr, atom.Table}},
	atom.Th:    {these: []atom.Atom{atom.Td, atom.Th}, within: []atom.Atom{atom.Tr, atom.Table}},
	atom.Thead: {these: []atom.Atom{atom.Thead, atom.Tbody}, within: []atom.Atom{atom.Table}},
	atom.Tbody: {these: []atom.Atom{atom.Thead, atom.Tbody}, within: []atom.Atom{atom.Table}},
}

// cells are what the end of an element inside does not look beyond.
var cells = []atom.Atom{atom.Td, atom.Th}

// builder makes nodes of HTML as it comes. It makes one node for each
// element at most, and leaves the rules for broken HTML that would copy some.
type builder struct {
	site  Site
	open  []element // the document, and the elements that have not ended
	nodes int       // made so far
	err   error     // why there can be no more
	// skip is the hidden element that is being left out, and skipped how
	// many of that name are open.
	skip    atom.Atom
	skipped int
}

// element is one that has not ended. The document's own has no name.
type element struct {
	name     atom.Atom
	node     Node
	centered bool
}

// build reads all of t.
func (b *builder) build(t *html.Tokenizer) ([]Node, error) {
	for b.err == nil {
		if t.Next() == html.ErrorToken {
			if err := t.Err(); !errors.Is(err, io.EOF) {
				return nil, err
			}
			b.end(1)
			return b.open[0].node.Children, nil
		}
		b.read(t.Token())
	}
	return nil, b.err
}

func (b *builder) read(t html.Token) {
	switch {
	case b.skipped > 0:
		b.skipOn(t)
	case t.Type == html.TextToken:
		b.text(t.Data)
	case t.Type == html.EndTagToken:
		b.endTag(t.DataAtom)
	case t.Type != html.StartTagToken && t.Type != html.SelfClosingTagToken: // a comment or a doctype
	case slices.Contains(hidden, t.DataAtom):
		b.hide(t)
	default:
		b.startTag(t)
	}
}

// hide begins to leave out the hidden element t.
func (b *builder) hide(t html.Token) {
	if t.DataAtom == atom.Iframe {
		b.outside(attribute(t, "src"), "", "Embedded from ")
	}
	if t.Type == html.SelfClosingTagToken && (t.DataAtom == atom.Svg || t.DataAtom == atom.Math) { // only those two can end themselves
		return
	}
	b.skip, b.skipped = t.DataAtom, 1
}

// skipOn leaves out t, and counts how many hidden elements are open.
func (b *builder) skipOn(t html.Token) {
	if t.DataAtom != b.skip {
		return
	}
	switch t.Type {
	case html.StartTagToken:
		b.skipped++
	case html.EndTagToken:
		b.skipped--
	}
}

func (b *builder) startTag(t html.Token) {
	if slices.Contains(blocks, t.DataAtom) {
		b.endAny([]atom.Atom{atom.P}, cells)
	}
	if e, ok := ends[t.DataAtom]; ok {
		b.endAny(e.these, e.within)
	}
	switch t.DataAtom {
	case atom.A:
		b.link(t)
	case atom.Img:
		b.image(t)
	case atom.Input:
		b.checkbox(t)
	case atom.Br:
		b.add(Node{Kind: Break})
	case atom.Hr:
		b.add(Node{Kind: Rule})
	default:
		b.element(t)
	}
}

// element begins the node that t becomes. Of an element that has none, only
// the content counts.
func (b *builder) element(t html.Token) {
	if kind, ok := kinds[t.DataAtom]; ok {
		b.begin(element{name: t.DataAtom, node: Node{Kind: kind, Level: levels[t.DataAtom]}, centered: attribute(t, "align") == "center"})
	}
}

// link begins a link, unless t leads nowhere or is in another.
func (b *builder) link(t html.Token) {
	if u, ok := b.address(attribute(t, "href")); ok && !b.inLink() {
		b.begin(element{name: atom.A, node: Node{Kind: Link, URL: u.String()}})
	}
}

// endTag ends the innermost element called name, with all in it. An end
// without a start means nothing.
func (b *builder) endTag(name atom.Atom) {
	within := cells
	if slices.Contains([]atom.Atom{atom.Td, atom.Th, atom.Tr, atom.Thead, atom.Tbody, atom.Table}, name) {
		within = nil
	}
	b.endAny([]atom.Atom{name}, within)
}

// endAny ends the innermost open element that is one of names, with all in
// it, unless one of within is nearer.
func (b *builder) endAny(names, within []atom.Atom) {
	for i, e := range slices.Backward(b.open) {
		if i == 0 {
			return
		}
		if slices.Contains(names, e.name) {
			b.end(i)
			return
		}
		if slices.Contains(within, e.name) {
			return
		}
	}
}

// end ends the open elements from the i-th on.
func (b *builder) end(i int) {
	for len(b.open) > i {
		last := b.open[len(b.open)-1]
		b.open = b.open[:len(b.open)-1]
		if last.centered {
			last.node = Node{Kind: Center, Children: []Node{last.node}}
		}
		parent := &b.open[len(b.open)-1].node
		parent.Children = append(parent.Children, last.node)
	}
}

func (b *builder) begin(e element) {
	if len(b.open) > maxDepth {
		b.err = ErrTooDeep
	}
	b.count()
	b.open = append(b.open, e)
}

// add puts n, which has nothing in it, in the innermost open element.
func (b *builder) add(n Node) {
	b.count()
	in := &b.open[len(b.open)-1].node
	in.Children = append(in.Children, n)
}

func (b *builder) text(s string) { b.add(Node{Kind: Text, Text: s}) }

func (b *builder) count() {
	if b.nodes++; b.nodes > maxNodes {
		b.err = ErrTooBig
	}
}

func (b *builder) inLink() bool {
	return slices.ContainsFunc(b.open, func(e element) bool { return e.name == atom.A })
}

// image adds t as an image, or as a link to one the site doesn't show.
func (b *builder) image(t html.Token) {
	src, alt := attribute(t, "src"), attribute(t, "alt")
	if u, ok := b.address(src); ok {
		if shown, ok := b.site.Image(u); ok {
			b.add(Node{Kind: Image, URL: shown, Text: alt, Width: width(t)})
			return
		}
	}
	b.outside(src, alt, "Image on ")
}

// outside adds a link to what the panel doesn't show itself, under label or
// else what and its host. In a link it is only the label.
func (b *builder) outside(address, label, what string) {
	u, ok := b.address(address)
	if ok && label == "" {
		label = what + u.Host
	}
	switch {
	case label == "":
	case !ok || b.inLink():
		b.text(label)
	default:
		b.add(Node{Kind: Link, URL: u.String(), Children: []Node{{Kind: Text, Text: label}}})
	}
}

// address reads where a link or an image leads: to another page, on http or
// https.
func (b *builder) address(raw string) (*url.URL, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" && u.Path == "" {
		return nil, false
	}
	u = b.site.Base.ResolveReference(u)
	return u, (u.Scheme == "https" || u.Scheme == "http") && u.Host != "" && u.User == nil
}

// checkbox adds the box of a task in a list.
func (b *builder) checkbox(t html.Token) {
	if attribute(t, "type") != "checkbox" {
		return
	}
	if slices.ContainsFunc(t.Attr, func(a html.Attribute) bool { return a.Key == "checked" }) {
		b.text("[x]")
		return
	}
	b.text("[ ]")
}

// width is how wide t's author wants it, 0 if that is no number of pixels.
func width(t html.Token) int {
	w, err := strconv.Atoi(strings.TrimSuffix(attribute(t, "width"), "px"))
	if err != nil || w > maxWidth {
		return 0
	}
	return max(w, 0)
}

// attribute is t's attribute called name, "" if it has none.
func attribute(t html.Token, name string) string {
	for _, a := range t.Attr {
		if a.Key == name {
			return a.Val
		}
	}
	return ""
}
