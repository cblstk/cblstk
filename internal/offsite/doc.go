// Package offsite keeps encrypted copies of backups on somebody else's storage:
// what is needed to use one, how a copy is encrypted, and how it gets there and
// back. When to copy, and what to keep, is up to internal/panel.
//
// A copy is a file in the age format, so whoever has the passphrase can also
// open it with the ordinary age program.
package offsite
