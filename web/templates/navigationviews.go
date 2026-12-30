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
	Key  string // what opens it, such as "g o", if anything does
}

// Navigation is what is around every page of a logged-in user: where they can go.
type Navigation struct {
	Line      StatusLine
	Username  string
	Home      Tab         // all servers
	HomeUp    bool        // the page is in that, as a server's Overview is
	Servers   []NavServer // those that the user may see
	StatesURL string      // what has their states as they are now
	Problem   string      // why there are none, if they can't be listed
	Admin     []Place     // what only admins may open, nil for others
	AdminOpen bool        // one of those is the page
	New       *Place      // the form for a new server, nil unless the user may make one
	Account   Place
	Keys      []KeyGroup // the keys that this page has
	Actions   *Actions   // of the server that the page is about, nil for who may not use them
}

// Actions is what keys do with a server for which the page has no button: asking before
// it stops, and backing it up from any of its tabs.
type Actions struct {
	Server    string // its name
	StopURL   string // POST
	BackUpURL string // POST; answers with BackupNews
}

// The keys of the buttons that every page has, as they are in data-press.
const (
	KeysPicker        = "Space f"
	KeysPickerInField = "Ctrl+K, Cmd+K" // those with Ctrl or Cmd work while one types, too
	KeysTree          = "Space e"
	KeysShortcuts     = "?"
)

// The keys of what only some pages have. Where several places have the same one, it is for
// the last in the page: so a page's own come before those of what is around it.
const (
	KeySearch  = "/"
	KeyUp      = "h" // to what the page is in, such as the folder above
	KeyCommand = "i"
	KeyStart   = "Space s"
	KeyStop    = "Space x" // asks first
	KeyBackUp  = "Space b"
)

// row makes an element a row of a list, which j and k go to (navigation.js). id is only for
// a list that refreshes itself, "" elsewhere: by it htmx gives the focus back. What l opens
// is the link in it with data-open.
func row(id string) templ.Attributes {
	attrs := templ.Attributes{"data-row": true, "tabindex": "-1"}
	if id != "" {
		attrs["id"] = id
	}
	return attrs
}

// startKey is the key of the button that starts the server of s, if it has one here.
func startKey(s StateView) templ.Attributes {
	if !s.Keys {
		return nil
	}
	return templ.Attributes{"data-press": KeyStart}
}

// KeyGroup is a part of the list of keys.
type KeyGroup struct {
	Title string
	Keys  []Key
}

// Key is what one key does, or each of several.
type Key struct {
	Names []string
	Does  string
}

// StatusLine is what the line at the bottom of every page says about the servers.
type StatusLine struct {
	Server  string    // the name of the one that the page is about, or "Servers"
	State   *NavState // of that server, nil without one
	Running string    // how many of them run, "" if there are none or it isn't known
}

// NavServer is a server in the navigation.
type NavServer struct {
	Link
	State NavState
	Open  bool    // the page is about it
	Tabs  []Place // those that the user may open
}

// NavState is the state of a server in the navigation, which is replaced alone.
type NavState struct {
	ID    string // of the server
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
