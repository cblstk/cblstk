package oidc

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

const (
	timeout    = 15 * time.Second // of one step of a login, however many requests it takes
	maxAddress = 255              // bytes
	maxSubject = 255              // bytes, as the standard has it
)

var (
	// ErrAddress means that no provider can be at an address.
	ErrAddress = errors.New("invalid address: use https:// and the provider's host name")
	// ErrUnavailable means that a provider can't be asked: it doesn't answer,
	// or not as a provider does.
	ErrUnavailable = errors.New("the login provider is not available")
	// ErrRefused means that a provider didn't confirm who logged in, or not in
	// a way that proves it.
	ErrRefused = errors.New("the login provider did not confirm the login")
)

// Provider is a provider that knows the panel as one of its clients.
type Provider struct {
	Issuer       string // as Discover returned it
	ClientID     string
	ClientSecret string
}

// String names p. It keeps the secret out of logs and error messages, where
// fmt would otherwise print it.
func (p Provider) String() string { return p.ClientID + " at " + p.Issuer }

// Login is a login that has begun. The caller must finish it only once, and
// only for the browser that it began for.
type Login struct {
	URL   string // where the browser goes to log in
	State string // which the browser brings back

	callback, nonce, verifier string
}

// Identity is who someone is at a provider.
type Identity struct {
	Subject  string // the only name that is always the same user's
	Username string // may change, be anyone's next, or be empty
}

// Discover asks for the provider at address, as an admin types it, and returns
// its issuer: the address as the provider itself writes it, with or without a
// slash at its end, which its ID tokens repeat.
func (c Client) Discover(ctx context.Context, address string) (string, error) {
	issuer, err := parseAddress(address)
	if err != nil {
		return "", err
	}
	ctx, cancel := c.context(ctx)
	defer cancel()
	_, err = discover(ctx, issuer)
	if err == nil {
		return issuer, nil
	}
	if _, slashErr := discover(ctx, issuer+"/"); slashErr == nil {
		return issuer + "/", nil
	}
	return "", err
}

// parseAddress returns address without what it may have or not: spaces around
// it, capitals in the host name and slashes at its end.
func parseAddress(address string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(address))
	if err != nil || len(address) > maxAddress {
		return "", ErrAddress
	}
	if u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return "", ErrAddress
	}
	return "https://" + strings.ToLower(u.Host) + strings.TrimRight(u.EscapedPath(), "/"), nil
}

// Begin begins a login at p, which will send the browser back to callback.
func (c Client) Begin(ctx context.Context, p Provider, callback string) (Login, error) {
	ctx, cancel := c.context(ctx)
	defer cancel()
	found, err := discover(ctx, p.Issuer)
	if err != nil {
		return Login{}, err
	}
	l := Login{State: rand.Text(), callback: callback, nonce: rand.Text(), verifier: oauth2.GenerateVerifier()}
	l.URL = p.client(found, callback).AuthCodeURL(l.State, oidc.Nonce(l.nonce), oauth2.S256ChallengeOption(l.verifier))
	return l, nil
}

// Finish asks p who logged in, with the code that the browser brought back
// from l. The caller has checked the state that came with it.
func (c Client) Finish(ctx context.Context, p Provider, l Login, code string) (Identity, error) {
	if code == "" {
		return Identity{}, fmt.Errorf("%w: no code", ErrRefused)
	}
	ctx, cancel := c.context(ctx)
	defer cancel()
	found, err := discover(ctx, p.Issuer)
	if err != nil {
		return Identity{}, err
	}
	who, err := p.identify(ctx, found, l, code)
	if err != nil {
		return Identity{}, because(ErrRefused, err)
	}
	return who, nil
}

// identify trades code for an ID token, checks that it is for l, and asks for
// the user's name. The library checks the token's signature, issuer, audience
// and expiry, but neither its nonce nor whose the UserInfo is.
func (p Provider) identify(ctx context.Context, found *oidc.Provider, l Login, code string) (Identity, error) {
	token, err := p.client(found, l.callback).Exchange(ctx, code, oauth2.VerifierOption(l.verifier))
	if err != nil {
		return Identity{}, err
	}
	raw, _ := token.Extra("id_token").(string) // "" is no token, which Verify refuses
	id, err := found.VerifierContext(ctx, &oidc.Config{ClientID: p.ClientID}).Verify(ctx, raw)
	if err != nil {
		return Identity{}, err
	}
	switch {
	case id.Nonce != l.nonce:
		return Identity{}, errors.New("the ID token is for another login")
	case id.Subject == "" || len(id.Subject) > maxSubject:
		return Identity{}, fmt.Errorf("a subject of %d bytes", len(id.Subject))
	}
	info, err := found.UserInfo(ctx, oauth2.StaticTokenSource(token))
	if err != nil {
		return Identity{}, err
	}
	if info.Subject != id.Subject {
		return Identity{}, errors.New("the UserInfo is about someone else")
	}
	var claims struct {
		Username string `json:"preferred_username"`
	}
	if err := info.Claims(&claims); err != nil {
		return Identity{}, err
	}
	return Identity{Subject: id.Subject, Username: claims.Username}, nil
}

// client is the panel as found, which p describes, knows it.
func (p Provider) client(found *oidc.Provider, callback string) *oauth2.Config {
	return &oauth2.Config{
		ClientID: p.ClientID, ClientSecret: p.ClientSecret, Endpoint: found.Endpoint(), RedirectURL: callback,
		Scopes: []string{oidc.ScopeOpenID, oidc.ScopeProfile},
	}
}

// discover asks the provider at issuer where its addresses are.
func discover(ctx context.Context, issuer string) (*oidc.Provider, error) {
	found, err := oidc.NewProvider(ctx, issuer)
	if err != nil {
		return nil, because(ErrUnavailable, err)
	}
	// The browser goes there, so no transport of ours checks it.
	if at := found.Endpoint().AuthURL; !strings.HasPrefix(at, "https://") {
		return nil, because(ErrUnavailable, fmt.Errorf("its login page is at %q", at))
	}
	return found, nil
}

// because says why something is kind. The library puts all of a provider's
// answer into some errors: this cuts it, for the log.
func because(kind, cause error) error {
	return fmt.Errorf("%w: %.300v", kind, cause)
}
