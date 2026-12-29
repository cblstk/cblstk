package templates

import (
	"context"

	"github.com/a-h/templ"
)

// Tab is a link to one of several pages, one of which is shown.
type Tab struct {
	Link
	Current bool
}

// current marks the link of t if its page is the one that is shown.
func current(t Tab) templ.Attributes {
	if !t.Current {
		return nil
	}
	return templ.Attributes{"aria-current": "page"}
}

// Place is a page that the sidebar leads to.
type Place struct {
	Tab
	Icon Icon
}

// Sidebar is what is beside every page of a logged-in user: where they can go.
type Sidebar struct {
	Username string
	Home     Place           // all servers
	Servers  []SidebarServer // those that the user may see
	Many     bool            // too many to show at once: they scroll, and can be filtered
	Problem  string          // why there are none, if they can't be listed
	Admin    []Place         // what only admins may open, nil for others
	New      *Place          // the form for a new server, nil unless the user may make one
	Account  Place
}

// SidebarServer is a server in the sidebar.
type SidebarServer struct {
	Link
	State SidebarState
	Tabs  []Place // of the server that is open, nil for the others
}

// SidebarState is the state of a server in the sidebar, which is replaced alone.
type SidebarState struct {
	ID    string // of its element
	Label string
	Class string
}

type sidebarKey struct{}

// WithSidebar returns ctx with what Layout shows beside a page rendered with
// it. Without one, the page stands alone.
func WithSidebar(ctx context.Context, s Sidebar) context.Context {
	return context.WithValue(ctx, sidebarKey{}, s)
}

func sidebarFrom(ctx context.Context) (Sidebar, bool) {
	s, ok := ctx.Value(sidebarKey{}).(Sidebar)
	return s, ok
}
