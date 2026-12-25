package modrinth

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/metadata"
	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
)

const (
	// PageSize is how many projects one Search returns at most.
	PageSize = 20
	// maxQuery is how much of a search's words is sent, in bytes.
	maxQuery = 100
	// batch is how many hashes or IDs one request asks about: each answer
	// holds a version's whole changelog or a project's whole page.
	batch = 100
)

// ErrNotFound means Modrinth has no such project or version.
var ErrNotFound = errors.New("not on Modrinth")

// Client reads Modrinth's API. It keeps the list of categories for a day.
type Client struct {
	API   string // its base URL, which tests replace
	Files string // the base URL of Modrinth's own files, which tests replace
	site  metadata.Client
	now   func() time.Time
	// images holds a value for each image that is being read.
	images chan struct{}

	mu           sync.Mutex
	categories   []rawCategory
	categoriesAt time.Time // when they were read
}

// NewClient returns a client of the real Modrinth.
func NewClient() *Client {
	return &Client{
		API: "https://api.modrinth.com/v2", Files: "https://cdn.modrinth.com", now: time.Now, images: make(chan struct{}, imagesAtOnce),
	}
}

// Search is what to look for.
type Search struct {
	Words      string     // "" for everything, the most popular first
	Categories []Category // a project must be in all of them
	Sort       Sort
	Offset     int // how many projects to skip
}

// Found is one page of a search.
type Found struct {
	Projects []Project
	Total    int // in all pages
}

// index is the order Modrinth is asked for. Without words nothing is more
// relevant than the rest, so the most popular come first.
func (s Search) index() Sort {
	if s.Sort != "" && s.Sort != SortRelevance {
		return s.Sort
	}
	if s.Words == "" {
		return SortDownloads
	}
	return SortRelevance
}

// Search returns the projects that match s and have something for t, in the
// order of s. Projects that do nothing on a server are left out, so a page
// can hold fewer than PageSize.
func (c *Client) Search(ctx context.Context, t Target, s Search) (Found, error) {
	s.Words = strings.ToValidUTF8(s.Words[:min(len(s.Words), maxQuery)], "")
	q := url.Values{
		"facets": {facets(t, s.Categories)}, "limit": {strconv.Itoa(PageSize)}, "offset": {strconv.Itoa(s.Offset)}, "index": {string(s.index())},
	}
	if s.Words != "" {
		q.Set("query", s.Words)
	}
	var page struct {
		Hits  []rawProject `json:"hits"`
		Total int          `json:"total_hits"`
	}
	if err := c.get(ctx, "/search", q, &page); err != nil {
		return Found{}, fmt.Errorf("search Modrinth: %w", err)
	}
	f := Found{Total: page.Total}
	for _, raw := range page.Hits {
		if p, ok := raw.project(); ok && p.Side != SideClient {
			f.Projects = append(f.Projects, p)
		}
	}
	return f, nil
}

// facets is t and categories as a search filter: every group must match, by
// any of its members.
func facets(t Target, categories []Category) string {
	var groups [][]string
	if t.Game != "" {
		groups = append(groups, []string{"versions:" + t.Game})
	}
	switch t.Kind {
	case DataPack: // most are listed as mods too
		groups = append(groups, []string{"categories:datapack"})
	case ResourcePack:
		groups = append(groups, []string{"project_type:resourcepack"})
	default:
		var of []string // Modrinth has loaders among the categories
		for _, l := range t.loaders() {
			of = append(of, "categories:"+l)
		}
		groups = append(groups, []string{"project_type:" + string(t.Kind)}, of, []string{"server_side!=unsupported"})
	}
	for _, c := range categories {
		groups = append(groups, []string{"categories:" + string(c)})
	}
	return asJSON(groups)
}

// Versions returns the versions of project that fit t and have a file for
// it, newest first.
func (c *Client) Versions(ctx context.Context, project ID, t Target) ([]Version, error) {
	return c.versions(ctx, project, t, false)
}

// History is Versions with the changelog of each.
func (c *Client) History(ctx context.Context, project ID, t Target) ([]Version, error) {
	return c.versions(ctx, project, t, true)
}

