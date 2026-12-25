package panel

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/loaders"
	"git.h0stb3rry.org/cblstk/cblstk/internal/modrinth"
	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
)

var (
	// ErrNoPack means a server that is made of no modpack.
	ErrNoPack = errors.New("the server is not made of a modpack")
	// ErrPackGone means that nobody can tell any more what of a server is
	// its modpack's.
	ErrPackGone = errors.New("the modpack version this server has is no longer on Modrinth, so cblstk can't tell the pack's files from yours")
	// ErrPackUnfinished means that an update of the modpack was cut short:
	// some or all files are the new version's, and the software is not.
	ErrPackUnfinished = errors.New("an update of the server's modpack was cut short: finish it on the Modpack page first")
)

// modsFolder is where a modpack and its server keep mods.
const modsFolder = "mods"

// ServerModpack is the modpack that a server is made of.
type ServerModpack struct {
	Project modrinth.Project
	Version modrinth.Version // the one the server has
	// Newer are the versions it can be updated to, newest first: for its
	// loader, and for no older Minecraft.
	Newer []modrinth.Version
	// Unfinished means that an update was cut short. Newer is then only the
	// version it was to.
	Unfinished bool
}

// ModpackOf returns the modpack of server id. by needs owner or better.
func (s *Service) ModpackOf(ctx context.Context, by Actor, id int64) (ServerModpack, error) {
	srv, err := s.allowed(ctx, by, id, RoleOwner)
	if err != nil {
		return ServerModpack{}, err
	}
	if srv.NextPack != "" { // alone, as this can end the update
		err := s.alone(ctx, by, id, RoleOwner, func(now Server) error {
			err := s.settled(ctx, now)
			if err == nil {
				now.NextPack = ""
			}
			srv = now
			return err
		})
		if err != nil && !errors.Is(err, ErrPackUnfinished) {
			return ServerModpack{}, err
		}
	}
	p := ServerModpack{Unfinished: srv.NextPack != ""}
	if p.Version, p.Newer, err = s.packVersions(ctx, srv); err != nil {
		return ServerModpack{}, err
	}
	projects, err := s.projects(ctx, []modrinth.ID{p.Version.Project})
	p.Project = projects[p.Version.Project]
	return p, err
}

// packVersions returns the version of its modpack that srv has, and those
// that it can be updated to: only the one that was begun, if one was. If just
// the software is missing, it is of that one already.
func (s *Service) packVersions(ctx context.Context, srv Server) (have modrinth.Version, newer []modrinth.Version, err error) {
	if have, err = s.packVersion(ctx, srv); err != nil {
		return modrinth.Version{}, nil, err
	}
	if srv.NextPack != "" {
		next, err := s.modrinth.Version(ctx, srv.NextPack)
		return have, []modrinth.Version{next}, modrinthError(err)
	}
	newer, err = s.newerPacks(ctx, srv, have)
	return have, newer, err
}

// newerPacks returns the versions of srv's modpack after have that srv can
// be updated to.
func (s *Service) newerPacks(ctx context.Context, srv Server, have modrinth.Version) ([]modrinth.Version, error) {
	list, err := s.modrinth.Versions(ctx, have.Project, modrinth.Target{Kind: modrinth.Modpack})
	if err != nil {
		return nil, modrinthError(err)
	}
	var newer []modrinth.Version
	for _, v := range list {
		if !v.Published.After(have.Published) || !slices.Contains(v.Loaders, string(srv.Software.Loader)) {
			continue
		}
		fits, err := s.notOlder(ctx, srv.Software, v.Games...)
		if err != nil {
			return nil, err
		}
		if fits {
			newer = append(newer, v)
		}
	}
	return newer, nil
}

// notOlder reports whether one of games is the Minecraft version of have, or
// a later one: a world doesn't go back.
func (s *Service) notOlder(ctx context.Context, have loaders.Pinned, games ...string) (bool, error) {
	if slices.Contains(games, have.Game) {
		return true, nil
	}
	for _, g := range games {
		newer, err := s.loaders.Newer(ctx, have, loaders.Pinned{Loader: have.Loader, Game: g})
		if err != nil && !errors.Is(err, loaders.ErrNoBuild) { // not a release
			return false, sourceError(err)
		}
		if err == nil && newer {
			return true, nil
		}
	}
	return false, nil
}

