package modrinth

import (
	"errors"
	"fmt"
	"slices"
)

// Sort is the order of what a search finds, by Modrinth's name for it. The
// zero Sort is SortRelevance.
type Sort string

// The orders Modrinth has.
const (
	SortRelevance Sort = "relevance" // best match first; without words, the most popular
	SortDownloads Sort = "downloads"
	SortFollowers Sort = "follows"
	SortNewest    Sort = "newest"
	SortUpdated   Sort = "updated"
)

// ErrInvalidSort is ParseSort's error.
var ErrInvalidSort = errors.New("not an order Modrinth sorts by")

// Sorts returns the orders there are, in that of Modrinth's own page.
func Sorts() []Sort {
	return []Sort{SortRelevance, SortDownloads, SortFollowers, SortNewest, SortUpdated}
}

// ParseSort reads an order's name; "" is SortRelevance.
func ParseSort(s string) (Sort, error) {
	if s == "" {
		return SortRelevance, nil
	}
	if !slices.Contains(Sorts(), Sort(s)) {
		return "", fmt.Errorf("%w: %q", ErrInvalidSort, s)
	}
	return Sort(s), nil
}
