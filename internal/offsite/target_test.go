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

func TestParseSFTP(t *testing.T) {
	key, err := NewKey()
	if err != nil {
		t.Fatal(err)
	}
	type fields struct{ host, port, user, folder, secret string }
	good := fields{"nas.lan", "2222", "backup", "/srv/backups", "s3cret pass"}
	with := func(change func(*fields)) fields { f := good; change(&f); return f }
	target := Target{Kind: SFTP, Address: "nas.lan:2222", Folder: "/srv/backups", Username: "backup", Secret: "s3cret pass"}
	but := func(change func(*Target)) Target { t := target; change(&t); return t }
	tests := []struct {
		name    string
		give    fields
		want    Target
		wantErr error
	}{
		{name: "all good", give: good, want: target},
		{name: "spaces around", give: fields{" nas.lan ", " 2222 ", " backup ", " /srv/backups ", "s3cret pass"}, want: target},
		{name: "the usual port", give: with(func(f *fields) { f.port = "" }), want: but(func(t *Target) { t.Address = "nas.lan:22" })},
		{name: "IPv4", give: with(func(f *fields) { f.host = "192.0.2.7" }), want: but(func(t *Target) { t.Address = "192.0.2.7:2222" })},
		{name: "IPv6", give: with(func(f *fields) { f.host = "2001:db8::7" }), want: but(func(t *Target) { t.Address = "[2001:db8::7]:2222" })},
		{name: "cblstk's key", give: with(func(f *fields) { f.secret = key }), want: but(func(t *Target) { t.Secret = key })},
		{name: "a folder in the home folder", give: with(func(f *fields) { f.folder = "~/back ups/" }), want: but(func(t *Target) { t.Folder = "back ups" })},
		{name: "no host", give: with(func(f *fields) { f.host = "" }), wantErr: ErrHost},
		{name: "an address", give: with(func(f *fields) { f.host = "sftp://nas.lan" }), wantErr: ErrHost},
		{name: "a host with its port", give: with(func(f *fields) { f.host = "nas.lan:22" }), wantErr: ErrHost},
		{name: "a host with its user", give: with(func(f *fields) { f.host = "backup@nas.lan" }), wantErr: ErrHost},
		{name: "no number for a port", give: with(func(f *fields) { f.port = "ssh" }), wantErr: ErrHost},
		{name: "port 0", give: with(func(f *fields) { f.port = "0" }), wantErr: ErrHost},
		{name: "a port too high", give: with(func(f *fields) { f.port = "65536" }), wantErr: ErrHost},
		{name: "no user", give: with(func(f *fields) { f.user = "" }), wantErr: ErrLogin},
		{name: "a user of two lines", give: with(func(f *fields) { f.user = "a\nb" }), wantErr: ErrLogin},
		{name: "no folder", give: with(func(f *fields) { f.folder = " " }), wantErr: ErrFolder},
		{name: "a folder of two lines", give: with(func(f *fields) { f.folder = "a\nb" }), wantErr: ErrFolder},
		{name: "a folder too long", give: with(func(f *fields) { f.folder = strings.Repeat("x", 1025) }), wantErr: ErrFolder},
		{name: "someone's home folder", give: with(func(f *fields) { f.folder = "~pi/backups" }), wantErr: ErrFolder},
		{name: "no password", give: with(func(f *fields) { f.secret = "" }), want: but(func(t *Target) { t.Secret = "" })},
		{name: "a password of two lines", give: with(func(f *fields) { f.secret = "a\nb" }), wantErr: ErrLogin},
		{name: "a password too long", give: with(func(f *fields) { f.secret = strings.Repeat("x", maxSecret+1) }), wantErr: ErrLogin},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseSFTP(tt.give.host, tt.give.port, tt.give.user, tt.give.folder, tt.give.secret)
			if !errors.Is(err, tt.wantErr) || got != tt.want {
				t.Errorf("ParseSFTP = %#v, %v; want %#v, %v", got, err, tt.want, tt.wantErr)
			}
		})
	}
}

func TestParseWebDAV(t *testing.T) {
	target := func(address string) Target {
		return Target{Kind: WebDAV, Address: address, Username: "me too", Secret: "abcde-fghij"}
	}
	const cloud = "https://cloud.example/remote.php/dav/files/me%20too"
	tests := []struct {
		name, address, user, password string
		want                          Target
		wantErr                       error
	}{
		{name: "all good", address: cloud, user: "me too", password: "abcde-fghij", want: target(cloud)},
		{name: "spaces around", address: " " + cloud + "/ ", user: " me too ", password: " abcde-fghij ", want: target(cloud)},
		{name: "a folder with a space", address: cloud + "/back ups/", user: "me too", password: "abcde-fghij", want: target(cloud + "/back%20ups")},
		{name: "a server's root", address: "https://dav.example/", user: "me too", password: "abcde-fghij", want: target("https://dav.example")},
		{name: "on this machine", address: "http://localhost:8080/dav", user: "me too", password: "abcde-fghij", want: target("http://localhost:8080/dav")},
		{name: "no https", address: "http://cloud.example/remote.php/dav/files/me", user: "me", password: "x", wantErr: endpoint.ErrInvalid},
		{name: "a page of Nextcloud", address: "https://cloud.example/index.php/apps/files/files", user: "me", password: "x", wantErr: ErrWebDAV},
		{name: "another page of it", address: "https://cloud.example/apps/files/", user: "me", password: "x", wantErr: ErrWebDAV},
		{name: "its old address", address: "https://cloud.example/remote.php/webdav/", user: "me", password: "x", wantErr: ErrWebDAV},
		{name: "all of its WebDAV", address: "https://cloud.example/remote.php/dav", user: "me", password: "x", wantErr: ErrWebDAV},
		{name: "a query", address: "https://dav.example/?dir=x", user: "me", password: "x", wantErr: ErrWebDAV},
		{name: "a user in it", address: "https://me:x@dav.example/", user: "me", password: "x", wantErr: ErrWebDAV},
		{name: "a way up", address: "https://dav.example/a/../b", user: "me", password: "x", wantErr: ErrWebDAV},
		{name: "no user", address: cloud, password: "x", wantErr: ErrLogin},
		{name: "a user with a colon", address: cloud, user: "a:b", password: "x", wantErr: ErrLogin},
		{name: "a user of two lines", address: cloud, user: "a\nb", password: "x", wantErr: ErrLogin},
		{name: "no password", address: cloud, user: "me", password: " ", wantErr: ErrLogin},
		{name: "a password too long", address: cloud, user: "me", password: strings.Repeat("x", maxSecret+1), wantErr: ErrLogin},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseWebDAV(tt.address, tt.user, tt.password)
			if !errors.Is(err, tt.wantErr) || got != tt.want {
				t.Errorf("ParseWebDAV = %#v, %v; want %#v, %v", got, err, tt.want, tt.wantErr)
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
	target = Target{Kind: SFTP, Address: "nas.lan:22", Folder: "backups", Username: "backup", Secret: "s3cret"}
	if got := fmt.Sprintf("%v", target); got != "backups at nas.lan:22" {
		t.Errorf("printed, it is %q", got)
	}
	target = Target{Kind: WebDAV, Address: "https://cloud.example/remote.php/dav/files/me", Username: "me", Secret: "s3cret"}
	if got := fmt.Sprintf("%v", target); got != "https://cloud.example/remote.php/dav/files/me" {
		t.Errorf("printed, it is %q", got)
	}
}