// packVersion returns the version of its modpack that srv's files are of.
// That is in its folder, as a restored backup can be of another version than
// the last update. What is there only counts if it is of the same pack.
func (s *Service) packVersion(ctx context.Context, srv Server) (modrinth.Version, error) {
	stored, err := s.storedPack(ctx, srv)
	if err != nil {
		return modrinth.Version{}, err
	}
	at, err := s.packMarker(ctx, srv)
	if err != nil || at.version == "" || at.version == stored.ID {
		return stored, err
	}
	v, err := s.modrinth.Version(ctx, at.version)
	switch {
	case errors.Is(err, modrinth.ErrNotFound):
		return modrinth.Version{}, ErrPackGone
	case err != nil:
		return modrinth.Version{}, modrinthError(err)
	case v.Project != stored.Project:
		return stored, nil
	}
	return v, nil
}

// storedPack looks up the version of its modpack that srv was made of. That
// is also what its files are of when they don't say, as every update does.
func (s *Service) storedPack(ctx context.Context, srv Server) (modrinth.Version, error) {
	if srv.Pack == "" || srv.Software.Loader == "" {
		return modrinth.Version{}, ErrNoPack
	}
	v, err := s.modrinth.Version(ctx, srv.Pack)
	if errors.Is(err, modrinth.ErrNotFound) {
		return modrinth.Version{}, ErrPackGone
	}
	return v, modrinthError(err)
}

// packMark is a nodeapi.PackMark whose versions can be ones, or are "".
type packMark struct{ version, next modrinth.ID }

// packMarker reads what srv's folder says of its modpack's version. Whatever
// else somebody wrote there is as good as nothing.
func (s *Service) packMarker(ctx context.Context, srv Server) (packMark, error) {
	p, err := nodeapi.ParseFilePath(nodeapi.ModpackFile)
	if err != nil {
		return packMark{}, err
	}
	data, err := s.readSmall(ctx, srv, p)
	switch {
	case errors.Is(err, nodeapi.ErrNoFile), errors.Is(err, nodeapi.ErrNotFile), errors.Is(err, nodeapi.ErrFileTooBig):
		return packMark{}, nil
	case err != nil:
		return packMark{}, err
	}
	mark := nodeapi.ParsePackMark(string(data))
	version, _ := modrinth.ParseID(mark.Version) // "" with an error
	next, _ := modrinth.ParseID(mark.Next)
	return packMark{version: version, next: next}, nil
}

// settled returns nil if no update of srv's modpack is going on or was cut
// short, and otherwise why nothing else can be done with srv. An update that
// ended without changing a file is over. The caller holds srv's lock.
func (s *Service) settled(ctx context.Context, srv Server) error {
	_, err := s.packEnd(ctx, srv)
	if _, awaited := s.awaited.Load(srv.ID); awaited && errors.Is(err, ErrPackUnfinished) { // it is about to be stored
		return nodeapi.ErrBusy
	}
	return err
}

// packEnd is settled for awaitPack, which finishes an update itself: once
// all of the files are there, and only the software is missing.
func (s *Service) packEnd(ctx context.Context, srv Server) (files bool, err error) {
	if srv.NextPack == "" {
		return false, nil
	}
	b, err := s.node.Backups(ctx, srv.ID)
	if err != nil {
		return false, err
	}
	if b.Task != nodeapi.TaskNone {
		return false, nodeapi.ErrBusy
	}
	at, err := s.packMarker(ctx, srv)
	if err != nil {
		return false, err
	}
	files = at == packMark{version: srv.NextPack}
	if files || at.next == srv.NextPack {
		return files, ErrPackUnfinished
	}
	return false, s.setNextPack(ctx, s.db, srv.ID, "")
}

// execer is a database or a transaction.
type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func (s *Service) setNextPack(ctx context.Context, db execer, id int64, next modrinth.ID) error {
	_, err := db.ExecContext(ctx, `UPDATE servers SET next_pack = ? WHERE id = ?`, next, id)
	return err
}

// PackMod is a mod that an update of a modpack changes.
type PackMod struct {
	Project  modrinth.Project // only its ID, but in what OfferPackUpdate returns
	From, To modrinth.Version // zero for one that is new, or that goes
}

// PackUpdateOffer is what an update of a server's modpack takes.
type PackUpdateOffer struct {
	Version  modrinth.Version
	Software loaders.Pinned // what the server runs afterwards
	Mods     []PackMod      // new and updated ones first, then those that go
	Misfits  []string       // projects of the owner's that have nothing for the new Minecraft version
}

