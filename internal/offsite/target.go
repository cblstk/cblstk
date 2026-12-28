package offsite

import (
	"errors"
	"net/url"
	"regexp"
	"strings"

	"git.h0stb3rry.org/cblstk/cblstk/internal/endpoint"
)

const maxSecret = 255 // bytes

// Errors of what an admin typed in, besides endpoint.ErrInvalid.
var (
	ErrS3Address = errors.New("invalid address: only the service's own, such as https://s3.example.com, without the bucket")
	ErrRegion    = errors.New("invalid region")
	ErrBucket    = errors.New("invalid bucket: only its name")
	ErrKey       = errors.New("invalid key or secret")
)

// Kind is what kind of storage a Target is.
type Kind string

// The kinds.
const S3 Kind = "s3"

// Target is storage, and all that is needed to use it: ParseS3 makes one.
type Target struct {
	Kind     Kind
	Address  string // of an S3 service, without the bucket
	Region   string
	Folder   string // S3's bucket
	Username string // S3's access key
	Secret   string
}

// String is what may be shown of t, in pages, logs and error messages.
func (t Target) String() string { return t.Folder + " at " + t.host() }

// host is the host in t's address, which was parsed before.
func (t Target) host() string {
	u, err := url.Parse(t.Address)
	if err != nil {
		return ""
	}
	return u.Host
}

// These are wider than what S3 itself allows, for the services that are like it.
// The region and the key end up in a header that has slashes and commas of its
// own.
var (
	s3Region = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	s3Bucket = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{1,61}[A-Za-z0-9]$`)
	s3Key    = regexp.MustCompile(`^[A-Za-z0-9._@+-]{1,128}$`)
	s3Secret = regexp.MustCompile(`^[!-~]+$`)
)

// ParseS3 returns the target for a bucket of the S3 service at address.
func ParseS3(address, region, bucket, key, secret string) (Target, error) {
	u, err := endpoint.Parse(address)
	if err != nil {
		return Target{}, err
	}
	t := Target{
		Kind: S3, Address: u.Scheme + "://" + u.Host, Region: strings.TrimSpace(region),
		Folder: strings.TrimSpace(bucket), Username: strings.TrimSpace(key), Secret: strings.TrimSpace(secret),
	}
	switch {
	case strings.TrimSuffix(u.String(), "/") != t.Address:
		return Target{}, ErrS3Address
	case !s3Region.MatchString(t.Region):
		return Target{}, ErrRegion
	case !s3Bucket.MatchString(t.Folder):
		return Target{}, ErrBucket
	case !s3Key.MatchString(t.Username) || len(t.Secret) > maxSecret || !s3Secret.MatchString(t.Secret):
		return Target{}, ErrKey
	}
	return t, nil
}
