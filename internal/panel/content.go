package panel

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"git.h0stb3rry.org/cblstk/cblstk/internal/modrinth"
	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
)

var (
	// ErrModrinth means Modrinth could not be read: it is down, or answers
	// something else.
	ErrModrinth = errors.New("can't read Modrinth right now")
	// ErrInstalled means there is nothing to change: the server has that
	// version, or the newest.
	ErrInstalled = errors.New("the server has that version already")
	// ErrNothingChosen means a change to no file at all.
	ErrNothingChosen = errors.New("nothing was chosen")
)

// defaultWorld is the world folder of a server that does not name one.
const defaultWorld = "world"

// NoServer stands for the server that is yet to be made in the methods that
// look for content: they look for modpacks, and for admins only.
const NoServer int64 = 0

// Every method here needs owner or better, as those of files do: a mod is
// code that runs on the server. Nothing about content is stored. What a
// server has is what is in its folders, which Modrinth knows by its hashes.

// Item is a file of content that a server has.
type Item struct {
	File    string // its name in its folder
	Size    int64
	Project modrinth.Project // zero for a file Modrinth does not know
	Version modrinth.Version // zero for a file Modrinth does not know
	Fits    bool             // the project has something for the server's Minecraft version
	Update  modrinth.Version // what is newer, if anything is
	Off     bool             // it is switched off: there, but not used
	// NeedsOff is what it needs that is switched off.
	NeedsOff []modrinth.Project
}

// ContentList is a server's content of one kind.
type ContentList struct {
	Items   []Item
	Offline bool // Modrinth can't be read, so the items are only files
}

// ContentSearch is what to look for on Modrinth.
type ContentSearch struct {
	Words      string // "" for everything, the most popular first
	Categories []modrinth.Category
	Sort       modrinth.Sort
	Page       int // from 1
}

// ContentFound is a page of what a search found, and the categories that
// there are to search in: none if they can't be read.
type ContentFound struct {
	modrinth.Found
	Groups []modrinth.CategoryGroup
}

// Need is a version that another one needs.
type Need struct {
	Project modrinth.Project
	Version modrinth.Version
}

// Offer is a project that a server could install, and what that takes.
type Offer struct {
	Project   modrinth.Project
	Versions  []modrinth.Version // to pick from, newest first
	Version   modrinth.Version   // the one picked; zero if there are none, and then so is the rest
	Installed modrinth.Version   // the one the server has, if any
	Replaces  string             // its file
	Needs     []Need             // what is installed along
	Missing   []modrinth.Project // what it needs that has nothing for this server
	Conflicts []modrinth.Project // what it does not go with
	Off       []modrinth.Project // what it needs that the server has, switched off
}

// shelf is where a server keeps content of one kind, and what is there.
type shelf struct {
	srv    Server
	target modrinth.Target
	folder nodeapi.FilePath
	items  []Item
	sums   []string // of items
}

// contentTarget is what content of kind k for srv is looked for.
func contentTarget(srv Server, k modrinth.Kind) (modrinth.Target, error) {
	if srv.Software.Loader == "" {
		return modrinth.Target{}, ErrOwnJar
	}
	k, err := modrinth.ParseKind(srv.Software.Loader, string(k))
	return modrinth.Target{Kind: k, Loader: srv.Software.Loader, Game: srv.Software.Game}, err
}

// contentFolder is where srv keeps files of kind k.
func (s *Service) contentFolder(ctx context.Context, srv Server, k modrinth.Kind) (nodeapi.FilePath, error) {
	switch k {
	case modrinth.Mod:
		return nodeapi.ParseFilePath("mods")
	case modrinth.Plugin:
		return nodeapi.ParseFilePath("plugins")
	case modrinth.DataPack:
		f, _, err := s.readProperties(ctx, srv)
		if err != nil {
			return nodeapi.FilePath{}, err
		}
		world, _ := f.Get("level-name")
		if world == "" {
			world = defaultWorld
		}
		return nodeapi.ParseFilePath(world + "/datapacks")
	}
	return nodeapi.FilePath{}, fmt.Errorf("%w: no folder for a %s", modrinth.ErrUnknownKind, k)
}

