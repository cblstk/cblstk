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
	// maxNodes is far more than any real document has, and maxPage the bytes
	// of HTML that a document may become.
	maxNodes = 10_000
	maxPage  = 1 << 20
	maxWidth = 4096
)

// Errors of a document that is not worth reading.
var (
	ErrTooBig  = errors.New("the text is too long")
	ErrTooDeep = errors.New("the text is nested too deep")
)

// markdown turns Markdown into HTML and lets the HTML in it through:
// whatever comes out goes through a builder, which trusts none of it.
var markdown = goldmark.New(goldmark.WithExtensions(extension.GFM), goldmark.WithRendererOptions(markdownhtml.WithUnsafe()))

// Parse reads a document of s. What it takes is bounded by the length of
// the document: nothing in it can make it grow much.
func (s Site) Parse(document string) ([]Node, error) {
	if len(document) > MaxBytes {
		return nil, fmt.Errorf("%w: %d bytes", ErrTooBig, len(document))
	}
	var p page
	if err := markdown.Convert([]byte(document), &p); err != nil {
		return nil, fmt.Errorf("read Markdown: %w", err)
	}
	b := builder{site: s, open: []element{{}}}
	return b.build(html.NewTokenizer(&p.Buffer))
}

// page is HTML of at most maxPage bytes.
type page struct{ bytes.Buffer }

func (p *page) Write(data []byte) (int, error) {
	if p.Len()+len(data) > maxPage {
		return 0, fmt.Errorf("%w: over %d bytes of HTML", ErrTooBig, maxPage)
	}
	return p.Buffer.Write(data)
}