func (c *Client) versions(ctx context.Context, project ID, t Target, changelogs bool) ([]Version, error) {
	q := url.Values{"loaders": {asJSON(t.loaders())}, "include_changelog": {strconv.FormatBool(changelogs)}}
	if t.Game != "" {
		q.Set("game_versions", asJSON([]string{t.Game}))
	}
	var raw []rawVersion
	if err := c.get(ctx, "/project/"+string(project)+"/version", q, &raw); err != nil {
		return nil, fmt.Errorf("versions of Modrinth project %s: %w", project, err)
	}
	var list []Version
	for _, r := range raw {
		if v, ok := r.version(); ok && v.has(t.Kind) {
			list = append(list, v)
		}
	}
	slices.SortStableFunc(list, func(a, b Version) int { return b.Published.Compare(a.Published) })
	return list, nil
}

// Version returns the version with this ID, or ErrNotFound.
func (c *Client) Version(ctx context.Context, id ID) (Version, error) {
	var raw rawVersion
	if err := c.get(ctx, "/version/"+string(id), nil, &raw); err != nil {
		return Version{}, fmt.Errorf("version %s on Modrinth: %w", id, err)
	}
	v, ok := raw.version()
	if !ok {
		return Version{}, fmt.Errorf("version %s on Modrinth: %w: %q", id, ErrInvalidID, raw.ID)
	}
	return v, nil
}

// Projects returns the projects with these IDs, by ID. One Modrinth does
// not have is left out.
func (c *Client) Projects(ctx context.Context, ids []ID) (map[ID]Project, error) {
	projects := make(map[ID]Project, len(ids))
	for some := range slices.Chunk(ids, batch) {
		var raw []rawProject
		if err := c.get(ctx, "/projects", url.Values{"ids": {asJSON(some)}}, &raw); err != nil {
			return nil, fmt.Errorf("projects on Modrinth: %w", err)
		}
		for _, r := range raw {
			if p, ok := r.project(); ok {
				projects[p.ID] = p
			}
		}
	}
	return projects, nil
}

// Identify returns the versions that files with these SHA-512 sums are of,
// by sum. A file Modrinth does not know is left out.
func (c *Client) Identify(ctx context.Context, sums []string) (map[string]Version, error) {
	versions, err := c.byHash(ctx, "/version_files", sums, hashQuery{})
	if err != nil {
		return nil, fmt.Errorf("look up files on Modrinth: %w", err)
	}
	return versions, nil
}

// Latest returns the newest version that fits t of each project that files
// with these SHA-512 sums are of, by sum: the newest release, or the newest
// of any channel. A file Modrinth does not know, or has nothing newer or
// older for, is left out.
func (c *Client) Latest(ctx context.Context, t Target, sums []string, releases bool) (map[string]Version, error) {
	q := hashQuery{Loaders: t.loaders(), Games: []string{t.Game}}
	if releases {
		q.Channels = []Channel{Release}
	}
	versions, err := c.byHash(ctx, "/version_files/update", sums, q)
	if err != nil {
		return nil, fmt.Errorf("look up updates on Modrinth: %w", err)
	}
	for sum, v := range versions {
		if !v.has(t.Kind) {
			delete(versions, sum)
		}
	}
	return versions, nil
}

// hashQuery asks about files by their hashes.
type hashQuery struct {
	Hashes    []string  `json:"hashes"`
	Algorithm string    `json:"algorithm"`
	Loaders   []string  `json:"loaders,omitempty"`
	Games     []string  `json:"game_versions,omitempty"`
	Channels  []Channel `json:"version_types,omitempty"`
}

func (c *Client) byHash(ctx context.Context, path string, sums []string, q hashQuery) (map[string]Version, error) {
	versions := make(map[string]Version, len(sums))
	q.Algorithm = "sha512"
	for some := range slices.Chunk(sums, batch) {
		q.Hashes = some
		data, err := c.site.PostJSON(ctx, c.API+path, q)
		if err != nil {
			return nil, err
		}
		var raw map[string]rawVersion
		if err := json.Unmarshal(data, &raw); err != nil {
			return nil, err
		}
		for sum, r := range raw {
			if v, ok := r.version(); ok {
				versions[sum] = v
			}
		}
	}
	return versions, nil
}

// get reads the JSON at path into v.
func (c *Client) get(ctx context.Context, path string, q url.Values, v any) error {
	data, err := c.site.Get(ctx, c.API+path+"?"+q.Encode())
	if errors.Is(err, metadata.ErrNotFound) {
		return fmt.Errorf("%w: %w", ErrNotFound, err)
	}
	if err != nil {
		return err
	}
	return json.Unmarshal(data, v)
}

// asJSON is a list as Modrinth takes it in a query.
func asJSON[T ID | string | []string](list []T) string {
	data, _ := json.Marshal(list) // strings always marshal
	return string(data)
}

