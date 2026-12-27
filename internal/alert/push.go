package alert

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/endpoint"
	"git.h0stb3rry.org/cblstk/cblstk/internal/version"
)

const (
	pushTTL    = 24 * time.Hour // how long a push service keeps a notification for a browser that is off
	tokenLife  = 12 * time.Hour // the standard allows 24 hours
	recordSize = 4096           // bytes, of the only record; a push service need not take more
	authSize   = 16             // bytes, of a browser's secret
)

var (
	// ErrBrowser means that something is no browser's subscription.
	ErrBrowser = errors.New("the browser did not say where to send notifications")
	// ErrGone means that a browser takes no more notifications, ever.
	ErrGone = errors.New("the browser takes no more notifications")
)

// Browser is where a browser gets notifications, through the push service of
// whoever makes it, which can't read them. ParseBrowser makes one.
type Browser struct {
	Address string // at the push service; whoever knows it could try to send there
	Key     []byte // the browser's public key, a point on P-256
	Auth    []byte // a secret that only the browser and the panel know
}

// ParseBrowser reads what PushSubscription.toJSON gives in a browser.
func ParseBrowser(subscription string) (Browser, error) {
	var s struct {
		Endpoint string `json:"endpoint"`
		Keys     struct {
			P256dh string `json:"p256dh"`
			Auth   string `json:"auth"`
		} `json:"keys"`
	}
	if err := json.Unmarshal([]byte(subscription), &s); err != nil {
		return Browser{}, ErrBrowser
	}
	u, err := endpoint.Parse(s.Endpoint)
	if err != nil || u.Scheme != "https" {
		return Browser{}, ErrBrowser
	}
	key, keyErr := base64.RawURLEncoding.DecodeString(s.Keys.P256dh)
	auth, authErr := base64.RawURLEncoding.DecodeString(s.Keys.Auth)
	_, pointErr := ecdh.P256().NewPublicKey(key)
	if errors.Join(keyErr, authErr, pointErr) != nil || len(auth) != authSize {
		return Browser{}, ErrBrowser
	}
	return Browser{Address: u.String(), Key: key, Auth: auth}, nil
}

// String is what may be shown of b: the push service's host.
func (b Browser) String() string { return host(b.Address) }

// With is b as a Receiver of what key signs, which must be the key that b
// subscribed with.
func (b Browser) With(key PushKey) Receiver { return signed{Browser: b, key: key} }

// PushKey tells push services that notifications come from the panel that a
// browser has subscribed to. NewPushKey and ParsePushKey make one.
type PushKey struct {
	private *ecdsa.PrivateKey
}

// NewPushKey returns a new key.
func NewPushKey() (PushKey, error) {
	private, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	return PushKey{private: private}, err
}

// ParsePushKey reads what Bytes returned.
func ParsePushKey(raw []byte) (PushKey, error) {
	private, err := ecdsa.ParseRawPrivateKey(elliptic.P256(), raw)
	return PushKey{private: private}, err
}

// Bytes is k, to store it.
func (k PushKey) Bytes() []byte {
	raw, _ := k.private.Bytes() // only another curve is an error
	return raw
}

// Public is the public half, as a browser wants it to subscribe.
func (k PushKey) Public() string {
	point, _ := k.private.PublicKey.Bytes() // as above
	return base64.RawURLEncoding.EncodeToString(point)
}

// authorization is the header that proves to the push service at address, until
// a while after now, who sends (RFC 8292).
func (k PushKey) authorization(address *url.URL, now time.Time) (string, error) {
	claims, err := json.Marshal(map[string]any{
		"aud": address.Scheme + "://" + address.Host, "exp": now.Add(tokenLife).Unix(), "sub": version.Homepage,
	})
	if err != nil {
		return "", err
	}
	b64 := base64.RawURLEncoding.EncodeToString
	token := b64([]byte(`{"typ":"JWT","alg":"ES256"}`)) + "." + b64(claims)
	hash := sha256.Sum256([]byte(token))
	r, s, err := ecdsa.Sign(rand.Reader, k.private, hash[:])
	if err != nil {
		return "", err
	}
	signature := make([]byte, 64)
	r.FillBytes(signature[:32])
	s.FillBytes(signature[32:])
	return "vapid t=" + token + "." + b64(signature) + ", k=" + k.Public(), nil
}

// signed is a browser with the key for it.
type signed struct {
	Browser
	key PushKey
}

func (s signed) send(ctx context.Context, c *Client, m Message) error {
	text, err := json.Marshal(map[string]string{"title": title, "text": m.Text()})
	if err != nil {
		return err
	}
	body, err := s.seal(text)
	if err != nil {
		return err
	}
	u, err := url.Parse(s.Address)
	if err != nil {
		return ErrBrowser
	}
	authorization, err := s.key.authorization(u, time.Now())
	if err != nil {
		return err
	}
	err = c.post(ctx, s.Address, http.Header{
		"Authorization": {authorization}, "Content-Encoding": {"aes128gcm"},
		"Ttl": {fmt.Sprintf("%.0f", pushTTL.Seconds())}, "Urgency": {"high"},
	}, body, nil)
	if r, ok := errors.AsType[refusal](err); ok && (r.status == http.StatusNotFound || r.status == http.StatusGone) {
		return ErrGone
	}
	return err
}

// seal encrypts text for b alone, with a key and salt that nothing else gets.
func (b Browser) seal(text []byte) ([]byte, error) {
	sender, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	salt := make([]byte, 16)
	_, _ = rand.Read(salt) // never fails
	return b.encrypt(text, sender, salt)
}

// encrypt encrypts text for b alone (RFC 8291). sender and salt must be new for
// each text.
func (b Browser) encrypt(text []byte, sender *ecdh.PrivateKey, salt []byte) ([]byte, error) {
	key, err := ecdh.P256().NewPublicKey(b.Key)
	if err != nil {
		return nil, err
	}
	shared, err := sender.ECDH(key)
	if err != nil {
		return nil, err
	}
	from := sender.PublicKey().Bytes()
	secret, err := hkdf.Key(sha256.New, shared, b.Auth, "WebPush: info\x00"+string(b.Key)+string(from), 32)
	if err != nil {
		return nil, err
	}
	contentKey, keyErr := hkdf.Key(sha256.New, secret, salt, "Content-Encoding: aes128gcm\x00", 16)
	nonce, nonceErr := hkdf.Key(sha256.New, secret, salt, "Content-Encoding: nonce\x00", 12)
	if err := errors.Join(keyErr, nonceErr); err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(contentKey)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	head := binary.BigEndian.AppendUint32(append([]byte{}, salt...), recordSize)
	head = append(append(head, byte(len(from))), from...)
	const last = 2 // ends the text of the last record
	return aead.Seal(head, nonce, append(append([]byte{}, text...), last), nil), nil
}
