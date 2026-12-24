package markup

import (
	"bytes"
	"errors"
	"fmt"
	"net/url"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"
	markdownhtml "github.com/yuin/goldmark/renderer/html"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// Kind is what a Node is.
type Kind int

// The kinds of nodes. Every other element is left out, and what it holds
// takes its place.
const (
	Text Kind = iota
	Break
	Rule
	Image
	Link
	Heading
	Paragraph
	Block
	Center
	List
	Numbered
	Item
	Quote
	Preformatted
	Code
	Strong
	Emphasis
	Underline
	Strike
	Superscript
	Subscript
	Details
	Summary
	Table
	TableHead
	TableBody
	Row
	HeadCell
	Cell
)

// Node is a piece of a document. Its strings are plain text: whoever writes
// them into a page escapes them.
type Node struct {
	Kind Kind
	Text string // of a Text; what an Image shows
	// URL is where a Link leads, always http or https, or where an Image is,
	// as Site.Image gave it.
	URL      string
	Level    int // of a Heading: 3 to 6, below those of the page around it
	Width    int // of an Image in pixels, 0 if its author gave none
	Children []Node
}

// Site is where a document comes from.
type Site struct {
	Base *url.URL // what a relative link is relative to
	// Image returns the address at which the panel shows the image at u. An
	// image it has none for becomes a link.
	Image func(u *url.URL) (address string, ok bool)
}

const (
	// MaxBytes caps a document. Few on Modrinth come near it, and a hostile one
	// takes the square of its length to read: a second or so at this size.
	MaxBytes = 64 << 10
	maxDepth = 64
	maxWidth = 4096
)

// Errors of a document that is not worth reading.
var (
	ErrTooBig  = errors.New("the text is too long")
	ErrTooDeep = errors.New("the text is nested too deep")
)

// markdown turns Markdown into HTML and lets the HTML in it through:
// whatever comes out goes through reader, which trusts none of it.
var markdown = goldmark.New(goldmark.WithExtensions(extension.GFM), goldmark.WithRendererOptions(markdownhtml.WithUnsafe()))

// Parse reads a document of s.
func (s Site) Parse(document string) ([]Node, error) {
	if len(document) > MaxBytes {
		return nil, fmt.Errorf("%w: %d bytes", ErrTooBig, len(document))
	}
	var page bytes.Buffer
	if err := markdown.Convert([]byte(document), &page); err != nil {
		return nil, fmt.Errorf("read Markdown: %w", err)
	}
	elements, err := html.ParseFragment(&page, &html.Node{Type: html.ElementNode, DataAtom: atom.Body, Data: "body"})
	if err != nil { // memory can be read, so it is the parser's own limit
		return nil, fmt.Errorf("%w: %w", ErrTooDeep, err)
	}
	r := reader{site: s}
	var nodes []Node
	for _, e := range elements {
		nodes = append(nodes, r.read(e, place{depth: 1})...)
	}
	if r.tooDeep {
		return nil, ErrTooDeep
	}
	return nodes, nil
}
