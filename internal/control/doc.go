// Package control lets the command line ask the running cblstk to change
// servers: a small HTTP and JSON API on a Unix socket in the data directory.
// Only the user cblstk runs as gets an answer. Every request goes to the
// panel as panel.CLI, so the panel decides and audits it as it does the web's.
package control
