package alert

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/endpoint"
)

func unb64(t testing.TB, s string) []byte {
	t.Helper()
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// The example in RFC 8291, section 5, with the keys in its appendix A.
func TestEncryptAsInTheRFC(t *testing.T) {
	sender, err := ecdh.P256().NewPrivateKey(unb64(t, "yfWPiYE-n46HLnH0KqZOF1fJJU3MYrct3AELtAQ-oRw"))
	if err != nil {
		t.Fatal(err)
	}
	b := Browser{
		Key:  unb64(t, "BCVxsr7N_eNgVRqvHtD0zTZsEc6-VV-JvLexhqUzORcxaOzi6-AYWXvTBHm4bjyPjs7Vd8pZGH6SRpkNtoIAiw4"),
		Auth: unb64(t, "BTBZMqHH6r4Tts7J_aSIgg"),
	}
	got, err := b.encrypt([]byte("When I grow up, I want to be a watermelon"), sender, unb64(t, "DGv6ra1nlYgDCS1FRnbzlw"))
	want := "DGv6ra1nlYgDCS1FRnbzlwAAEABBBP4z9KsN6nGRTbVYI_c7VJSPQTBtkgcy27ml" +
		"mlMoZIIgDll6e3vCYLocInmYWAmS6TlzAC8wEqKK6PBru3jl7A_yl95bQpu6cVPT" +
		"pK4Mqgkf1CXztLVBSt2Ks3oZwbuwXPXLWyouBWLVWGNWQexSgSxsj_Qulcy4a-fN"
	if b64 := base64.RawURLEncoding.EncodeToString(got); err != nil || b64 != want {
		t.Errorf("encrypt = %s, %v\nwant %s", b64, err, want)
	}
}

// aBrowser is a browser with the keys that it keeps to itself.
type aBrowser struct {
	Browser
	private *ecdh.PrivateKey
}

func newBrowser(t testing.TB, endpoint string) aBrowser {
	t.Helper()
	private, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	auth := make([]byte, 16)
	_, _ = rand.Read(auth)
	return aBrowser{Browser{Address: endpoint, Key: private.PublicKey().Bytes(), Auth: auth}, private}
}

// decrypt reads a notification as the browser does.
func (b aBrowser) decrypt(t testing.TB, body []byte) string {
	t.Helper()
	if len(body) < 86 {
		t.Fatalf("a body of %d bytes", len(body))
	}
	salt, senderKey := body[:16], body[21:86]
	sender, err := ecdh.P256().NewPublicKey(senderKey)
	if err != nil {
		t.Fatal(err)
	}
	shared, err := b.private.ECDH(sender)
	if err != nil {
		t.Fatal(err)
	}
	derive := func(secret, salt []byte, info string, n int) []byte {
		out, err := hkdf.Key(sha256.New, secret, salt, info, n)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	ikm := derive(shared, b.Auth, "WebPush: info\x00"+string(b.Key)+string(senderKey), 32)
	block, err := aes.NewCipher(derive(ikm, salt, "Content-Encoding: aes128gcm\x00", 16))
	if err != nil {
		t.Fatal(err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := aead.Open(nil, derive(ikm, salt, "Content-Encoding: nonce\x00", 12), body[86:], nil)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSuffix(string(plain), "\x02")
}

func newKey(t testing.TB) PushKey {
	t.Helper()
	key, err := NewPushKey()
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func TestSendPush(t *testing.T) {
	key, browser := newKey(t), newBrowser(t, "https://push.example:8443/s3cret?x=1")
	var bodies []string
	c := receiver(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.String() != browser.Address {
			t.Errorf("got %s %s", r.Method, r.URL)
		}
		for name, want := range map[string]string{"Content-Encoding": "aes128gcm", "Ttl": "86400", "Urgency": "high"} {
			if got := r.Header.Get(name); got != want {
				t.Errorf("%s is %q, want %q", name, got, want)
			}
		}
		checkVAPID(t, r.Header.Get("Authorization"), key.Public())
		body, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(body))
		var got map[string]string
		if err := json.Unmarshal([]byte(browser.decrypt(t, body)), &got); err != nil {
			t.Error(err)
		}
		if want := map[string]string{"title": "cblstk", "text": "süd crashed with exit code 1."}; !reflect.DeepEqual(got, want) {
			t.Errorf("got %v, want %v", got, want)
		}
		w.WriteHeader(http.StatusCreated)
	}).client()
	for range 2 {
		if err := c.Send(t.Context(), browser.With(key), crash()); err != nil {
			t.Fatal(err)
		}
	}
	if len(bodies) != 2 || bodies[0][:86] == bodies[1][:86] {
		t.Errorf("%d requests, or two with the same salt and key", len(bodies))
	}
}

// checkVAPID checks the header that tells a push service who sends.
func checkVAPID(t *testing.T, header, public string) {
	t.Helper()
	token, ok := strings.CutPrefix(header, "vapid t=")
	token, k, found := strings.Cut(token, ", k=")
	parts := strings.Split(token, ".")
	if !ok || !found || k != public || len(parts) != 3 {
		t.Fatalf("Authorization = %q", header)
	}
	point, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), unb64(t, k))
	if err != nil {
		t.Fatal(err)
	}
	signature, hash := unb64(t, parts[2]), sha256.Sum256([]byte(parts[0]+"."+parts[1]))
	if len(signature) != 64 || !ecdsa.Verify(point, hash[:], new(big.Int).SetBytes(signature[:32]), new(big.Int).SetBytes(signature[32:])) {
		t.Error("the token's signature is wrong")
	}
	var head struct{ Typ, Alg string }
	var claims struct {
		Aud, Sub string
		Exp      int64
	}
	if err := errors.Join(json.Unmarshal(unb64(t, parts[0]), &head), json.Unmarshal(unb64(t, parts[1]), &claims)); err != nil {
		t.Fatal(err)
	}
	left := time.Until(time.Unix(claims.Exp, 0))
	if head.Typ != "JWT" || head.Alg != "ES256" || claims.Aud != "https://push.example:8443" || !strings.HasPrefix(claims.Sub, "https://") || left < time.Hour || left > 24*time.Hour {
		t.Errorf("the token says %+v %+v, for %v more", head, claims, left)
	}
}

func TestPushRefused(t *testing.T) {
	for _, tt := range []struct {
		name     string
		give     http.HandlerFunc
		wantGone bool
		want     string
	}{
		{name: "gone", give: status(http.StatusGone), wantGone: true, want: ErrGone.Error()},
		{name: "not found", give: status(http.StatusNotFound), wantGone: true, want: ErrGone.Error()},
		{name: "Apple's reason", give: telegramSays(403, `{"reason":"BadJwtToken"}`), want: "403 BadJwtToken"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			c, came := answers(t, tt.give)
			err := c.Send(t.Context(), newBrowser(t, "https://push.example/s3cret").With(newKey(t)), crash())
			if errors.Is(err, ErrGone) != tt.wantGone || errText(err) != tt.want || len(*came) != 1 {
				t.Errorf("Send = %v after %d requests, want %s", err, len(*came), tt.want)
			}
		})
	}
}

