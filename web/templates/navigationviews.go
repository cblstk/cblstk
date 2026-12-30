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

// Place is a page that the navigation leads to.
type Place struct {
	Tab
	Icon Icon
}

// Navigation is what is beside every page of a logged-in user: where they can go.
type Navigation struct {
	Username string
	Home     Place       // all servers
	Servers  []NavServer // those that the user may see
	Many     bool        // too many to show at once: they scroll, and can be filtered
	Problem  string      // why there are none, if they can't be listed
	Admin    []Place     // what only admins may open, nil for others
	New      *Place      // the form for a new server, nil unless the user may make one
	Account  Place
}

// NavServer is a server in the navigation.
type NavServer struct {
	Link
	State NavState
	Tabs  []Place // of the server that is open, nil for the others
}

// NavState is the state of a server in the navigation, which is replaced alone.
type NavState struct {
	ID    string // of its element
	Label string
	Class string
}

type navigationKey struct{}

// WithNavigation returns ctx with what Layout shows beside a page rendered with
// it. Without one, the page stands alone.
func WithNavigation(ctx context.Context, s Navigation) context.Context {
	return context.WithValue(ctx, navigationKey{}, s)
}

func navigationFrom(ctx context.Context) (Navigation, bool) {
	s, ok := ctx.Value(navigationKey{}).(Navigation)
	return s, ok
}