// shelf returns srv's content of kind k, as files.
func (s *Service) shelf(ctx context.Context, srv Server, k modrinth.Kind) (shelf, error) {
	target, err := contentTarget(srv, k)
	if err != nil {
		return shelf{}, err
	}
	sh := shelf{srv: srv, target: target}
	if sh.folder, err = s.contentFolder(ctx, srv, k); err != nil {
		return shelf{}, err
	}
	files, err := s.node.SumFiles(ctx, srv.spec(), sh.folder)
	if err != nil && !errors.Is(err, nodeapi.ErrNoFile) {
		return shelf{}, err
	}
	for _, f := range files {
		if k.IsFile(f.Name) {
			sh.items = append(sh.items, Item{File: f.Name, Size: f.Size, Off: nodeapi.SwitchedOff(f.Name)})
			sh.sums = append(sh.sums, f.SHA512)
		}
	}
	return sh, nil
}

// identify looks up which versions sh's files are.
func (s *Service) identify(ctx context.Context, sh *shelf) error {
	known, err := s.modrinth.Identify(ctx, sh.sums)
	for i, sum := range sh.sums {
		sh.items[i].Version = known[sum]
	}
	return modrinthError(err)
}

// updates looks up what is newer than sh's files.
func (s *Service) updates(ctx context.Context, sh *shelf) error {
	latest, err := s.modrinth.Latest(ctx, sh.target, sh.sums, false)
	if err != nil {
		return modrinthError(err)
	}
	releases, err := s.modrinth.Latest(ctx, sh.target, sh.sums, true)
	if err != nil {
		return modrinthError(err)
	}
	for i, sum := range sh.sums {
		item := &sh.items[i]
		_, item.Fits = latest[sum]
		item.Update = newer(item.Version, releases[sum], latest[sum])
	}
	return nil
}

// newer is what follows have, if anything: a later release, or if have is
// none itself, what is newest of any channel.
func newer(have, release, newest modrinth.Version) modrinth.Version {
	switch {
	case release.Published.After(have.Published):
		return release
	case have.Channel != modrinth.Release && newest.Published.After(have.Published):
		return newest
	}
	return modrinth.Version{}
}

// versions are the versions Modrinth knows in sh.
func (sh shelf) versions() []modrinth.Version {
	var list []modrinth.Version
	for _, i := range sh.items {
		if i.Version.ID != "" {
			list = append(list, i.Version)
		}
	}
	return list
}

// of returns sh's item of project, if it has one: one that is on, if it has
// more.
func (sh shelf) of(project modrinth.ID) Item {
	var found Item
	for _, i := range sh.items {
		if i.Version.Project == project && (found.File == "" || found.Off) {
			found = i
		}
	}
	return found
}

// needsOff returns the projects that v needs and that sh has, but switched
// off.
func (sh shelf) needsOff(v modrinth.Version) []modrinth.ID {
	var list []modrinth.ID
	for _, need := range v.Needs {
		if !need.Conflict && need.Project != "" && sh.of(need.Project).Off {
			list = append(list, need.Project)
		}
	}
	return list
}

// install is v as a file to install, over the file replaces unless that is
// "". It is switched off if that was.
func (sh shelf) install(v modrinth.Version, replaces string) (nodeapi.FileInstall, error) {
	file, _ := v.File(sh.target.Kind) // the client returns no version without one
	i := nodeapi.FileInstall{Content: file.Content, Dir: sh.folder, Off: nodeapi.SwitchedOff(replaces)}
	if replaces == "" {
		return i, nil
	}
	var err error
	i.Replaces, err = sh.folder.Join(replaces)
	return i, err
}

// modrinthError is err, from a lookup, as an ErrModrinth unless it is an
// answer.
func modrinthError(err error) error {
	return lookupError(err, ErrModrinth, modrinth.ErrNotFound, modrinth.ErrTooMuch, modrinth.ErrNoImage, modrinth.ErrInvalidPack)
}

