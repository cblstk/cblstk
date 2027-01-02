package templates

import "git.h0stb3rry.org/cblstk/cblstk/internal/markup"

// ContentPage is a server's content of one kind, and a search for more, for
// its owners and admins.
type ContentPage struct {
	Server ServerHead
	Title  string
	Kinds  []Tab
	Kind   string // for the forms
	URL    string // GET kind, q and page
	// UpdatesURL is the page that updates all kinds at once.
	UpdatesURL string
	Running    bool   // the server has a process: say what that means
	Notice     string // what the last change did
	Error      string // why the last change, or a lookup, failed
	Task       ContentTaskView
	List       ContentListView
	Query      string
	Results    *ResultsView
	// ResultsURL answers GET kind, q, category and sort with a fresh ResultsView.
	ResultsURL string
}

// UpdatesPage is all that is newer for a server, and the button that installs
// it.
type UpdatesPage struct {
	Server  ServerHead
	Back    Link   // the content it was opened from
	Kind    string // of Back, for the form
	URL     string // POST kind
	PackURL string // the server's modpack, whose own mods are left out; "" for none
	Running bool   // the server has a process: say what that means
	Error   string // why that can't be known
	Empty   string // what to say without rows; "" if that is not known
	Rows    []UpdateRow
	Button  string
}

// UpdateRow is a version of a project to install.
type UpdateRow struct {
	Kind    string
	Project Link
	Icon    string
	File    string // the one it replaces, "" for none
	From    string // the version there is, or why there is none
	To      string
}

// ModpackPage is the modpack that a server is made of, and how to update it.
type ModpackPage struct {
	Server   ServerHead
	Kinds    []Tab
	URL      string // GET version: the page with that one picked; POST version and backup
	Software string // what the server runs
	Running  bool   // the server has a process: say what that means
	Error    string // why the last update was not begun, or a lookup failed
	Task     ContentTaskView
	Pack     *ServerPackView // nil while it is being updated, and if it can't be known
}

// ServerPackView is the modpack that a server has.
type ServerPackView struct {
	Project Link
	Icon    string
	Version string
	Latest  bool     // there is nothing to update it to
	Newer   []Option // the versions to pick from
	Refused string   // why the one that is picked can't be had
	Update  *PackUpdateView
}

// PackUpdateView is what an update of a server's modpack changes, and the
// form that begins it.
type PackUpdateView struct {
	Version    string // its ID, for the form
	Button     string
	Unfinished bool   // it was cut short, and all there is to do is to finish it
	Early      string // that it is no finished release, "" if it is
	Software   string // what the server will run, "" if that stays
	Mods       []UpdateRow
	Game       string   // the Minecraft version it is for
	Misfits    []string // the owner's own content that has nothing for Game
	Backup     bool     // back up first is ticked
}

// ContentTaskView is what the node is doing with a server's files.
type ContentTaskView struct {
	URL    string   // GET: a fresh ContentTaskView, every 2 s while Task is set
	Task   string   // what it is doing, if anything
	Last   Sentence // how the last download ended, if there was one
	Failed bool     // it failed
}

// ContentListView is what a server has: rows, or for a resource pack Pack.
type ContentListView struct {
	URL       string // GET: a page with a fresh ContentListView, when a task has ended
	Kind      string
	On        []ContentRow
	Off       []ContentRow // what is switched off, in a group of its own below On
	OffLabel  string       // what the line above Off says
	Empty     string       // what to say when there is nothing; "" if that is not known
	Later     bool         // the files can't be read until the task that runs has ended
	Offline   bool         // Modrinth can't be read, so rows say nothing about versions
	Updates   []string
	UpdateAll string // the label of the button that updates them; "" for none
	UpdateURL string // POST kind and file, one or more
	SwitchURL string // POST kind, to (on or off) and file, one or more
	RemoveURL string // POST kind and file, one or more; for a pack only kind
	Pack      *PackView
}

// ContentRow is a file of content.
type ContentRow struct {
	ID      string // of its row
	File    string
	Size    string
	Project Link   // its page; empty for a file Modrinth doesn't know
	Icon    string // the address of its icon, "" for none
	Side    string // who needs it
	Version string
	Update  string // the newer version, if there is one
	Misfit  string // that nothing of it fits the server
	Unknown bool   // Modrinth doesn't know it
	Chosen  bool   // its box is ticked
	// NeedsOff says what it needs that is switched off, "" for nothing.
	NeedsOff string
}

