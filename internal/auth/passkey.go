package auth

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"time"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
)

// PasskeyTimeout is how long a user has to answer a PasskeyRequest. The
// browser is told; whoever keeps the request ends it.
const PasskeyTimeout = 5 * time.Minute

// ErrBadPasskey means a browser's answer proves nothing: it is malformed, or
// for another site, user or request, or wrongly signed.
var ErrBadPasskey = errors.New("the passkey was refused")

// Passkey is what the panel keeps of a passkey: nothing in it is secret.
type Passkey struct {
	CredentialID []byte
	PublicKey    []byte // as the authenticator sent it, in COSE
	Counter      uint32 // of its signatures; 0 for one that doesn't count
	Synced       bool   // it can be copied to other devices, which never changes
}

// PasskeyOrigin is where browsers reach a panel that can have passkeys. Get
// one from ParsePasskeyOrigin.
type PasskeyOrigin struct {
	host, origin string
}

// ParsePasskeyOrigin reads origin, a scheme and a host with or without a
// port. It reports whether browsers allow passkeys there: over https, or on
// http://localhost, and never on an IP address.
func ParsePasskeyOrigin(origin string) (PasskeyOrigin, bool) {
	u, err := url.Parse(origin)
	if err != nil || protocol.ValidateRPID(u.Hostname()) != nil {
		return PasskeyOrigin{}, false
	}
	if u.Scheme != "https" && (u.Scheme != "http" || u.Hostname() != "localhost") {
		return PasskeyOrigin{}, false
	}
	return PasskeyOrigin{host: u.Hostname(), origin: origin}, true
}

// Host is the host name passkeys are bound to.
func (o PasskeyOrigin) Host() string { return o.host }

// PasskeyRequest is what the panel asks of a browser, once: to make a passkey
// or to log in with one. The caller must check only one answer with it.
type PasskeyRequest struct {
	Options string // JSON for the browser's navigator.credentials

	site    *webauthn.WebAuthn
	session webauthn.SessionData
	owner   passkeyOwner // whom a new passkey is for
}

// Challenge is the random text that the answer to r repeats.
func (r PasskeyRequest) Challenge() string { return r.session.Challenge }

// NewPasskey asks for a new passkey for user id, called username, on a device
// that has none of known, the credential IDs of the user's passkeys.
func (o PasskeyOrigin) NewPasskey(id int64, username string, known [][]byte) (PasskeyRequest, error) {
	site, err := o.webauthn()
	if err != nil {
		return PasskeyRequest{}, err
	}
	exclude := make([]protocol.CredentialDescriptor, len(known))
	for i, k := range known {
		exclude[i] = protocol.CredentialDescriptor{Type: protocol.PublicKeyCredentialType, CredentialID: k}
	}
	owner := passkeyOwner{id: id, name: username}
	creation, session, err := site.BeginRegistration(owner, webauthn.WithExclusions(exclude))
	if err != nil {
		return PasskeyRequest{}, fmt.Errorf("new passkey: %w", err)
	}
	return newPasskeyRequest(site, session, owner, creation.Response)
}

// PasskeyLogin asks for a login with any passkey the user has for the panel.
func (o PasskeyOrigin) PasskeyLogin() (PasskeyRequest, error) {
	site, err := o.webauthn()
	if err != nil {
		return PasskeyRequest{}, err
	}
	assertion, session, err := site.BeginDiscoverableLogin()
	if err != nil {
		return PasskeyRequest{}, fmt.Errorf("passkey login: %w", err)
	}
	return newPasskeyRequest(site, session, passkeyOwner{}, assertion.Response)
}

// webauthn sets the library up for o: the passkey must be one that logs in
// without a username, and must ask for a PIN, a fingerprint or the like, since
// it stands in for the password and the code.
func (o PasskeyOrigin) webauthn() (*webauthn.WebAuthn, error) {
	timeout := webauthn.TimeoutConfig{Timeout: PasskeyTimeout}
	site, err := webauthn.New(&webauthn.Config{
		RPID:                  o.host,
		RPDisplayName:         "Cobblestack",
		RPOrigins:             []string{o.origin},
		AttestationPreference: protocol.PreferNoAttestation,
		AuthenticatorSelection: protocol.AuthenticatorSelection{
			ResidentKey:        protocol.ResidentKeyRequirementRequired,
			RequireResidentKey: protocol.ResidentKeyRequired(),
			UserVerification:   protocol.VerificationRequired,
		},
		Timeouts: webauthn.TimeoutsConfig{Login: timeout, Registration: timeout},
	})
	if err != nil {
		return nil, fmt.Errorf("passkeys at %q: %w", o.origin, err)
	}
	return site, nil
}

