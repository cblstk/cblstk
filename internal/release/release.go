package release

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"git.h0stb3rry.org/cblstk/cblstk/internal/metadata"
)

// repository is where the releases are on GitHub, as in deploy/install.sh.
const repository = "cblstk/cblstk"

// maxVersion is how long a version can be, in bytes: "v", three numbers of
// ten digits and two dots.
const maxVersion = 33

// ErrInvalid is Parse's error.
var ErrInvalid = errors.New("not a release's version, such as v0.7.3")

// Version is the version of a release: three plain numbers and nothing else,
// so that it can go into a command as it is. The zero Version is no release.
type Version struct {
	major, minor, patch uint32
}

// Parse reads a version exactly as String writes it. A prerelease, a build
// between two releases and one with uncommitted changes have none.
func Parse(s string) (Version, error) {
	if len(s) > maxVersion {
		return Version{}, fmt.Errorf("%w: %d bytes", ErrInvalid, len(s))
	}
	var n [3]uint32
	parts := strings.Split(strings.TrimPrefix(s, "v"), ".")
	for i := range min(len(n), len(parts)) {
		part, _ := strconv.ParseUint(parts[i], 10, 32) // what is no number isn't written back the same
		n[i] = uint32(part)
	}
	v := Version{major: n[0], minor: n[1], patch: n[2]}
	if v.IsZero() || v.String() != s {
		return Version{}, fmt.Errorf("%w: %q", ErrInvalid, s)
	}
	return v, nil
}

// String is the version as its tag has it, such as v0.7.3.
func (v Version) String() string {
	return fmt.Sprintf("v%d.%d.%d", v.major, v.minor, v.patch)
}

// IsZero is whether v is no release.
func (v Version) IsZero() bool { return v == Version{} }

// Compare is negative when v is older than w, 0 when they are the same and
// positive when v is newer.
func (v Version) Compare(w Version) int {
	return cmp.Or(cmp.Compare(v.major, w.major), cmp.Compare(v.minor, w.minor), cmp.Compare(v.patch, w.patch))
}

// Page is the address of the release's page on GitHub.
func (v Version) Page() string {
	return "https://github.com/" + repository + "/releases/tag/" + v.String()
}

// UpdateCommands are the shell commands, one a line, that update a system
// install to v. They fetch its scripts too, since a release can need its own,
// and stop if one can't be fetched: an older one may be there already.
func (v Version) UpdateCommands() string {
	scripts := "curl -fsSLO https://raw.githubusercontent.com/" + repository + "/" + v.String() + "/deploy/"
	return scripts + "install.sh &&\n" + scripts + "update.sh &&\nsudo sh update.sh " + v.String()
}

// Client asks GitHub about cblstk's releases.
type Client struct {
	API  string // its base URL, which tests replace
	site metadata.Client
}

// NewClient returns a client of the real GitHub.
func NewClient() *Client { return &Client{API: "https://api.github.com"} }

// Latest returns the version of the latest release; drafts and prereleases
// don't count. Its version is all that is used of GitHub's answer.
func (c *Client) Latest(ctx context.Context) (Version, error) {
	data, err := c.site.Get(ctx, c.API+"/repos/"+repository+"/releases/latest")
	if err != nil {
		return Version{}, fmt.Errorf("the latest release: %w", err)
	}
	var latest struct {
		Tag string `json:"tag_name"`
	}
	if err := json.Unmarshal(data, &latest); err != nil {
		return Version{}, fmt.Errorf("the latest release: %w", err)
	}
	v, err := Parse(latest.Tag)
	if err != nil {
		return Version{}, fmt.Errorf("the latest release: %w", err)
	}
	return v, nil
}
