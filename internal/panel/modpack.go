package panel

import (
	"cmp"
	"context"
	"fmt"

	"git.h0stb3rry.org/cblstk/cblstk/internal/loaders"
	"git.h0stb3rry.org/cblstk/cblstk/internal/modrinth"
	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
)

// software is what a node installs on a server: a loader's build, and the
// modpack that comes with it, if any.
type software struct {
	loaders.Resolved
	version modrinth.ID // of the modpack, "" for none
	pack    nodeapi.Modpack
}

// String is in for the audit log.
func (in software) String() string {
	if in.version == "" {
		return in.Pinned.String()
	}
	return in.Pinned.String() + ", modpack " + string(in.version)
}

// install has the node install in on srv.
func (s *Service) install(ctx context.Context, srv Server, in software) error {
	if in.version == "" {
		return s.node.InstallServer(ctx, srv.spec(), in.Download)
	}
	return s.node.InstallPack(ctx, srv.spec(), in.Download, in.pack)
}

// pack looks up a version of a modpack, and what a server made of it needs:
// build of its loader, or the one that the pack names if that is "".
func (s *Service) pack(ctx context.Context, version modrinth.ID, build string) (modrinth.Version, software, error) {
	v, err := s.modrinth.Version(ctx, version)
	if err != nil {
		return modrinth.Version{}, software{}, modrinthError(err)
	}
	p, err := s.modrinth.Pack(ctx, v)
	if err != nil {
		return modrinth.Version{}, software{}, modrinthError(err)
	}
	r, err := s.loaders.Pin(ctx, p.Loader, p.Game, cmp.Or(build, p.Build))
	if err != nil {
		return modrinth.Version{}, software{}, sourceError(err)
	}
	return v, software{Resolved: r, version: version, pack: p.Pack}, nil
}

// PackOffer is a version of a modpack, and what a server made of it runs.
type PackOffer struct {
	Project  modrinth.Project
	Version  modrinth.Version
	Software loaders.Pinned
}

// OfferPack says what a server made of a version of a modpack would be, if
// Create can make one. Admins only.
func (s *Service) OfferPack(ctx context.Context, by Actor, version modrinth.ID) (PackOffer, error) {
	if !by.Admin {
		return PackOffer{}, fmt.Errorf("modpack %s: %w", version, ErrForbidden)
	}
	v, in, err := s.pack(ctx, version, "")
	if err != nil {
		return PackOffer{}, err
	}
	projects, err := s.projects(ctx, []modrinth.ID{v.Project})
	if err != nil {
		return PackOffer{}, err
	}
	return PackOffer{Project: projects[v.Project], Version: v, Software: in.Pinned}, nil
}
