package markup

import (
	"net/url"
	"strconv"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// kinds are the elements that become a node and nothing more.
var kinds = map[atom.Atom]Kind{
	atom.Br: Break, atom.Hr: Rule, atom.P: Paragraph, atom.Div: Block, atom.Center: Center, atom.Ul: List, atom.Ol: Numbered,
	atom.Li: Item, atom.Blockquote: Quote, atom.Pre: Preformatted, atom.Code: Code, atom.Strong: Strong, atom.B: Strong,
	atom.Em: Emphasis, atom.I: Emphasis, atom.U: Underline, atom.Ins: Underline, atom.Del: Strike, atom.S: Strike, atom.Strike: Strike,
	atom.Sup: Superscript, atom.Sub: Subscript, atom.Details: Details, atom.Summary: Summary, atom.Table: Table,
	atom.Thead: TableHead, atom.Tbody: TableBody, atom.Tr: Row, atom.Th: HeadCell, atom.Td: Cell,
}

// levels are the headings'. The page around a document has the first two.
var levels = map[atom.Atom]int{atom.H1: 3, atom.H2: 4, atom.H3: 5, atom.H4: 6, atom.H5: 6, atom.H6: 6}

// hidden are the elements whose content is not for reading.
var hidden = map[atom.Atom]bool{
	atom.Script: true, atom.Style: true, atom.Template: true, atom.Title: true, atom.Noscript: true, atom.Noembed: true,
	atom.Noframes: true, atom.Object: true, atom.Textarea: true, atom.Select: true, atom.Button: true, atom.Xmp: true,
}

// reader makes nodes of elements.
type reader struct {
	site    Site
	tooDeep bool
}

// place is where in a document an element is.
type place struct {
	depth  int
	inLink bool // a link can't hold another
}

// read returns what n becomes: a node, or if there is none for it what its
// children become.
func (r *reader) read(n *html.Node, at place) []Node {
	switch {
	case at.depth > maxDepth:
		r.tooDeep = true
		return nil
	case n.Type == html.TextNode:
		return []Node{{Kind: Text, Text: n.Data}}
	case n.Type != html.ElementNode || n.Namespace != "" || hidden[n.DataAtom]:
		return nil // a comment, a drawing or a formula
	}
	switch n.DataAtom {
	case atom.A:
		return r.link(n, at)
	case atom.Img:
		return r.image(n, at)
	case atom.Iframe:
		return r.outside(attribute(n, "src"), "", "Embedded from ", at)
	case atom.Input:
		return checkbox(n)
	}
	children := r.children(n, at)
	node := Node{Kind: kinds[n.DataAtom], Children: children}
	if level := levels[n.DataAtom]; level > 0 {
		node.Kind, node.Level = Heading, level
	}
	if node.Kind == Text { // the zero Kind: there is none for n
		return children
	}
	if attribute(n, "align") == "center" {
		return []Node{{Kind: Center, Children: []Node{node}}}
	}
	return []Node{node}
}

func (r *reader) children(n *html.Node, at place) []Node {
	at.depth++
	var nodes []Node
	for c := range n.ChildNodes() {
		nodes = append(nodes, r.read(c, at)...)
	}
	return nodes
}

func (r *reader) link(n *html.Node, at place) []Node {
	u, ok := r.address(attribute(n, "href"))
	if !ok || at.inLink {
		return r.children(n, at)
	}
	at.inLink = true
	return []Node{{Kind: Link, URL: u.String(), Children: r.children(n, at)}}
}

// image is n as an image, or as a link to one the site doesn't show.
func (r *reader) image(n *html.Node, at place) []Node {
	src, alt := attribute(n, "src"), attribute(n, "alt")
	if u, ok := r.address(src); ok {
		if shown, ok := r.site.Image(u); ok {
			return []Node{{Kind: Image, URL: shown, Text: alt, Width: width(n)}}
		}
	}
	return r.outside(src, alt, "Image on ", at)
}

// outside is a link to what the panel doesn't show itself, under label or
// else what and its host. In a link it is only the label.
func (r *reader) outside(address, label, what string, at place) []Node {
	u, ok := r.address(address)
	if ok && label == "" {
		label = what + u.Host
	}
	if label == "" {
		return nil
	}
	text := Node{Kind: Text, Text: label}
	if !ok || at.inLink {
		return []Node{text}
	}
	return []Node{{Kind: Link, URL: u.String(), Children: []Node{text}}}
}

// address reads where a link or an image leads: to another page, on http or
// https.
func (r *reader) address(raw string) (*url.URL, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" && u.Path == "" {
		return nil, false
	}
	u = r.site.Base.ResolveReference(u)
	return u, (u.Scheme == "https" || u.Scheme == "http") && u.Host != "" && u.User == nil
}

// width is how wide n's author wants it, 0 if that is no number of pixels.
func width(n *html.Node) int {
	w, err := strconv.Atoi(strings.TrimSuffix(attribute(n, "width"), "px"))
	if err != nil || w < 1 || w > maxWidth {
		return 0
	}
	return w
}

// checkbox is the box of a task in a list.
func checkbox(n *html.Node) []Node {
	if attribute(n, "type") != "checkbox" {
		return nil
	}
	for _, a := range n.Attr {
		if a.Key == "checked" {
			return []Node{{Kind: Text, Text: "[x]"}}
		}
	}
	return []Node{{Kind: Text, Text: "[ ]"}}
}

// attribute is n's attribute called name, "" if it has none.
func attribute(n *html.Node, name string) string {
	for _, a := range n.Attr {
		if a.Key == name {
			return a.Val
		}
	}
	return ""
}
