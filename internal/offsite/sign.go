package offsite

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
)

// sign adds what S3 wants to know that r comes from t's user and is as they
// sent it: version 4 of AWS's signatures. It covers r's method, its address,
// which must be written as escape and escapeQuery do, body, and every header
// that r has by now.
func (t Target) sign(r *http.Request, body []byte, now time.Time) {
	hash := sha256.Sum256(body)
	at := now.UTC().Format("20060102T150405Z")
	r.Header.Set("X-Amz-Date", at)
	r.Header.Set("X-Amz-Content-Sha256", hex.EncodeToString(hash[:]))

	headers := map[string]string{"host": r.URL.Host}
	for name := range r.Header {
		headers[strings.ToLower(name)] = strings.TrimSpace(r.Header.Get(name))
	}
	names := slices.Sorted(maps.Keys(headers))
	signed := strings.Join(names, ";")
	var canonical strings.Builder
	canonical.WriteString(r.Method + "\n" + r.URL.EscapedPath() + "\n" + r.URL.RawQuery + "\n")
	for _, name := range names {
		canonical.WriteString(name + ":" + headers[name] + "\n")
	}
	canonical.WriteString("\n" + signed + "\n" + hex.EncodeToString(hash[:]))

	day := at[:len("20060102")]
	scope := day + "/" + t.Region + "/s3/aws4_request"
	request := sha256.Sum256([]byte(canonical.String()))
	key := []byte("AWS4" + t.Secret)
	for _, part := range []string{day, t.Region, "s3", "aws4_request"} {
		key = sum(key, part)
	}
	signature := sum(key, "AWS4-HMAC-SHA256\n"+at+"\n"+scope+"\n"+hex.EncodeToString(request[:]))
	r.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential="+t.Username+"/"+scope+
		",SignedHeaders="+signed+",Signature="+hex.EncodeToString(signature))
}

func sum(key []byte, message string) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(message))
	return mac.Sum(nil)
}

// escape writes a file's name as S3 signs it: every byte but letters, digits,
// "-._~" and the slashes as %XX.
func escape(name string) string {
	return strings.ReplaceAll(escapeQuery(url.QueryEscape(name)), "%2F", "/")
}

// escapeQuery writes an encoded query as S3 signs it: a space isn't a plus.
func escapeQuery(encoded string) string { return strings.ReplaceAll(encoded, "+", "%20") }