// OfferPackUpdate says what UpdatePack would do to server id. by needs owner
// or better. Nothing is changed.
func (s *Service) OfferPackUpdate(ctx context.Context, by Actor, id int64, version modrinth.ID) (PackUpdateOffer, error) {
	srv, err := s.allowed(ctx, by, id, RoleOwner)
	if err != nil {
		return PackUpdateOffer{}, err
	}
	u, err := s.planUpdate(ctx, srv, version)
	if err != nil {
		return PackUpdateOffer{}, err
	}
	o := PackUpdateOffer{Version: u.version, Software: u.software.Pinned, Mods: u.mods}
	var ids []modrinth.ID
	for _, m := range o.Mods {
		ids = append(ids, m.Project.ID)
	}
	projects, err := s.projects(ctx, ids)
	if err != nil {
		return PackUpdateOffer{}, err
	}
	for i := range o.Mods {
		o.Mods[i].Project = projects[o.Mods[i].Project.ID]
	}
	if o.Software.Game != srv.Software.Game {
		c, err := s.misfits(ctx, srv, o.Software.Game, func(i Item) bool { return u.projects[i.Version.Project] })
		if err != nil {
			return PackUpdateOffer{}, err
		}
		o.Misfits = c.Misfits
	}
	return o, nil
}

// UpdatePack has the node bring server id, which is stopped, to a newer
// version of its modpack, after a backup if one is wanted. The server has its
// new software once the node is done, and doesn't start before. The same
// again finishes an update that was cut short. by needs owner or better.
func (s *Service) UpdatePack(ctx context.Context, by Actor, id int64, version modrinth.ID, backup bool) error {
	err := s.alone(ctx, by, id, RoleOwner, func(srv Server) error {
		if srv.Pack == "" {
			return ErrNoPack
		}
		err := s.installable(ctx, srv)
		finishing := errors.Is(err, ErrPackUnfinished) && version == srv.NextPack
		if err != nil && !finishing {
			return err
		}
		before := srv.NextPack
		if !finishing { // one that changed nothing is over
			before, srv.NextPack = "", ""
		}
		u, err := s.planUpdate(ctx, srv, version)
		if err != nil {
			return err
		}
		u.Backup = backup
		if err := s.beginPack(ctx, by, srv, u); err != nil {
			return errors.Join(err, s.setNextPack(context.WithoutCancel(ctx), s.db, id, before))
		}
		s.awaited.Store(id, true)
		s.tasks.Go(func() {
			defer s.awaited.Delete(id)
			s.awaitPack(s.background, id, version, u.software.Resolved)
		})
		return nil
	})
	if err != nil {
		return fmt.Errorf("update the modpack of server %d: %w", id, err)
	}
	return nil
}

// beginPack stores that srv is being updated, audits it, and has the node do
// it.
func (s *Service) beginPack(ctx context.Context, by Actor, srv Server, u packPlan) error {
	err := inTx(ctx, s.db, func(tx *sql.Tx) error {
		if err := s.setNextPack(ctx, tx, srv.ID, u.version.ID); err != nil {
			return err
		}
		return auditOn(ctx, tx, by, srv.ID, "pack_update", fmt.Sprintf("%s to %s, %s", u.from, u.version.ID, u.software.Pinned))
	})
	if err != nil {
		return err
	}
	return s.node.UpdatePack(ctx, srv.spec(), u.software.Download, u.PackUpdate)
}

// awaitPack waits until the node is done with server id's update to version,
// and stores how it went: with the new files goes software. If ctx ends
// first, the next one to need the server finds out.
func (s *Service) awaitPack(ctx context.Context, id int64, version modrinth.ID, software loaders.Resolved) {
	tick := time.NewTicker(s.packPoll)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		err := s.endPack(ctx, id, version, software)
		if errors.Is(err, nodeapi.ErrBusy) {
			continue
		}
		if err != nil {
			s.log.Error("store the update of a server's modpack", "server_id", id, "err", err)
		}
		return
	}
}