// Content returns server id's content of kind k, which is kept in files.
// When Modrinth can't be read, the files are there all the same.
func (s *Service) Content(ctx context.Context, by Actor, id int64, k modrinth.Kind) (ContentList, error) {
	srv, err := s.allowed(ctx, by, id, RoleOwner)
	if err != nil {
		return ContentList{}, err
	}
	sh, err := s.shelf(ctx, srv, k)
	if err != nil {
		return ContentList{}, err
	}
	if err := s.describe(ctx, &sh); err != nil {
		s.log.Warn("look up a server's content", "server_id", id, "kind", k, "err", err)
		return ContentList{Items: sh.items, Offline: true}, nil
	}
	return ContentList{Items: sh.items}, nil
}

// describe looks up all there is to know about sh's items.
func (s *Service) describe(ctx context.Context, sh *shelf) error {
	if err := s.identify(ctx, sh); err != nil {
		return err
	}
	if err := s.updates(ctx, sh); err != nil {
		return err
	}
	var ids []modrinth.ID
	for _, v := range sh.versions() {
		ids = append(ids, v.Project)
	}
	projects, err := s.projects(ctx, ids)
	for i := range sh.items {
		item := &sh.items[i]
		item.Project = projects[item.Version.Project]
		if !item.Off { // what is off needs nothing
			item.NeedsOff = named(projects, sh.needsOff(item.Version))
		}
	}
	return err
}

// named are the projects with these IDs.
func named(projects map[modrinth.ID]modrinth.Project, ids []modrinth.ID) []modrinth.Project {
	var list []modrinth.Project
	for _, id := range ids {
		list = append(list, projects[id])
	}
	return list
}

// projects returns the projects with these IDs. One that Modrinth no longer
// shows is called by its ID.
func (s *Service) projects(ctx context.Context, ids []modrinth.ID) (map[modrinth.ID]modrinth.Project, error) {
	projects, err := s.modrinth.Projects(ctx, ids)
	if err != nil {
		return nil, modrinthError(err)
	}
	for _, id := range ids {
		if _, ok := projects[id]; !ok {
			projects[id] = modrinth.Project{ID: id, Title: string(id)}
		}
	}
	return projects, nil
}

// FindContent searches Modrinth for content of kind k that fits server id.
func (s *Service) FindContent(ctx context.Context, by Actor, id int64, k modrinth.Kind, search ContentSearch) (ContentFound, error) {
	target, err := s.targetOf(ctx, by, id, k)
	if err != nil {
		return ContentFound{}, err
	}
	found, err := s.modrinth.Search(ctx, target, modrinth.Search{
		Words: search.Words, Categories: search.Categories, Sort: search.Sort, Offset: (max(search.Page, 1) - 1) * modrinth.PageSize,
	})
	if err != nil {
		return ContentFound{}, modrinthError(err)
	}
	groups, err := s.modrinth.Categories(ctx, k)
	if err != nil { // what was found is worth showing without them
		s.log.Warn("list the categories of content", "kind", k, "err", err)
	}
	return ContentFound{Found: found, Groups: groups}, nil
}

// About is what there is to read about a project.
type About struct {
	modrinth.Page
	Authors []string // none if they can't be read
}

// AboutContent returns what Modrinth shows about project, for whoever may
// install it on server id.
func (s *Service) AboutContent(ctx context.Context, by Actor, id int64, k modrinth.Kind, project modrinth.ID) (About, error) {
	if _, err := s.targetOf(ctx, by, id, k); err != nil {
		return About{}, err
	}
	page, err := s.modrinth.Page(ctx, project)
	if err != nil {
		return About{}, modrinthError(err)
	}
	authors, err := s.modrinth.Authors(ctx, project)
	if err != nil { // the rest is worth showing without them
		s.log.Warn("look up a project's authors", "project", project, "err", err)
	}
	return About{Page: page, Authors: authors}, nil
}

// ContentHistory returns the versions of project that fit server id, newest
// first, with their changelogs.
func (s *Service) ContentHistory(ctx context.Context, by Actor, id int64, k modrinth.Kind, project modrinth.ID) ([]modrinth.Version, error) {
	target, err := s.targetOf(ctx, by, id, k)
	if err != nil {
		return nil, err
	}
	list, err := s.modrinth.History(ctx, project, target)
	return list, modrinthError(err)
}

