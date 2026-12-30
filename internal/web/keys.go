package web

import (
	"slices"
	"strings"

	"git.h0stb3rry.org/cblstk/cblstk/web/templates"
)

// overviewKey opens the tab that has the small console.
const overviewKey = "g o"

// keyGroups are the keys that a page has, for the window that lists them. tabs are those
// of the server that the page is about, nil if it is about none; listed is whether the
// server list has any servers. The keys of the windows, in the tree and in the list are on
// no button or link: navigation.js has them.
func keyGroups(tabs []templates.Place, listed bool) []templates.KeyGroup {
	groups := []templates.KeyGroup{{Title: "Everywhere", Keys: []templates.Key{
		key(templates.KeysPicker, "choose a server"),
		key(templates.KeysPickerInField, "the same, also in a field"),
		key(templates.KeysTree, "hide or show the tree"),
		key(templates.KeysShortcuts, "this list"),
	}}}
	if len(tabs) > 0 {
		server := templates.KeyGroup{Title: "This server"}
		for _, t := range tabs {
			server.Keys = append(server.Keys, key(t.Key, t.Label))
		}
		groups = append(groups, server)
	}
	windows := templates.KeyGroup{Title: "Windows, after Space w", Keys: []templates.Key{
		key("h, l", "to the left, to the right"),
		key("j, k", "to the one below, above"),
		key("w, W", "to the next, the previous"),
		key("p", "to the one before"),
		key("t, b", "to the first, the last"),
		key("o", "only this one, or all again"),
		key("c, q", "hide the tree, from in it"),
		key("<, >", "the tree narrower, wider"),
		key("H, L", "the tree on the left, right"),
	}}
	if slices.ContainsFunc(tabs, func(t templates.Place) bool { return t.Current && t.Key == overviewKey }) {
		windows.Keys = append(windows.Keys,
			key("-, +", "the console lower, higher"),
			key("J, K", "the console below, above the boxes"),
		)
	}
	windows.Keys = append(windows.Keys, key("=", "all sizes as at first"))
	groups = append(groups, windows, templates.KeyGroup{Title: "In the tree", Keys: []templates.Key{
		key("j, k", "down, up"),
		key("h, l", "fold, unfold"),
	}})
	if listed {
		groups = append(groups, templates.KeyGroup{Title: "In the server list", Keys: []templates.Key{
			key("Ctrl+J, \u2193", "down"),
			key("Ctrl+K, \u2191", "up"),
			key("Enter", "open the server"),
			key("Escape", "close the list"),
		}})
	}
	return groups
}

// key says what keys do, which are written as in data-press: "Space f, Ctrl+K".
func key(keys, does string) templates.Key {
	return templates.Key{Names: strings.Split(keys, ", "), Does: does}
}
