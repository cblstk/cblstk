package panel

import (
	"context"
	"strconv"

	"git.h0stb3rry.org/cblstk/cblstk/internal/modrinth"
)

// The lines of server.properties about a server's resource pack.
const (
	packURL     = "resource-pack"
	packSHA1    = "resource-pack-sha1"
	packRequire = "require-resource-pack"
)

// ResourcePack is what a server's players are asked to download when they
// join. The zero value is none.
type ResourcePack struct {
	URL     string
	Project modrinth.Project // zero for a pack from elsewhere
	Require bool             // a player who refuses it can't join
}

// ResourcePack returns server id's resource pack. by needs owner or better.
func (s *Service) ResourcePack(ctx context.Context, by Actor, id int64) (ResourcePack, error) {
	srv, err := s.allowed(ctx, by, id, RoleOwner)
	if err != nil {
		return ResourcePack{}, err
	}
	if _, err := contentTarget(srv, modrinth.ResourcePack); err != nil {
		return ResourcePack{}, err
	}
	p, err := s.readPack(ctx, srv)
	if err != nil {
		return ResourcePack{}, err
	}
	if project, ok := modrinth.ProjectOfFile(p.URL); ok {
		projects, err := s.projects(ctx, []modrinth.ID{project})
		if err != nil {
			s.log.Warn("look up a server's resource pack", "server_id", id, "err", err)
		}
		p.Project = projects[project]
	}
	return p, nil
}

// readPack is srv's resource pack, as its properties have it.
func (s *Service) readPack(ctx context.Context, srv Server) (ResourcePack, error) {
	f, _, err := s.readProperties(ctx, srv)
	if err != nil {
		return ResourcePack{}, err
	}
	url, _ := f.Get(packURL)
	if url == "" {
		return ResourcePack{}, nil
	}
	require, _ := f.Get(packRequire)
	return ResourcePack{URL: url, Require: require == "true"}, nil
}

// SetResourcePack makes version of project server id's resource pack, from
// its next start on. Players download it from Modrinth. by needs owner or
// better.
func (s *Service) SetResourcePack(ctx context.Context, by Actor, id int64, project, version modrinth.ID, require bool) error {
	return s.alone(ctx, by, id, RoleOwner, func(srv Server) error {
		target, err := contentTarget(srv, modrinth.ResourcePack)
		if err != nil {
			return err
		}
		list, err := s.modrinth.Versions(ctx, project, target)
		if err != nil {
			return modrinthError(err)
		}
		v, err := pick(list, version)
		if err != nil {
			return err
		}
		return s.setPack(ctx, by, srv, v, require)
	})
}

// setPack makes v srv's resource pack.
func (s *Service) setPack(ctx context.Context, by Actor, srv Server, v modrinth.Version, require bool) error {
	file, _ := v.File(modrinth.ResourcePack) // the client returns no version without one
	what := file.URL()
	if require {
		what += " (required)"
	}
	return s.writePack(ctx, by, srv, file.URL(), file.SHA1, require, what)
}

// RemoveResourcePack leaves server id without a resource pack, from its
// next start on. by needs owner or better.
func (s *Service) RemoveResourcePack(ctx context.Context, by Actor, id int64) error {
	return s.alone(ctx, by, id, RoleOwner, func(srv Server) error {
		if _, err := contentTarget(srv, modrinth.ResourcePack); err != nil {
			return err
		}
		return s.writePack(ctx, by, srv, "", "", false, "none")
	})
}

// writePack writes the lines about srv's resource pack, and audits what.
func (s *Service) writePack(ctx context.Context, by Actor, srv Server, url, sha1 string, require bool, what string) error {
	f, sum, err := s.readProperties(ctx, srv)
	if err != nil {
		return err
	}
	f.Set(packURL, url)
	f.Set(packSHA1, sha1)
	f.Set(packRequire, strconv.FormatBool(require))
	if err := s.storeProperties(ctx, srv, f, sum); err != nil {
		return err
	}
	s.audit(ctx, by, srv.ID, "resource_pack", what)
	return nil
}

// UpgradeCheck is what of a server's content may not survive an upgrade.
type UpgradeCheck struct {
	Misfits []string // projects that have nothing for the new version
	Unknown []string // files Modrinth does not know
}

// CheckUpgrade says which of server id's mods, plugins and data packs have
// nothing for the Minecraft version game. by needs owner or better.
func (s *Service) CheckUpgrade(ctx context.Context, by Actor, id int64, game string) (UpgradeCheck, error) {
	srv, err := s.allowed(ctx, by, id, RoleOwner)
	if err != nil {
		return UpgradeCheck{}, err
	}
	if srv.Software.Loader == "" {
		return UpgradeCheck{}, ErrOwnJar
	}
	return s.misfits(ctx, srv, game, func(Item) bool { return false })
}

// misfits is CheckUpgrade for srv, but for the items that skip picks.
func (s *Service) misfits(ctx context.Context, srv Server, game string, skip func(Item) bool) (UpgradeCheck, error) {
	var c UpgradeCheck
	for _, k := range modrinth.Kinds(srv.Software.Loader) {
		if k == modrinth.ResourcePack { // Minecraft takes older ones
			continue
		}
		if err := s.checkUpgrade(ctx, srv, k, game, skip, &c); err != nil {
			return UpgradeCheck{}, err
		}
	}
	return c, nil
}

// checkUpgrade adds srv's content of kind k to c, but for what skip picks.
func (s *Service) checkUpgrade(ctx context.Context, srv Server, k modrinth.Kind, game string, skip func(Item) bool, c *UpgradeCheck) error {
	sh, err := s.shelf(ctx, srv, k)
	if err != nil {
		return err
	}
	sh.target.Game = game
	if err := s.describe(ctx, &sh); err != nil {
		return err
	}
	for _, i := range sh.items {
		switch {
		case i.Off || skip(i): // what is off keeps no server from starting
		case i.Version.ID == "":
			c.Unknown = append(c.Unknown, i.File)
		case !i.Fits:
			c.Misfits = append(c.Misfits, i.Project.Title)
		}
	}
	return nil
}