// ContentImage opens an image of Modrinth's, for whoever may see server id's
// content. The caller closes it.
func (s *Service) ContentImage(ctx context.Context, by Actor, id int64, i modrinth.Image) (modrinth.Picture, error) {
	k := modrinth.ResourcePack // every server that has content takes one
	if id == NoServer {
		k = modrinth.Modpack
	}
	if _, err := s.targetOf(ctx, by, id, k); err != nil {
		return modrinth.Picture{}, err
	}
	p, err := s.modrinth.Image(ctx, i)
	return p, modrinthError(err)
}

// targetOf is contentTarget for server id. by needs owner or better, and
// admin for modpacks, which are for NoServer alone.
func (s *Service) targetOf(ctx context.Context, by Actor, id int64, k modrinth.Kind) (modrinth.Target, error) {
	if id == NoServer && k == modrinth.Modpack {
		if !by.Admin {
			return modrinth.Target{}, ErrForbidden
		}
		return modrinth.Target{Kind: k}, nil
	}
	srv, err := s.allowed(ctx, by, id, RoleOwner)
	if err != nil {
		return modrinth.Target{}, err
	}
	return contentTarget(srv, k)
}

// OfferContent says what installing project on server id takes: version, or
// the newest release if that is "", or without a release the newest. Nothing
// is changed.
func (s *Service) OfferContent(ctx context.Context, by Actor, id int64, k modrinth.Kind, project, version modrinth.ID) (Offer, error) {
	if id == NoServer {
		target, err := s.targetOf(ctx, by, id, k)
		if err != nil {
			return Offer{}, err
		}
		return s.offer(ctx, shelf{target: target}, project, version)
	}
	srv, err := s.allowed(ctx, by, id, RoleOwner)
	if err != nil {
		return Offer{}, err
	}
	target, err := contentTarget(srv, k)
	if err != nil {
		return Offer{}, err
	}
	if k == modrinth.ResourcePack { // it is a setting: no file, and it needs nothing
		return s.offer(ctx, shelf{srv: srv, target: target}, project, version)
	}
	sh, err := s.shelf(ctx, srv, k)
	if err != nil {
		return Offer{}, err
	}
	if err := s.identify(ctx, &sh); err != nil {
		return Offer{}, err
	}
	return s.offer(ctx, sh, project, version)
}

// offer is OfferContent for a server that has sh.
func (s *Service) offer(ctx context.Context, sh shelf, project, version modrinth.ID) (o Offer, err error) {
	if o.Versions, err = s.modrinth.Versions(ctx, project, sh.target); err != nil {
		return Offer{}, modrinthError(err)
	}
	if version == "" {
		o.Version, _ = modrinth.Newest(o.Versions)
	} else if o.Version, err = pick(o.Versions, version); err != nil {
		return Offer{}, err
	}
	have := sh.of(project)
	o.Installed, o.Replaces = have.Version, have.File
	var plan modrinth.Plan
	alone := sh.target.Kind == modrinth.ResourcePack || sh.target.Kind == modrinth.Modpack
	if o.Version.ID != "" && !alone {
		if plan, err = s.modrinth.Plan(ctx, sh.target, o.Version, sh.versions()); err != nil {
			return Offer{}, modrinthError(err)
		}
	}
	return o, s.name(ctx, &o, sh, project, plan)
}

// pick returns the version of list called want.
func pick(list []modrinth.Version, want modrinth.ID) (modrinth.Version, error) {
	i := slices.IndexFunc(list, func(v modrinth.Version) bool { return v.ID == want })
	if i < 0 {
		return modrinth.Version{}, fmt.Errorf("version %s for this server: %w", want, modrinth.ErrNotFound)
	}
	return list[i], nil
}

// name fills in the projects of o, an offer of project that takes plan on a
// server that has sh.
func (s *Service) name(ctx context.Context, o *Offer, sh shelf, project modrinth.ID, plan modrinth.Plan) error {
	var off []modrinth.ID
	for _, v := range plan.Add {
		off = append(off, sh.needsOff(v)...)
	}
	slices.Sort(off)
	off = slices.Compact(off)
	conflicts := slices.DeleteFunc(plan.Conflicts, func(id modrinth.ID) bool { return sh.of(id).Off }) // it does nothing
	ids := slices.Concat([]modrinth.ID{project}, plan.Missing, conflicts, off)
	for _, v := range plan.Add {
		ids = append(ids, v.Project)
	}
	projects, err := s.projects(ctx, ids)
	if err != nil {
		return err
	}
	o.Project = projects[project]
	for _, v := range plan.Add {
		if v.Project != project {
			o.Needs = append(o.Needs, Need{Project: projects[v.Project], Version: v})
		}
	}
	o.Missing, o.Conflicts, o.Off = named(projects, plan.Missing), named(projects, conflicts), named(projects, off)
	return nil
}

