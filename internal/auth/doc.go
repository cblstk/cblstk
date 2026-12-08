// Package auth handles panel authentication: local accounts with argon2id
// password hashes and optional TOTP, and optional OIDC login.
//
// Every permission check happens on the server. Hiding a UI element is never
// a check.
package auth