func newPasskeyRequest(site *webauthn.WebAuthn, session *webauthn.SessionData, owner passkeyOwner, options any) (PasskeyRequest, error) {
	data, err := json.Marshal(options)
	if err != nil {
		return PasskeyRequest{}, fmt.Errorf("passkey options: %w", err)
	}
	return PasskeyRequest{Options: string(data), site: site, session: *session, owner: owner}, nil
}

// NewPasskeyAnswer is a browser's answer with a new passkey, not yet checked.
type NewPasskeyAnswer struct {
	parsed *protocol.ParsedCredentialCreationData
}

// ParseNewPasskey reads the JSON a browser answers NewPasskey with.
func ParseNewPasskey(data []byte) (NewPasskeyAnswer, error) {
	parsed, err := protocol.ParseCredentialCreationResponseBytes(data)
	if err != nil {
		return NewPasskeyAnswer{}, fmt.Errorf("%w: %v", ErrBadPasskey, err)
	}
	return NewPasskeyAnswer{parsed: parsed}, nil
}

// Challenge names the request a answers.
func (a NewPasskeyAnswer) Challenge() string { return a.parsed.Response.CollectedClientData.Challenge }

// CheckNew returns the passkey in answer, or ErrBadPasskey if it is no answer
// to r.
func (r PasskeyRequest) CheckNew(answer NewPasskeyAnswer) (Passkey, error) {
	c, err := r.site.CreateCredential(r.owner, r.session, answer.parsed)
	if err != nil {
		return Passkey{}, fmt.Errorf("%w: %v", ErrBadPasskey, err)
	}
	return Passkey{
		CredentialID: c.ID, PublicKey: c.PublicKey,
		Counter: c.Authenticator.SignCount, Synced: c.Flags.BackupEligible,
	}, nil
}

// PasskeyLoginAnswer is a browser's answer with a login, not yet checked.
type PasskeyLoginAnswer struct {
	parsed *protocol.ParsedCredentialAssertionData
}

// ParsePasskeyLogin reads the JSON a browser answers PasskeyLogin with.
func ParsePasskeyLogin(data []byte) (PasskeyLoginAnswer, error) {
	parsed, err := protocol.ParseCredentialRequestResponseBytes(data)
	if err != nil {
		return PasskeyLoginAnswer{}, fmt.Errorf("%w: %v", ErrBadPasskey, err)
	}
	return PasskeyLoginAnswer{parsed: parsed}, nil
}

// Challenge names the request a answers.
func (a PasskeyLoginAnswer) Challenge() string {
	return a.parsed.Response.CollectedClientData.Challenge
}

// CredentialID names the passkey that a claims to come from.
func (a PasskeyLoginAnswer) CredentialID() []byte { return a.parsed.RawID }

// CheckLogin checks that answer answers r and was signed with key, a passkey
// of user owner. It returns key's new counter. Anything else is ErrBadPasskey,
// also a counter that did not go up: then the passkey may have been copied.
func (r PasskeyRequest) CheckLogin(answer PasskeyLoginAnswer, owner int64, key Passkey) (uint32, error) {
	user := passkeyOwner{id: owner, passkeys: []webauthn.Credential{{
		ID: key.CredentialID, PublicKey: key.PublicKey,
		Flags:         webauthn.CredentialFlags{BackupEligible: key.Synced},
		Authenticator: webauthn.Authenticator{SignCount: key.Counter},
	}}}
	find := func(_, _ []byte) (webauthn.User, error) { return user, nil }
	_, c, err := r.site.ValidatePasskeyLogin(find, r.session, answer.parsed)
	if err != nil {
		return 0, fmt.Errorf("%w: %v", ErrBadPasskey, err)
	}
	if c.Authenticator.CloneWarning { // which the library only reports
		return 0, fmt.Errorf("%w: its counter did not go up", ErrBadPasskey)
	}
	return c.Authenticator.SignCount, nil
}

// passkeyOwner is a user as the library wants one.
type passkeyOwner struct {
	id       int64
	name     string
	passkeys []webauthn.Credential
}

// WebAuthnID is the user's id as an authenticator stores it and gives it back
// at a login.
func (o passkeyOwner) WebAuthnID() []byte { return passkeyUser(o.id) }

func (o passkeyOwner) WebAuthnName() string                       { return o.name }
func (o passkeyOwner) WebAuthnDisplayName() string                { return o.name }
func (o passkeyOwner) WebAuthnCredentials() []webauthn.Credential { return o.passkeys }

func passkeyUser(id int64) []byte { return binary.BigEndian.AppendUint64(nil, uint64(id)) }
