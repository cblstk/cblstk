package modrinth

import (
	"cmp"
	"context"
	"fmt"
	"net/url"
	"slices"
	"time"
)

// Page is all that Modrinth shows about a project.
type Page struct {
	Project
	Body       string // its author's Markdown
	Followers  int
	Updated    time.Time
	License    License
	Categories []Category
	// Source, Issues, Wiki and Discord are where its author sends people, on
	// http or https; "" for nowhere.
	Source, Issues, Wiki, Discord string
	Gallery                       []Shot
}

// License says what others may do with a project.
type License struct {
	ID   string // of SPDX, or LicenseRef- and its author's own
	Name string // "" if Modrinth has none for it
	URL  string // its text, "" if it says no address
}

// Shot is an image in a project's gallery.
type Shot struct {
	Preview     Image
	Full        Image
	Title       string
	Description string
}

// Page returns what Modrinth shows about project.
func (c *Client) Page(ctx context.Context, project ID) (Page, error) {
	var raw rawPage
	if err := c.get(ctx, "/project/"+string(project), nil, &raw); err != nil {
		return Page{}, fmt.Errorf("page of Modrinth project %s: %w", project, err)
	}
	p, ok := raw.project()
	if !ok {
		return Page{}, fmt.Errorf("page of Modrinth project %s: %w: %q", project, ErrInvalidID, raw.ID)
	}
	return Page{
		Project: p, Body: raw.Body, Followers: raw.Followers, Updated: raw.Updated,
		License:    License{ID: raw.License.ID, Name: raw.License.Name, URL: webLink(raw.License.URL)},
		Categories: slices.Concat(raw.Categories, raw.More),
		Source:     webLink(raw.Source), Issues: webLink(raw.Issues), Wiki: webLink(raw.Wiki), Discord: webLink(raw.Discord),
		Gallery: shots(raw.Gallery),
	}, nil
}

// Authors returns the names of the people behind project, in its order.
func (c *Client) Authors(ctx context.Context, project ID) ([]string, error) {
	var members []rawMember
	if err := c.get(ctx, "/project/"+string(project)+"/members", nil, &members); err != nil {
		return nil, fmt.Errorf("authors of Modrinth project %s: %w", project, err)
	}
	var names []string
	slices.SortStableFunc(members, func(a, b rawMember) int { return cmp.Compare(a.Order, b.Order) })
	for _, m := range members {
		if m.Accepted {
			names = append(names, m.User.Name)
		}
	}
	return names, nil
}

type rawMember struct {
	User struct {
		Name string `json:"username"`
	} `json:"user"`
	Accepted bool `json:"accepted"` // they joined, and were not only invited
	Order    int  `json:"ordering"`
}

// rawPage is a project as /project gives it.
type rawPage struct {
	rawProject
	Body      string    `json:"body"`
	Followers int       `json:"followers"`
	Updated   time.Time `json:"updated"`
	License   struct {
		ID   string `json:"id"`
		Name string `json:"name"`
		URL  string `json:"url"`
	} `json:"license"`
	Categories []Category `json:"categories"`
	More       []Category `json:"additional_categories"`
	Source     string     `json:"source_url"`
	Issues     string     `json:"issues_url"`
	Wiki       string     `json:"wiki_url"`
	Discord    string     `json:"discord_url"`
	Gallery    []rawShot  `json:"gallery"`
}

type rawShot struct {
	Preview     string `json:"url"`
	Full        string `json:"raw_url"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Order       int    `json:"ordering"`
}

// shots are the images of raw that are on Modrinth, in their author's order.
func shots(raw []rawShot) []Shot {
	raw = slices.SortedStableFunc(slices.Values(raw), func(a, b rawShot) int { return cmp.Compare(a.Order, b.Order) })
	var list []Shot
	for _, r := range raw {
		s := Shot{Preview: imageAt(r.Preview), Full: imageAt(r.Full), Title: r.Title, Description: r.Description}
		if s.Preview == (Image{}) {
			continue
		}
		if s.Full == (Image{}) {
			s.Full = s.Preview
		}
		list = append(list, s)
	}
	return list
}

// webLink is raw if it leads to a page on http or https, or else "".
func webLink(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" && u.Scheme != "http" || u.Host == "" || u.User != nil {
		return ""
	}
	return raw
}