// endPack ends the update of server id to version, unless its task goes on:
// ErrBusy.
func (s *Service) endPack(ctx context.Context, id int64, version modrinth.ID, software loaders.Resolved) error {
	defer s.locks.lock(id)()
	srv, err := s.Store.Server(ctx, id)
	if err != nil || srv.NextPack != version { // somebody else found out
		return err
	}
	if files, err := s.packEnd(ctx, srv); !files {
		return err
	}
	srv.Software, srv.Jar = software.Pinned, software.Download.File()
	return inTx(ctx, s.db, func(tx *sql.Tx) error {
		if err := update(ctx, tx, srv); err != nil {
			return err
		}
		return s.setNextPack(ctx, tx, id, "")
	})
}

// packPlan is an update of a modpack that has been looked up.
type packPlan struct {
	nodeapi.PackUpdate
	from     modrinth.ID
	version  modrinth.Version
	software software
	mods     []PackMod
	projects map[modrinth.ID]bool // what the pack has, or had
}

// planUpdate looks up what bringing srv to version of its modpack takes.
func (s *Service) planUpdate(ctx context.Context, srv Server, version modrinth.ID) (packPlan, error) {
	if srv.PendingPack != "" {
		return packPlan{}, ErrPackPending
	}
	have, newer, err := s.packVersions(ctx, srv)
	if err != nil {
		return packPlan{}, err
	}
	if _, err := pick(newer, version); err != nil {
		return packPlan{}, err
	}
	v, in, err := s.pack(ctx, version, "")
	if err != nil {
		return packPlan{}, err
	}
	fits, err := s.notOlder(ctx, srv.Software, in.Pinned.Game)
	if err != nil {
		return packPlan{}, err
	}
	if in.Pinned.Loader != srv.Software.Loader || !fits { // Modrinth said otherwise
		return packPlan{}, fmt.Errorf("%w: the modpack is for %s", ErrNotNewer, in.Pinned)
	}
	old, err := s.modrinth.Pack(ctx, have)
	if err != nil {
		return packPlan{}, modrinthError(err)
	}
	p := packPlan{from: have.ID, version: v, software: in}
	p.From, p.Version = old.Pack, string(v.ID)
	return p, s.planMods(ctx, srv, in.pack, &p)
}

// packMod is a mod in a version of a modpack.
type packMod struct {
	file    nodeapi.FileInstall
	version modrinth.Version
}

// modsOf returns the mods among files, a modpack's, by their project. A
// project that has more than one is left out: only the names of their files
// tell which follows which.
func modsOf(files []nodeapi.FileInstall, known map[string]modrinth.Version) map[modrinth.ID]packMod {
	mods, twice := map[modrinth.ID]packMod{}, map[modrinth.ID]bool{}
	for _, f := range files {
		v := known[f.Content.SHA512()]
		if v.Project == "" || f.Dir.String() != modsFolder {
			continue
		}
		_, had := mods[v.Project]
		twice[v.Project] = twice[v.Project] || had
		mods[v.Project] = packMod{file: f, version: v}
	}
	for id, more := range twice {
		if more {
			delete(mods, id)
		}
	}
	return mods
}

// identifyFiles returns the versions that files and the ones that hash to
// sums are of, by their SHA-512. A file whose version Modrinth does not
// know is at least of the project that its address names.
func (s *Service) identifyFiles(ctx context.Context, files []nodeapi.FileInstall, sums ...string) (map[string]modrinth.Version, error) {
	for _, f := range files {
		sums = append(sums, f.Content.SHA512())
	}
	known, err := s.modrinth.Identify(ctx, sums)
	if err != nil {
		return nil, modrinthError(err)
	}
	for _, f := range files {
		if project, ok := modrinth.ProjectOfFile(f.Content.URL()); ok && known[f.Content.SHA512()].Project == "" {
			known[f.Content.SHA512()] = modrinth.Version{Project: project}
		}
	}
	return known, nil
}

// planMods fills in what becomes of srv's mods when its pack has the files of
// to instead of p.From. The names of their files change with their versions,
// so here they go by their projects; the node does the rest by their names.
func (s *Service) planMods(ctx context.Context, srv Server, to nodeapi.Modpack, p *packPlan) error {
	sh, err := s.shelf(ctx, srv, modrinth.Mod)
	if err != nil {
		return err
	}
	known, err := s.identifyFiles(ctx, slices.Concat(p.From.Files(), to.Files()), sh.sums...)
	if err != nil {
		return err
	}
	p.projects = map[modrinth.ID]bool{}
	m := modPlan{packPlan: p, sh: sh, known: known, before: modsOf(p.From.Files(), known), after: modsOf(to.Files(), known)}
	var files []nodeapi.FileInstall
	for _, f := range to.Files() {
		if f, ok := m.next(f); ok {
			files = append(files, f)
		}
	}
	for _, f := range p.From.Files() {
		m.drop(f)
	}
	delete(p.projects, "") // of files that Modrinth does not know
	p.To, err = nodeapi.ParseModpack(to.URL(), to.SHA512(), files)
	return err
}

