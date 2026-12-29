package offsite

import (
	"cmp"
	"errors"
	"net"
	"net/netip"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"git.h0stb3rry.org/cblstk/cblstk/internal/endpoint"
)

const (
	maxSecret     = 255 // bytes, but for a key of NewKey
	maxFolderName = 1024
)

// Errors of what an admin typed in, besides endpoint.ErrInvalid.
var (
	ErrS3Address = errors.New("invalid address: only the service's own, such as https://s3.example.com, without the bucket")
	ErrRegion    = errors.New("invalid region")
	ErrBucket    = errors.New("invalid bucket: only its name")
	ErrKey       = errors.New("invalid key or secret")
	ErrHost      = errors.New("invalid host or port: only a name or an IP address, and a number")
	ErrFolder    = errors.New("invalid folder: such as backups, in the user's home folder, or /srv/backups")
	ErrWebDAV    = errors.New("invalid address: the one for WebDAV, such as https://cloud.example.com/remote.php/dav/files/name")
	ErrLogin     = errors.New("invalid user or password")
)

// Kind is what kind of storage a Target is.
type Kind string

// The kinds.
const (
	S3     Kind = "s3"
	SFTP   Kind = "sftp"
	WebDAV Kind = "webdav"
)

// Target is storage, and all that is needed to use it: ParseS3, ParseSFTP
// and ParseWebDAV make one.
type Target struct {
	Kind     Kind
	Address  string // of an S3 service, without the bucket; host:port for SFTP; WebDAV's, with the folder
	Region   string // S3's
	Folder   string // S3's bucket; "" for WebDAV
	Username string // S3's access key
	Secret   string // for SFTP a password, or a key of NewKey
	HostKey  string // what an SFTP machine must show, of Client.HostKey, once an admin has confirmed it
}

// String is what may be shown of t, in pages, logs and error messages.
func (t Target) String() string {
	switch t.Kind {
	case WebDAV:
		return t.Address
	case SFTP:
		return t.Folder + " at " + t.Address
	}
	_, host, _ := strings.Cut(t.Address, "://")
	return t.Folder + " at " + host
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

var (
	hostname = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9._-]{0,251}[A-Za-z0-9.])?$`)
	sshUser  = regexp.MustCompile(`^[!-~]{1,128}$`)
)

// ParseSFTP returns the target for a folder on the machine host, but for its
// HostKey, which Client.HostKey asks it for. An empty port is the usual one. An
// empty secret is for the caller to replace with a key of NewKey.
func ParseSFTP(host, port, user, folder, secret string) (Target, error) {
	address, err := sshAddress(strings.TrimSpace(host), cmp.Or(strings.TrimSpace(port), "22"))
	if err != nil {
		return Target{}, err
	}
	t := Target{Kind: SFTP, Address: address, Username: strings.TrimSpace(user), Secret: secret}
	// SFTP begins in the home folder and has no other way to say so.
	folder = strings.TrimPrefix(strings.TrimSpace(folder), "~/")
	switch {
	case folder == "" || len(folder) > maxFolderName || !oneLine(folder) || folder[0] == '~':
		return Target{}, ErrFolder
	case !sshUser.MatchString(t.Username) || !IsKey(secret) && !short(secret):
		return Target{}, ErrLogin
	}
	t.Folder = path.Clean(folder)
	return t, nil
}

// sshAddress joins host, a name or an IP address, and port.
func sshAddress(host, port string) (string, error) {
	number, err := strconv.ParseUint(port, 10, 16)
	_, notIP := netip.ParseAddr(host)
	if err != nil || number == 0 || notIP != nil && !hostname.MatchString(host) {
		return "", ErrHost
	}
	return net.JoinHostPort(host, strconv.FormatUint(number, 10)), nil
}

// short reports whether s, a user or a password, is one line and not too long.
func short(s string) bool { return len(s) <= maxSecret && oneLine(s) }

func oneLine(s string) bool {
	return utf8.ValidString(s) && !strings.ContainsFunc(s, unicode.IsControl)
}

// IsKey reports whether secret is a key, such as NewKey's, and no password.
func IsKey(secret string) bool {
	_, err := PublicLine(secret)
	return err == nil
}

// notWebDAV is what people take for the address of a Nextcloud's WebDAV: its
// pages, and an older address that takes no chunks.
var notWebDAV = regexp.MustCompile(`/index\.php(/|$)|/apps/files(/|$)|/remote\.php(/webdav(/.*)?|/dav(/files)?)?$`)

// ParseWebDAV returns the target for the folder at address, on a Nextcloud or
// another WebDAV server.
func ParseWebDAV(address, user, password string) (Target, error) {
	u, err := endpoint.Parse(address)
	if err != nil {
		return Target{}, err
	}
	if !isWebDAV(u) {
		return Target{}, ErrWebDAV
	}
	folder := strings.TrimSuffix(u.EscapedPath(), "/")
	t := Target{Kind: WebDAV, Address: u.Scheme + "://" + u.Host + folder, Username: strings.TrimSpace(user), Secret: strings.TrimSpace(password)}
	if t.Username == "" || !short(t.Username) || strings.Contains(t.Username, ":") || t.Secret == "" || !short(t.Secret) {
		return Target{}, ErrLogin
	}
	return t, nil
}

// isWebDAV reports whether u can be the address of a folder there.
func isWebDAV(u *url.URL) bool {
	folder := strings.TrimSuffix(u.Path, "/")
	return u.User == nil && u.RawQuery == "" && !notWebDAV.MatchString(strings.TrimSuffix(u.EscapedPath(), "/")) &&
		(folder == "" || path.Clean(u.Path) == folder)
}
