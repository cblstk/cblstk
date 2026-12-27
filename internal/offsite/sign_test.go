package offsite

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

// The examples of AWS's own documentation: "Signature Calculations for the
// Authorization Header: Transferring Payload in a Single Chunk".
func TestSignAsAWSDoes(t *testing.T) {
	const signed = "AWS4-HMAC-SHA256 Credential=AKIAIOSFODNN7EXAMPLE/20130524/us-east-1/s3/aws4_request,SignedHeaders="
	at := time.Date(2013, 5, 24, 0, 0, 0, 0, time.UTC)
	tests := []struct {
		name, method, url, body string
		header                  map[string]string
		want                    string
	}{
		{name: "get a file", method: "GET", url: "https://examplebucket.s3.amazonaws.com/test.txt", header: map[string]string{"Range": "bytes=0-9"},
			want: "host;range;x-amz-content-sha256;x-amz-date,Signature=f0e8bdb87c964420e857bd35b5d6ed310bd44f0170aba48dd91039c6036bdb41"},
		{name: "put a file", method: "PUT", url: "https://examplebucket.s3.amazonaws.com/test%24file.text", body: "Welcome to Amazon S3.",
			header: map[string]string{"Date": "Fri, 24 May 2013 00:00:00 GMT", "X-Amz-Storage-Class": "REDUCED_REDUNDANCY"},
			want:   "date;host;x-amz-content-sha256;x-amz-date;x-amz-storage-class,Signature=98ad721746da40c64f1a55b78f14c238d841ea1380cd77a1b5971af0ece108bd"},
		{name: "a query without a value", method: "GET", url: "https://examplebucket.s3.amazonaws.com/?lifecycle=",
			want: "host;x-amz-content-sha256;x-amz-date,Signature=fea454ca298b7da1c68078a5d1bdbfbbe0d65c699e0f91ac7a200a0136783543"},
		{name: "a list", method: "GET", url: "https://examplebucket.s3.amazonaws.com/?max-keys=2&prefix=J",
			want: "host;x-amz-content-sha256;x-amz-date,Signature=34b48302e7b5fa45bde8084f4b7868a86f0a534bc59db6670ed5711ef69dc6f7"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r, err := http.NewRequest(tt.method, tt.url, strings.NewReader(tt.body))
			if err != nil {
				t.Fatal(err)
			}
			for name, value := range tt.header {
				r.Header.Set(name, value)
			}
			target := Target{Region: "us-east-1", Username: "AKIAIOSFODNN7EXAMPLE", Secret: "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY"}
			target.sign(r, []byte(tt.body), at)
			if got := r.Header.Get("Authorization"); got != signed+tt.want {
				t.Errorf("got  %s\nwant %s", got, signed+tt.want)
			}
		})
	}
}