// rawProject is a project as a search or /projects gives it. A search has its
// own names for some of the fields.
type rawProject struct {
	ID           string    `json:"id"`
	ProjectID    string    `json:"project_id"` // in a search
	Title        string    `json:"title"`
	Description  string    `json:"description"`
	Environments []string  `json:"environment"`
	Downloads    int       `json:"downloads"`
	Followers    int       `json:"followers"`
	Follows      int       `json:"follows"` // in a search
	Published    time.Time `json:"published"`
	Created      time.Time `json:"date_created"` // in a search
	Updated      time.Time `json:"updated"`
	Modified     time.Time `json:"date_modified"` // in a search
	Icon         string    `json:"icon_url"`
	Author       string    `json:"author"` // in a search
}

func (r rawProject) project() (p Project, ok bool) {
	id, err := ParseID(r.ID + r.ProjectID)
	return Project{
		ID: id, Title: r.Title, Description: r.Description, Side: sideOf(r.Environments), Downloads: r.Downloads,
		Followers: cmp.Or(r.Followers, r.Follows), Created: cmp.Or(r.Published, r.Created), Updated: cmp.Or(r.Updated, r.Modified),
		Icon: imageAt(r.Icon), Author: r.Author,
	}, err == nil
}

// rawVersion is a version as Modrinth gives it.
type rawVersion struct {
	ID        string          `json:"id"`
	ProjectID string          `json:"project_id"`
	Number    string          `json:"version_number"`
	Channel   Channel         `json:"version_type"`
	Published time.Time       `json:"date_published"`
	Changelog string          `json:"changelog"`
	Loaders   []string        `json:"loaders"`
	Games     []string        `json:"game_versions"`
	Files     []rawFile       `json:"files"`
	Needs     []rawDependency `json:"dependencies"`
}

// version is r without the files and dependencies cblstk can't use; ok is
// false if r names no version.
func (r rawVersion) version() (v Version, ok bool) {
	id, err := ParseID(r.ID)
	project, projectErr := ParseID(r.ProjectID)
	if err != nil || projectErr != nil {
		return Version{}, false
	}
	v = Version{ID: id, Project: project, Number: r.Number, Channel: r.Channel, Published: r.Published, Changelog: r.Changelog,
		Loaders: r.Loaders, Games: r.Games, archive: r.archive()}
	for _, raw := range r.Files {
		if f, ok := raw.file(); ok {
			v.files = append(v.files, f)
		}
	}
	for _, raw := range r.Needs {
		if d, ok := raw.dependency(); ok {
			v.Needs = append(v.Needs, d)
		}
	}
	return v, true
}

// archive is r's modpack: its main one, or else the first; zero if it has
// none.
func (r rawVersion) archive() archive {
	packs := slices.DeleteFunc(slices.Clone(r.Files), func(f rawFile) bool { return path.Ext(f.Name) != ".mrpack" })
	if len(packs) == 0 {
		return archive{}
	}
	f := packs[max(0, slices.IndexFunc(packs, func(f rawFile) bool { return f.Primary }))]
	return archive{url: f.URL, sha512: f.Hashes.SHA512, size: f.Size}
}

type rawFile struct {
	Hashes struct {
		SHA1   string `json:"sha1"`
		SHA512 string `json:"sha512"`
	} `json:"hashes"`
	URL     string `json:"url"`
	Name    string `json:"filename"`
	Primary bool   `json:"primary"`
	Size    int64  `json:"size"`
	// Extra is what an extra file is, such as sources; "" for a main one.
	Extra string `json:"file_type"`
}

func (r rawFile) file() (f file, ok bool) {
	content, err := nodeapi.ParseContent(r.URL, r.Name, r.Hashes.SHA512)
	return file{content: content, sha1: r.Hashes.SHA1, size: r.Size, primary: r.Primary}, err == nil && r.Extra == ""
}

type rawDependency struct {
	ProjectID string `json:"project_id"`
	VersionID string `json:"version_id"`
	Type      string `json:"dependency_type"`
}

// dependency is r if it is required or a conflict, and names something.
func (r rawDependency) dependency() (d Dependency, ok bool) {
	project, projectErr := ParseID(r.ProjectID)
	version, versionErr := ParseID(r.VersionID)
	named := projectErr == nil || versionErr == nil
	return Dependency{Project: project, Version: version, Conflict: r.Type == "incompatible"},
		named && (r.Type == "required" || r.Type == "incompatible")
}
