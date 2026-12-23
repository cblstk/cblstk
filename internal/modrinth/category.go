package modrinth

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Category is what Modrinth sorts projects by, such as worldgen or 32x. Only
// ParseCategory makes one from outside, so it can't change a search filter.
type Category string

var categoryPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9+-]{0,31}$`)

// ErrInvalidCategory is ParseCategory's error.
var ErrInvalidCategory = errors.New("not a Modrinth category")

// ParseCategory reads a category's name.
func ParseCategory(s string) (Category, error) {
	if !categoryPattern.MatchString(s) {
		return "", fmt.Errorf("%w: %q", ErrInvalidCategory, s)
	}
	return Category(s), nil
}

// CategoryGroup is categories of one sort, by Modrinth's name for it:
// categories, features or resolutions.
type CategoryGroup struct {
	Name       string
	Categories []Category
}

// rawCategory is a category as Modrinth gives it.
type rawCategory struct {
	Name   string `json:"name"`
	Type   string `json:"project_type"`
	Header string `json:"header"`
}

// categoriesFor is how long the list of categories is kept.
const categoriesFor = 24 * time.Hour

// Categories returns the categories that projects of kind k are sorted into,
// the groups by name and in each the resolutions by size, the others by name.
func (c *Client) Categories(ctx context.Context, k Kind) ([]CategoryGroup, error) {
	all, err := c.allCategories(ctx)
	if err != nil {
		return nil, fmt.Errorf("categories on Modrinth: %w", err)
	}
	projectType := string(Mod) // plugins and data packs share those of mods
	if k == ResourcePack {
		projectType = string(ResourcePack)
	}
	var groups []CategoryGroup
	for _, raw := range all {
		category, err := ParseCategory(raw.Name)
		if err != nil || raw.Type != projectType {
			continue
		}
		i := slices.IndexFunc(groups, func(g CategoryGroup) bool { return g.Name == raw.Header })
		if i < 0 {
			i = len(groups)
			groups = append(groups, CategoryGroup{Name: raw.Header})
		}
		groups[i].Categories = append(groups[i].Categories, category)
	}
	slices.SortFunc(groups, func(a, b CategoryGroup) int { return strings.Compare(a.Name, b.Name) })
	for _, g := range groups {
		slices.SortFunc(g.Categories, func(a, b Category) int {
			return cmp.Or(cmp.Compare(a.size(), b.size()), cmp.Compare(a, b))
		})
	}
	return groups, nil
}

// size is the number a resolution starts with, 0 for other categories.
func (c Category) size() int {
	digits, _, _ := strings.Cut(string(c), "x")
	n, _ := strconv.Atoi(digits)
	return n
}

// allCategories returns Modrinth's list, as it was read within the last day.
func (c *Client) allCategories(ctx context.Context) ([]rawCategory, error) {
	c.mu.Lock()
	list, at := c.categories, c.categoriesAt
	c.mu.Unlock()
	if len(list) > 0 && c.now().Sub(at) < categoriesFor {
		return list, nil
	}
	var fresh []rawCategory
	if err := c.get(ctx, "/tag/category", nil, &fresh); err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.categories, c.categoriesAt = fresh, c.now()
	return fresh, nil
}
