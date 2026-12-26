// Package auth handles panel authentication: local accounts with argon2id
// password hashes and optional TOTP, recovery codes, and passkeys.
//
// Every permission check happens on the server. Hiding a UI element is never
// a check.
package auth
