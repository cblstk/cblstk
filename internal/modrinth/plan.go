package modrinth

import (
	"context"
	"errors"
	"fmt"
	"slices"
)

// maxLookups is how often one plan asks Modrinth, and so the most versions
// it adds: far more than any mod needs, but finite.
const maxLookups = 64

// ErrTooMuch means a plan takes more than maxLookups lookups.
var ErrTooMuch = errors.New("it needs too many other projects")

// Plan is what installing a version takes.
type Plan struct {
	Add       []Version // the version, then what it needs that the server lacks
	Missing   []ID      // projects it needs that have nothing for the server
	Conflicts []ID      // projects the server has, or gets, that don't go with the others
}

// Plan works out what installing v takes on a server that has the versions
// in have already, of any kind of content. What v needs is looked up for t:
// the version v asks for if it says one that fits, or the newest release,
// or the newest of any channel.
func (c *Client) Plan(ctx context.Context, t Target, v Version, have []Version) (Plan, error) {
	p := planner{client: c, target: t, seen: map[ID]bool{v.Project: true}}
	for _, h := range have {
		p.seen[h.Project] = true
	}
	p.plan.Add = []Version{v}
	for i := 0; i < len(p.plan.Add); i++ { // it grows meanwhile
		for _, need := range p.plan.Add[i].Needs {
			if err := p.add(ctx, need); err != nil {
				return Plan{}, fmt.Errorf("what Modrinth version %s needs: %w", v.ID, err)
			}
		}
	}
	p.plan.Conflicts = conflicts(p.plan.Add, have)
	return p.plan, nil
}

// planner is a Plan being made.
type planner struct {
	client *Client
	target Target
	seen   map[ID]bool // projects the server has, or that were looked at
	asked  int         // lookups so far
	plan   Plan
}

// lookUp counts a lookup, or refuses it if there were too many.
func (p *planner) lookUp() error {
	if p.asked == maxLookups {
		return ErrTooMuch
	}
	p.asked++
	return nil
}

// add adds what need asks for to the plan, unless it is there already.
func (p *planner) add(ctx context.Context, need Dependency) error {
	if need.Conflict {
		return nil
	}
	project, err := p.projectOf(ctx, need)
	if err != nil || project == "" || p.seen[project] {
		return err
	}
	p.seen[project] = true
	if err := p.lookUp(); err != nil {
		return err
	}
	list, err := p.client.Versions(ctx, project, p.target)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}
	if len(list) == 0 {
		p.plan.Missing = append(p.plan.Missing, project)
		return nil
	}
	p.plan.Add = append(p.plan.Add, choose(list, need.Version))
	return nil
}

// projectOf returns the project need is about: "" if it names nothing that
// is still there.
func (p *planner) projectOf(ctx context.Context, need Dependency) (ID, error) {
	if need.Project != "" {
		return need.Project, nil
	}
	if err := p.lookUp(); err != nil {
		return "", err
	}
	project, err := p.client.projectOf(ctx, need.Version)
	if errors.Is(err, ErrNotFound) {
		return "", nil
	}
	return project, err
}

// choose returns the version of list called want, or the newest release, or
// the newest.
func choose(list []Version, want ID) Version {
	for _, v := range list {
		if v.ID == want {
			return v
		}
	}
	if v, ok := Newest(list); ok {
		return v
	}
	return list[0]
}

// projectOf returns the project a version is of.
func (c *Client) projectOf(ctx context.Context, version ID) (ID, error) {
	var raw rawVersion
	if err := c.get(ctx, "/version/"+string(version), nil, &raw); err != nil {
		return "", err
	}
	return ParseID(raw.ProjectID)
}

// conflicts returns the projects that a version in add doesn't go with, or
// that don't go with one in add. A version in add replaces the one in have
// of its project.
func conflicts(add, have []Version) []ID {
	added, all := projectsOf(add), projectsOf(append(add[:len(add):len(add)], have...))
	var list []ID
	for _, v := range add {
		list = append(list, v.clashes(all)...)
	}
	for _, v := range have {
		if !added[v.Project] && len(v.clashes(added)) > 0 {
			list = append(list, v.Project)
		}
	}
	var once []ID
	for _, id := range list {
		if !slices.Contains(once, id) {
			once = append(once, id)
		}
	}
	return once
}

// clashes returns which of projects v says it doesn't go with.
func (v Version) clashes(projects map[ID]bool) []ID {
	var list []ID
	for _, d := range v.Needs {
		if d.Conflict && projects[d.Project] {
			list = append(list, d.Project)
		}
	}
	return list
}

func projectsOf(list []Version) map[ID]bool {
	ids := make(map[ID]bool, len(list))
	for _, v := range list {
		ids[v.Project] = true
	}
	return ids
}