// InstallContent has the node install version of project on server id, over
// the version it has, with everything that needs. It is installed once the
// node's task has ended.
func (s *Service) InstallContent(ctx context.Context, by Actor, id int64, k modrinth.Kind, project, version modrinth.ID) error {
	return s.changeContent(ctx, by, id, k, func(sh shelf) ([]Change, error) {
		if version == "" {
			return nil, fmt.Errorf("no version: %w", modrinth.ErrNotFound)
		}
		if slices.ContainsFunc(sh.items, func(i Item) bool { return i.Version.ID == version }) {
			return nil, ErrInstalled
		}
		list, err := s.modrinth.Versions(ctx, project, sh.target)
		if err != nil {
			return nil, modrinthError(err)
		}
		v, err := pick(list, version)
		if err != nil {
			return nil, err
		}
		have := sh.versions()
		return s.installs(ctx, sh, v, sh.of(project), &have)
	})
}

// UpdateContent has the node install what is newer than each of files, the
// names of server id's content of kind k. Those that are the newest already
// are left as they are.
func (s *Service) UpdateContent(ctx context.Context, by Actor, id int64, k modrinth.Kind, files []string) error {
	return s.changeContent(ctx, by, id, k, func(sh shelf) ([]Change, error) {
		if len(files) == 0 {
			return nil, ErrNothingChosen
		}
		return s.updating(ctx, sh, func(i Item) bool { return slices.Contains(files, i.File) })
	})
}

// updating is what updating the items of sh that chosen picks takes.
func (s *Service) updating(ctx context.Context, sh shelf, chosen func(Item) bool) ([]Change, error) {
	if err := s.updates(ctx, &sh); err != nil {
		return nil, err
	}
	have := sh.versions()
	var all []Change
	for _, item := range sh.items {
		if item.Update.ID == "" || !chosen(item) {
			continue
		}
		list, err := s.installs(ctx, sh, item.Update, item, &have)
		if err != nil {
			return nil, err
		}
		all = append(all, list...)
	}
	return all, nil
}

// Change is a version of content to install, in place of the one that the
// server has of it, if any.
type Change struct {
	Kind    modrinth.Kind
	File    string           // what it replaces, "" for nothing or a resource pack
	Project modrinth.Project // only its ID, but in what Updates returns
	From    modrinth.Version // zero for what the others need, and the server lacks
	To      modrinth.Version
	install nodeapi.FileInstall // zero for a resource pack
}

// installs is what installing v over old, unless that is zero, takes on a
// server that has have, to which it adds what it installs.
func (s *Service) installs(ctx context.Context, sh shelf, v modrinth.Version, old Item, have *[]modrinth.Version) ([]Change, error) {
	plan, err := s.modrinth.Plan(ctx, sh.target, v, *have)
	if err != nil {
		return nil, modrinthError(err)
	}
	*have = append(*have, plan.Add...)
	var list []Change
	for _, add := range plan.Add {
		c := Change{Kind: sh.target.Kind, File: old.File, Project: modrinth.Project{ID: add.Project}, From: old.Version, To: add}
		if c.install, err = sh.install(add, old.File); err != nil {
			return nil, err
		}
		list = append(list, c)
		old = Item{} // only v replaces something
	}
	return list, nil
}

