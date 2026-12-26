// Package oidc asks a login provider, such as a Forgejo, who someone is, over
// OpenID Connect. It keeps nothing: what a login needs between its two steps
// is up to the caller, internal/panel, and so is who may log in.
package oidc
