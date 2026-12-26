// Package authtest has a passkey authenticator in software, for tests: what a
// phone or a security key does, together with the browser in front of it.
package authtest

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"slices"
)

// The flags of authenticator data that matter here.
const (
	flagUserPresent    = 1 << 0
	flagUserVerified   = 1 << 2
	flagBackupEligible = 1 << 3
	flagBackedUp       = 1 << 4
	flagHasKey         = 1 << 6
)

// Authenticator holds one passkey. Its exported fields are what it tells the
// panel; a test changes them to make it lie.
type Authenticator struct {
	Origin       string // where the browser says the page is
	RPID         string // the host name the passkey is for; set by Create
	UserHandle   []byte // whose passkey it is; set by Create
	UserVerified bool   // it asked for a PIN or a fingerprint
	Synced       bool   // the passkey can be copied to other devices, and is
	Counter      uint32 // sent as it is; the test counts

	id  []byte
	key *ecdsa.PrivateKey
}

// New returns an honest authenticator without a passkey, in a browser at
// origin.
func New(origin string) *Authenticator {
	a := &Authenticator{Origin: origin, UserVerified: true, id: random(16)}
	a.NewKey()
	return a
}

// NewKey changes the private key, so that the passkey's next signature is
// made with another one than the panel knows.
func (a *Authenticator) NewKey() {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		panic(err) // only a broken Go could
	}
	a.key = key
}

// Create answers options, the JSON a page passes to
// navigator.credentials.create, with a new passkey.
func (a *Authenticator) Create(options string) ([]byte, error) {
	var o struct {
		Challenge string `json:"challenge"`
		RP        struct {
			ID string `json:"id"`
		} `json:"rp"`
		User struct {
			ID string `json:"id"`
		} `json:"user"`
	}
	if err := json.Unmarshal([]byte(options), &o); err != nil {
		return nil, fmt.Errorf("options: %w", err)
	}
	handle, err := base64.RawURLEncoding.DecodeString(o.User.ID)
	if err != nil {
		return nil, fmt.Errorf("user id: %w", err)
	}
	a.UserHandle = handle
	if a.RPID == "" {
		a.RPID = o.RP.ID
	}
	data, err := a.data(flagHasKey)
	if err != nil {
		return nil, err
	}
	// CBOR: {"fmt": "none", "attStmt": {}, "authData": data}.
	attestation := slices.Concat([]byte("\xa3\x63fmt\x64none\x67attStmt\xa0\x68authData\x59"),
		binary.BigEndian.AppendUint16(nil, uint16(len(data))), data)
	return a.answer(map[string]string{
		"clientDataJSON":    encode(a.clientData("webauthn.create", o.Challenge)),
		"attestationObject": encode(attestation),
	})
}

// Get answers options, the JSON a page passes to navigator.credentials.get,
// by signing with the passkey.
func (a *Authenticator) Get(options string) ([]byte, error) {
	var o struct {
		Challenge string `json:"challenge"`
	}
	if err := json.Unmarshal([]byte(options), &o); err != nil {
		return nil, fmt.Errorf("options: %w", err)
	}
	data, err := a.data(0)
	if err != nil {
		return nil, err
	}
	client := a.clientData("webauthn.get", o.Challenge)
	clientHash := sha256.Sum256(client)
	digest := sha256.Sum256(slices.Concat(data, clientHash[:]))
	signature, err := ecdsa.SignASN1(rand.Reader, a.key, digest[:])
	if err != nil {
		return nil, err
	}
	return a.answer(map[string]string{
		"clientDataJSON":    encode(client),
		"authenticatorData": encode(data),
		"signature":         encode(signature),
		"userHandle":        encode(a.UserHandle),
	})
}

// answer is the JSON of the browser's PublicKeyCredential.
func (a *Authenticator) answer(response map[string]string) ([]byte, error) {
	return json.Marshal(map[string]any{
		"id": encode(a.id), "rawId": encode(a.id), "type": "public-key",
		"clientExtensionResults": map[string]any{}, "response": response,
	})
}

func (a *Authenticator) clientData(ceremony, challenge string) []byte {
	return fmt.Appendf(nil, `{"type":%q,"challenge":%q,"origin":%q,"crossOrigin":false}`, ceremony, challenge, a.Origin)
}

// data is the authenticator data: the host name's hash, the flags, the
// counter and, with flagHasKey, the passkey's id and public key.
func (a *Authenticator) data(flags byte) ([]byte, error) {
	flags |= flagUserPresent
	if a.UserVerified {
		flags |= flagUserVerified
	}
	if a.Synced {
		flags |= flagBackupEligible | flagBackedUp
	}
	host := sha256.Sum256([]byte(a.RPID))
	data := binary.BigEndian.AppendUint32(append(host[:], flags), a.Counter)
	if flags&flagHasKey == 0 {
		return data, nil
	}
	point, err := a.key.PublicKey.Bytes() // 4, x, y
	if err != nil {
		return nil, err
	}
	data = append(data, make([]byte, 16)...) // no model
	data = binary.BigEndian.AppendUint16(data, uint16(len(a.id)))
	// COSE, in CBOR: {1: 2, 3: -7, -1: 1, -2: x, -3: y}.
	return slices.Concat(data, a.id, []byte("\xa5\x01\x02\x03\x26\x20\x01\x21\x58\x20"), point[1:33],
		[]byte("\x22\x58\x20"), point[33:]), nil
}

func encode(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func random(n int) []byte {
	b := make([]byte, n)
	_, _ = rand.Read(b) // never fails
	return b
}
