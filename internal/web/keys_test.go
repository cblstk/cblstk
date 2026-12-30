package web

import (
	"slices"
	"strings"
	"testing"

	"golang.org/x/net/html"
)

// keysOf are the keys that a page has, with what each presses: navigation.js reads the
// same attribute.
func keysOf(t *testing.T, doc *html.Node) map[string][]*html.Node {
	t.Helper()
	keys := map[string][]*html.Node{}
	for _, n := range find(doc, func(n *html.Node) bool { return attr(n, "data-press") != "" }) {
		if n.Data != "button" && n.Data != "a" {
			t.Errorf("%q is for a <%s>, which can't be pressed", attr(n, "data-press"), n.Data)
		}
		for _, key := range strings.Split(attr(n, "data-press"), ", ") {
			keys[key] = append(keys[key], n)
		}
	}
	return keys
}

// TestKeys_OnEveryPage checks the keys that don't need a server: they open the server
// list, and hide the tree or, on a phone, open it.
func TestKeys_OnEveryPage(t *testing.T) {
	for _, path := range everyPage {
		t.Run(path, func(t *testing.T) {
			keys := keysOf(t, open(t, wholePanel(), path))
			for _, key := range []string{"Space f", "Ctrl+K", "Cmd+K"} {
				if on := keys[key]; len(on) != 1 || attr(on[0], "popovertarget") != "picker" {
					t.Errorf("%s is for %d buttons, or doesn't open the server list", key, len(on))
				}
			}
			var tree []string
			for _, n := range keys["Space e"] {
				tree = append(tree, attr(n, "class"))
			}
			if !slices.Equal(tree, []string{"line-menu", "line-tree"}) {
				t.Errorf("Space e presses %q, want what shows the tree on a phone and elsewhere", tree)
			}
		})
	}
}

// TestKeysButton checks that the account folder has the button that turns the keys off.
func TestKeysButton(t *testing.T) {
	account := byTestID(open(t, wholePanel(), "/"), "account")
	found := byTestID(account[0], "keys-button")
	if len(found) != 1 || found[0].Data != "button" || attr(found[0], "type") != "button" {
		t.Fatalf("%d buttons for the keys, want one that sends no form", len(found))
	}
	if words := spoken(found[0]); !strings.Contains(words, "Keys: on") || !strings.Contains(words, "Keys: off") {
		t.Errorf("it says %q, want both words, of which the stylesheet shows one", words)
	}
}