// PackView is the resource pack a server asks its players to use.
type PackView struct {
	Link    Link
	Icon    string
	Require string // whether players may refuse it
}

// ResultsView is a page of what a search found, and the choices of
// categories to search in and of its order.
type ResultsView struct {
	Pending string // GET: the ResultsView to show, not looked up yet; then the rest is empty
	Error   string // why there is nothing; then the rest is empty
	Title   string
	Nothing string // what to say without rows
	URL     string // GET kind, q, category and sort: a fresh ResultsView
	Filters []Filter
	Rows    []ResultRow
	Page    string // which page this is, if there are more
	Older   PageLink
	Newer   PageLink
}

// PageLink leads to another page of results; it is empty if there is none.
type PageLink struct {
	URL  string // the whole page
	Part string // GET: only its ResultsView
}

// Filter is a choice that narrows a search or sorts it, such as one category
// of a kind of them, or any.
type Filter struct {
	ID      string
	Name    string // the field it is sent as
	Label   string
	Options []Option
}

// ResultRow is a project a search found.
type ResultRow struct {
	Offer       Link // the page that installs it
	Icon        string
	Author      string
	Description string
	Side        string
	Downloads   string
	Sorted      string // what else it was sorted by, "" for nothing
}

// OfferPage is a project to install, and what that takes.
type OfferPage struct {
	Server      ServerHead
	Back        Link // the content of its kind
	Project     Link // its page on Modrinth
	Icon        string
	Description string
	Side        string
	Kind        string
	ID          string
	URL         string   // GET kind, project and version: the offer of another version
	Versions    []Option // to pick from
	Problem     string   // why there is nothing to install, if so
	ProblemID   string   // which problem, for tests
	Install     *InstallOffer
	Pack        *PackOffer // in place of Install, for a modpack
	Tabs        []Tab
	Tab         string // the one that is shown, for the form
	About       *AboutView
}

// AboutView is what there is to read about a project: its facts, and what
// one tab shows. That is Error, or Nothing, or one of the others.
type AboutView struct {
	Facts    []Fact
	Links    []Link // where its author sends people
	Error    string // why Modrinth can't be read
	Nothing  string // that there is nothing to show, or why
	Body     []markup.Node
	Gallery  []ShotView
	Versions []VersionView
	More     string // that there are more versions
}

// Fact is a line about a project, with a link if URL is set.
type Fact struct {
	Label string
	Text  string
	URL   string
}

// ShotView is an image in a project's gallery, by the addresses of a small
// one and of the whole.
type ShotView struct {
	Preview     string
	Full        string
	Title       string
	Description string
}

// VersionView is a version of a project, and what its author says is new:
// Notes, or why there are none.
type VersionView struct {
	Pick      Link // the page with this version to install
	Published string
	Notes     []markup.Node
	Problem   string
}

// InstallOffer is the form that installs a version.
type InstallOffer struct {
	URL       string // POST kind, project, version, and require for a resource pack
	Version   string
	Button    string
	Replaces  string // what it replaces, and what that takes; "" if nothing
	Needs     []Need
	Missing   []Link
	Conflicts []Link
	Off       []Link // what it needs that is switched off
	// Unfinished says what of it is no finished release, "" if all is.
	Unfinished string
	Pack       bool // ask whether players may refuse it
}

// PackOffer leads to the form for a new server made of a modpack.
type PackOffer struct {
	URL        string // GET pack: the form
	Version    string
	Button     string
	Unfinished string // that it is no finished release, "" if it is
}

// Need is a project that is installed along, in Version.
type Need struct {
	Project Link
	Version string
}

// UpgradeCheckView says what of a server's content has nothing for the
// Minecraft version chosen in the upgrade form around it.
type UpgradeCheckView struct {
	URL     string // GET version: a fresh UpgradeCheckView
	Trigger string // hx-trigger
	Status  string // that it is being checked, or can't be
	Failed  bool
	Fits    string // that all is well
	Version string
	Misfits []string
	Unknown []string
}
