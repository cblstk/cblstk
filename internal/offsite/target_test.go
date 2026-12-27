package offsite

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"git.h0stb3rry.org/cblstk/cblstk/internal/endpoint"
)

func TestParseS3(t *testing.T) {
	type fields struct{ address, region, bucket, key, secret string }
	good := fields{"https://s3.example", "garage", "my-backups", "GK31c2", "b892/+="}
	with := func(change func(*fields)) fields { f := good; change(&f); return f }
	want := Target{Kind: S3, Address: "https://s3.example", Region: "garage", Folder: "my-backups", Username: "GK31c2", Secret: "b892/+="}
	local := want
	local.Address = "http://127.0.0.1:3900"
	tests := []struct {
		name    string
		give    fields
		want    Target
		wantErr error
	}{
		{name: "all good", give: good, want: want},
		{name: "spaces around", give: fields{" https://s3.example ", " garage ", " my-backups ", " GK31c2 ", " b892/+= "}, want: want},
		{name: "a slash at the end", give: with(func(f *fields) { f.address += "/" }), want: want},
		{name: "on this machine", give: with(func(f *fields) { f.address = "http://127.0.0.1:3900" }), want: local},
		{name: "no https", give: with(func(f *fields) { f.address = "http://s3.example" }), wantErr: endpoint.ErrInvalid},
		{name: "with the bucket", give: with(func(f *fields) { f.address += "/my-backups" }), wantErr: ErrS3Address},
		{name: "with a query", give: with(func(f *fields) { f.address += "?x=1" }), wantErr: ErrS3Address},
		{name: "with a user", give: with(func(f *fields) { f.address = "https://a:b@s3.example" }), wantErr: ErrS3Address},
		{name: "no region", give: with(func(f *fields) { f.region = "" }), wantErr: ErrRegion},
		{name: "a region with a slash", give: with(func(f *fields) { f.region = "eu/west" }), wantErr: ErrRegion},
		{name: "no bucket", give: with(func(f *fields) { f.bucket = "" }), wantErr: ErrBucket},
		{name: "a folder in the bucket", give: with(func(f *fields) { f.bucket = "my/backups" }), wantErr: ErrBucket},
		{name: "dots for a bucket", give: with(func(f *fields) { f.bucket = "..." }), wantErr: ErrBucket},
		{name: "no key", give: with(func(f *fields) { f.key = "" }), wantErr: ErrKey},
		{name: "a key of two lines", give: with(func(f *fields) { f.key = "a\r\nb" }), wantErr: ErrKey},
		{name: "a key with a comma", give: with(func(f *fields) { f.key = "a,b" }), wantErr: ErrKey},
		{name: "no secret", give: with(func(f *fields) { f.secret = " " }), wantErr: ErrKey},
		{name: "a secret too long", give: with(func(f *fields) { f.secret = strings.Repeat("x", maxSecret+1) }), wantErr: ErrKey},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseS3(tt.give.address, tt.give.region, tt.give.bucket, tt.give.key, tt.give.secret)
			if !errors.Is(err, tt.wantErr) || got != tt.want {
				t.Errorf("ParseS3 = %#v, %v; want %#v, %v", got, err, tt.want, tt.wantErr)
			}
		})
	}
}

// What is printed of a target ends up on pages and in the log.
func TestTargetShowsNoSecret(t *testing.T) {
	target := Target{Kind: S3, Address: "https://s3.example", Region: "garage", Folder: "my-backups", Username: "GKs3cret", Secret: "s3cret"}
	if got := fmt.Sprintf("%v, %+v, %s", target, target, target); got != "my-backups at s3.example, my-backups at s3.example, my-backups at s3.example" {
		t.Errorf("printed, it is %q", got)
	}
}
