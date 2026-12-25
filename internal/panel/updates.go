package panel

import (
	"context"
	"errors"
	"slices"

	"git.h0stb3rry.org/cblstk/cblstk/internal/modrinth"
	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
)

// Updates returns what UpdateEverything would change on server id. by needs
// owner or better.
func (s *Service) Updates(ctx context.Context, by Actor, id int64) ([]Change, error) {
	srv, err := s.allowed(ctx, by, id, RoleOwner)
	if err != nil {
		return nil, err
	}
	list, err := s.outdated(ctx, srv)
	if err != nil {
		return nil, err
	}
	var ids []modrinth.ID
	for _, c := range list {
		ids = append(ids, c.Project.ID)
	}
	projects, err := s.projects(ctx, ids)
	for i := range list {
		list[i].Project = projects[list[i].Project.ID]
	}
	return list, err
}

// UpdateEverything brings all of server id's content to what is newest for
// it: its mods or plugins and data packs, with what those need, in one task
// of the node, and its resource pack. by needs owner or better.
func (s *Service) UpdateEverything(ctx context.Context, by Actor, id int64) error {
	// Alone, so that no upgrade changes the Minecraft version meanwhile.
	return s.alone(ctx, by, id, RoleOwner, func(srv Server) error {
		list, err := s.outdated(ctx, srv)
		if err != nil {
			return err
		}
		if len(list) == 0 {
			return ErrInstalled
		}
		isPack := func(c Change) bool { return c.Kind == modrinth.ResourcePack }
		pack := slices.IndexFunc(list, isPack)
		files := slices.DeleteFunc(slices.Clone(list), isPack)
		if len(files) > 0 && srv.State == nodeapi.StateRunning { // before the pack is written, or half would be done
			return nodeapi.ErrRunning
		}
		if pack >= 0 {
			if err := s.updatePack(ctx, by, srv, list[pack].To); err != nil {
				return err
			}
		}
		if len(files) == 0 {
			return nil
		}
		return s.installAll(ctx, by, srv, files)
	})
}

// updatePack makes v srv's resource pack, which players may refuse if they
// might before.
func (s *Service) updatePack(ctx context.Context, by Actor, srv Server, v modrinth.Version) error {
	p, err := s.readPack(ctx, srv)
	if err != nil {
		return err
	}
	return s.setPack(ctx, by, srv, v, p.Require)
}

// outdated is what is newer than srv's content of every kind, with what
// that needs. The mods of its modpack are left out: they are tested together,
// and the pack's next version brings theirs.
func (s *Service) outdated(ctx context.Context, srv Server) ([]Change, error) {
	if srv.Software.Loader == "" {
		return nil, ErrOwnJar
	}
	ofPack, err := s.packItems(ctx, srv)
	if err != nil {
		return nil, err
	}
	var all []Change
	for _, k := range modrinth.Kinds(srv.Software.Loader) {
		var list []Change
		if k == modrinth.ResourcePack {
			list, err = s.outdatedPack(ctx, srv, k)
		} else {
			list, err = s.outdatedFiles(ctx, srv, k, ofPack)
		}
		if err != nil {
			return nil, err
		}
		all = append(all, list...)
	}
	return all, nil
}

// outdatedFiles is outdated for content that is kept in files, but for the
// items that skip picks.
func (s *Service) outdatedFiles(ctx context.Context, srv Server, k modrinth.Kind, skip func(Item) bool) ([]Change, error) {
	sh, err := s.shelf(ctx, srv, k)
	if err != nil {
		return nil, err
	}
	if err := s.identify(ctx, &sh); err != nil {
		return nil, err
	}
	return s.updating(ctx, sh, func(i Item) bool { return !skip(i) })
}

// outdatedPack is outdatedFiles for srv's resource pack, a setting. One that
// is not from Modrinth, or no longer there, is left as it is.
func (s *Service) outdatedPack(ctx context.Context, srv Server, k modrinth.Kind) ([]Change, error) {
	p, err := s.readPack(ctx, srv)
	if err != nil {
		return nil, err
	}
	id, ok := modrinth.VersionOfFile(p.URL)
	if !ok {
		return nil, nil
	}
	have, err := s.modrinth.Version(ctx, id)
	if errors.Is(err, modrinth.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, modrinthError(err)
	}
	target, err := contentTarget(srv, k)
	if err != nil {
		return nil, err
	}
	list, err := s.modrinth.Versions(ctx, have.Project, target)
	if err != nil || len(list) == 0 {
		return nil, modrinthError(err)
	}
	to := follows(have, list)
	if to.ID == "" {
		return nil, nil
	}
	return []Change{{Kind: k, Project: modrinth.Project{ID: have.Project}, From: have, To: to}}, nil
}

// follows is newer for list, versions with the newest first.
func follows(have modrinth.Version, list []modrinth.Version) modrinth.Version {
	best, _ := modrinth.Newest(list) // a release, unless there is none
	if best.Channel != modrinth.Release {
		best = modrinth.Version{}
	}
	return newer(have, best, list[0])
}
