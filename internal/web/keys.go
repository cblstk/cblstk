package web

import (
	"strings"

	"git.h0stb3rry.org/cblstk/cblstk/web/templates"
)

// What opens the two tabs that have a console, a small one and the whole one.
const (
	overviewKey = "g o"
	consoleKey  = "g c"
)

// keyGroups are the keys that a page has, for the window that lists them. tabs are those
// of the server that the page is about, nil if it is about none; listed is whether the
// server list has any servers, and operates whether the user may start, stop and back up
// that server and send it commands. The keys that are on no button, link or field are in
// navigation.js.
func keyGroups(tabs []templates.Place, listed, operates bool) []templates.KeyGroup {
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
		if operates {
			server.Keys = append(server.Keys,
				key(templates.KeyStart, "start it"),
				key(templates.KeyStop, "stop it, after a question"),
				key(templates.KeyBackUp, "back it up now"),
			)
		}
		groups = append(groups, server)
	}
	groups = append(groups, templates.KeyGroup{Title: "On the page", Keys: []templates.Key{
		key("j, k", "the next row or the one before, or scroll"),
		key("l, Enter", "open the row"),
		key(templates.KeyUp, "to what the page is in"),
		key("Ctrl+D, Ctrl+U", "half a screen down, up"),
		key("g g, G", "to the top, the end"),
		key(templates.KeySearch, "search here, or choose a server"),
	}})
	if operates && (onTab(tabs, overviewKey) || onTab(tabs, consoleKey)) {
		groups = append(groups, templates.KeyGroup{Title: "In the console", Keys: []templates.Key{
			key(templates.KeyCommand, "type a command"),
			key("Escape", "leave the line"),
		}})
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
	if onTab(tabs, overviewKey) {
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
			key("Escape", "leave the filter, then close"),
			key("j, k", "down, up, out of the filter"),
			key("i, /", "back into the filter"),
		}})
	}
	return groups
}

// key says what keys do, which are written as in data-press: "Space f, Ctrl+K".
func key(keys, does string) templates.Key {
	return templates.Key{Names: strings.Split(keys, ", "), Does: does}
}