func TestParseBrowser(t *testing.T) {
	b := newBrowser(t, "https://push.example/s3cret")
	b64 := base64.RawURLEncoding.EncodeToString
	give := func(endpoint, key, auth string) string {
		return `{"endpoint":"` + endpoint + `","expirationTime":null,"keys":{"p256dh":"` + key + `","auth":"` + auth + `"}}`
	}
	good := give(b.Address, b64(b.Key), b64(b.Auth))
	got, err := ParseBrowser(good)
	if err != nil || !reflect.DeepEqual(got, b.Browser) {
		t.Fatalf("ParseBrowser = %v, %v", got, err)
	}
	if s := got.With(newKey(t)).String(); s != "push.example" {
		t.Errorf("String = %q, want the host alone", s)
	}
	offCurve := append([]byte{4}, make([]byte, 64)...)
	for name, give := range map[string]string{
		"nothing": "", "no JSON": "x", "no keys": `{"endpoint":"https://push.example/"}`, "a second value": good + good,
		"http":              give("http://push.example/", b64(b.Key), b64(b.Auth)),
		"http on loopback":  give("http://localhost/", b64(b.Key), b64(b.Auth)),
		"no point":          give(b.Address, b64(offCurve), b64(b.Auth)),
		"a short key":       give(b.Address, b64(b.Key[:64]), b64(b.Auth)),
		"a short secret":    give(b.Address, b64(b.Key), b64(b.Auth[:15])),
		"a long secret":     give(b.Address, b64(b.Key), b64(append(b.Auth, 1))),
		"not base64url":     give(b.Address, b64(b.Key), "!"),
		"too long a string": give("https://push.example/"+strings.Repeat("x", endpoint.MaxLen), b64(b.Key), b64(b.Auth)),
	} {
		if got, err := ParseBrowser(give); !errors.Is(err, ErrBrowser) || !reflect.DeepEqual(got, Browser{}) {
			t.Errorf("%s: %v, %v; want ErrBrowser", name, got, err)
		}
	}
}

func TestPushKey(t *testing.T) {
	key := newKey(t)
	again, err := ParsePushKey(key.Bytes())
	if err != nil || len(key.Bytes()) != 32 || again.Public() != key.Public() || len(unb64(t, key.Public())) != 65 {
		t.Errorf("ParsePushKey = %v, %v; want the same key", again.Public(), err)
	}
	if _, err := ParsePushKey(make([]byte, 32)); err == nil {
		t.Error("a key of zeros was taken")
	}
	if newKey(t).Public() == key.Public() {
		t.Error("two new keys are the same")
	}
}