// modPlan is a packPlan whose mods are being worked out.
type modPlan struct {
	*packPlan
	sh            shelf // the server's mods
	known         map[string]modrinth.Version
	before, after map[modrinth.ID]packMod
}

// next plans the file f of the new version, and returns it as the server gets
// it. ok is false if it doesn't.
func (m modPlan) next(f nodeapi.FileInstall) (_ nodeapi.FileInstall, ok bool) {
	project := m.known[f.Content.SHA512()].Project
	m.projects[project] = true
	next, isMod := m.after[project]
	old, had := m.before[project]
	if !isMod || next.file != f || old.file == f { // or the pack changes nothing about it
		return f, true
	}
	mod := m.sh.becomes(project, old, next, m.known)
	if had && !mod.there { // its owner removed it
		return f, false
	}
	f.Off = mod.off
	m.Gone = append(m.Gone, mod.gone...)
	m.mods = append(m.mods, PackMod{Project: modrinth.Project{ID: project}, From: mod.from, To: next.version})
	return f, true
}

// drop plans the file f of the old version, if it is a mod that the new one
// lacks. The node removes it.
func (m modPlan) drop(f nodeapi.FileInstall) {
	v := m.known[f.Content.SHA512()]
	m.projects[v.Project] = true
	_, isMod := m.before[v.Project]
	_, stays := m.after[v.Project]
	if isMod && !stays && slices.Contains(m.sh.sums, f.Content.SHA512()) {
		m.mods = append(m.mods, PackMod{Project: modrinth.Project{ID: v.Project}, From: v})
	}
}

// serverMod is a mod of a modpack as a server has it.
type serverMod struct {
	there bool
	from  modrinth.Version   // the server's, or the pack's if somebody changed it
	off   bool               // all of its files are
	gone  []nodeapi.PackFile // those that go when the pack updates it, besides the pack's own
}

// becomes says how sh has a mod of project whose pack goes from old, zero if
// it is new to the pack, to next. Its owner may have another version.
func (sh shelf) becomes(project modrinth.ID, old, next packMod, known map[string]modrinth.Version) serverMod {
	var mod serverMod
	for i, item := range sh.items {
		name, sum := nodeapi.SwitchName(item.File, false), sh.sums[i]
		v, patched := old.identify(name, known[sum])
		if v.Project != project {
			continue
		}
		if !mod.there {
			mod = serverMod{there: true, from: v, off: true}
		}
		mod.off = mod.off && item.Off
		if next.placed(name) || old.placed(name) && sum == old.file.Content.SHA512() { // the node sees to it
			continue
		}
		if at, err := sh.folder.Join(item.File); err == nil { // it has that name already
			mod.gone = append(mod.gone, nodeapi.PackFile{Path: at, SHA512: sum, Aside: patched})
		}
	}
	return mod
}

// identify returns v, the version of a file called name, or m's if Modrinth
// doesn't know that file and it has m's name: somebody patched it.
func (m packMod) identify(name string, v modrinth.Version) (_ modrinth.Version, patched bool) {
	if v.Project == "" && m.placed(name) {
		return m.version, true
	}
	return v, false
}

// placed reports whether m's file is called name.
func (m packMod) placed(name string) bool { return m.file.Content.File() == name }

// packItems returns what tells the mods of srv's modpack, if it has one, from
// the ones of its owner.
func (s *Service) packItems(ctx context.Context, srv Server) (func(Item) bool, error) {
	if srv.Pack == "" {
		return func(Item) bool { return false }, nil
	}
	v, err := s.packVersion(ctx, srv)
	if err != nil {
		return nil, err
	}
	p, err := s.modrinth.Pack(ctx, v)
	if err != nil {
		return nil, modrinthError(err)
	}
	known, err := s.identifyFiles(ctx, p.Files)
	if err != nil {
		return nil, err
	}
	projects := map[modrinth.ID]bool{}
	for _, f := range p.Files {
		projects[known[f.Content.SHA512()].Project] = true
	}
	return func(i Item) bool { return i.Version.Project != "" && projects[i.Version.Project] }, nil
}