// changeContent has the node install what choose returns for server id's
// content of kind k, for by, and audits it.
func (s *Service) changeContent(ctx context.Context, by Actor, id int64, k modrinth.Kind, choose func(shelf) ([]Change, error)) error {
	// Alone, so that no upgrade changes the Minecraft version meanwhile.
	return s.alone(ctx, by, id, RoleOwner, func(srv Server) error {
		sh, err := s.shelf(ctx, srv, k)
		if err != nil {
			return err
		}
		if err := s.identify(ctx, &sh); err != nil {
			return err
		}
		list, err := choose(sh)
		if err != nil {
			return err
		}
		if len(list) == 0 {
			return ErrInstalled
		}
		return s.installAll(ctx, by, srv, list)
	})
}

// installAll has the node install the files of list on srv, and audits it.
func (s *Service) installAll(ctx context.Context, by Actor, srv Server, list []Change) error {
	files := make([]nodeapi.FileInstall, 0, len(list))
	for _, c := range list {
		files = append(files, c.install)
	}
	what, err := describeInstalls(files)
	if err != nil {
		return err
	}
	if err := s.node.InstallFiles(ctx, srv.spec(), files); err != nil {
		return err
	}
	s.audit(ctx, by, srv.ID, "content_install", what)
	return nil
}

// describeInstalls says, for the audit log, which files list installs.
func describeInstalls(list []nodeapi.FileInstall) (string, error) {
	var what []string
	for _, i := range list {
		p, err := i.Path()
		if err != nil {
			return "", err
		}
		line := p.String()
		if !i.Replaces.IsRoot() {
			line += " over " + i.Replaces.String()
		}
		what = append(what, line)
	}
	return strings.Join(what, ", "), nil
}

// RemoveContent removes files, names of server id's content of kind k. The
// node refuses while the server runs.
func (s *Service) RemoveContent(ctx context.Context, by Actor, id int64, k modrinth.Kind, files []string) error {
	return s.eachContent(ctx, by, id, k, files, func(srv Server, p nodeapi.FilePath) error {
		if err := s.node.RemoveFile(ctx, srv.spec(), p); err != nil {
			return fmt.Errorf("remove %s: %w", p, err)
		}
		s.audit(ctx, by, id, "content_remove", p.String())
		return nil
	})
}

// SwitchContent switches files, names of server id's content of kind k, on
// or off. One that is so already stays as it is. The node refuses while the
// server runs, and to take a name that is taken.
func (s *Service) SwitchContent(ctx context.Context, by Actor, id int64, k modrinth.Kind, files []string, on bool) error {
	action := "content_off"
	if on {
		action = "content_on"
	}
	return s.eachContent(ctx, by, id, k, files, func(srv Server, p nodeapi.FilePath) error {
		to, err := p.Dir().Join(nodeapi.SwitchName(p.Name(), !on))
		if err != nil || to == p {
			return err
		}
		if err := s.node.MoveFile(ctx, srv.spec(), p, to); err != nil {
			return fmt.Errorf("switch %s: %w", p, err)
		}
		s.audit(ctx, by, id, action, nodeapi.SwitchName(p.String(), false))
		return nil
	})
}

// eachContent has change do something to each of files, names of server id's
// content of kind k, once all of them are known to be that.
func (s *Service) eachContent(ctx context.Context, by Actor, id int64, k modrinth.Kind, files []string, change func(Server, nodeapi.FilePath) error) error {
	srv, err := s.allowed(ctx, by, id, RoleOwner)
	if err != nil {
		return err
	}
	if _, err := contentTarget(srv, k); err != nil {
		return err
	}
	if len(files) == 0 {
		return ErrNothingChosen
	}
	folder, err := s.contentFolder(ctx, srv, k)
	if err != nil {
		return err
	}
	paths, err := contentPaths(folder, k, files)
	if err != nil {
		return err
	}
	for _, p := range paths {
		if err := change(srv, p); err != nil {
			return err
		}
	}
	return nil
}

// contentPaths are files, names of content of kind k, in folder.
func contentPaths(folder nodeapi.FilePath, k modrinth.Kind, files []string) ([]nodeapi.FilePath, error) {
	paths := make([]nodeapi.FilePath, 0, len(files))
	for _, name := range files {
		p, err := folder.Join(name)
		if err != nil {
			return nil, err
		}
		if !k.IsFile(name) {
			return nil, fmt.Errorf("%w: %q is no %s", nodeapi.ErrInvalidFilePath, name, k)
		}
		paths = append(paths, p)
	}
	return paths, nil
}
