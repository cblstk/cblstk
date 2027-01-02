package templates

// The view models the templates render. Package web builds them; a template
// only reads fields and decides nothing.

// StateView is a server's state block: its badge and the actions it allows.
type StateView struct {
	Name     string // what the ids of its buttons start with
	Target   string // what an action replaces, as a selector
	Label    string // the state's name, always shown as text
	Class    string // CSS class for the state's colour
	StateURL string // polled for a fresh StateView
	StartURL string
	StopURL  string
	Active   bool // the server has a process
	Control  bool // the user may start and stop the server: show the buttons
	CanStart bool
	CanStop  bool
	Keys     bool   // the page is about this server: keys start and stop it
	Players  string // how many are on, "" while there is no process or it isn't known
	Memory   string // how much it uses, as Players
	Error    string // the last action's failure, if any
}

// ServerListPage is the start page.
type ServerListPage struct {
	List       ServersView
	CanCreate  bool            // the user may create servers: link to the form
	NewRelease *NewReleaseView // nil unless there is one and the user may know

	ReleaseCheck *SwitchView // nil unless there is a check and the user may turn it on and off

	Running string // the cblstk that runs, with its version for admins
	Source  Link   // its source code
}

// ServersView are the servers on the start page: few as cards, many as rows.
type ServersView struct {
	URL     string // polled for a fresh ServersView
	Rows    bool
	Servers []ServerItem
	Control bool   // the user may start and stop one of them
	Empty   string // what to say if there are none
}

// ServerItem is a server on the start page. Link leads to its first page.
type ServerItem struct {
	Link
	State   StateView
	Players string
	Memory  string // what it uses, or may use
	Port    int
}

// SwitchView is a button that turns something, such as the check for new releases, on or
// off.
type SwitchView struct {
	Text         string // what cblstk does now
	Button       string
	Icon         Icon
	URL          string // POST Field with Value
	Field, Value string
}

// NewReleaseView says that a newer cblstk is out.
type NewReleaseView struct {
	Text     string
	Page     Link   // the release, on GitHub
	Commands string // the shell commands that update to it, "" if there are none for this install
}

// NewServerPage is the form for a new server, its values as typed.
type NewServerPage struct {
	PacksURL string       // GET: the modpacks to make it of
	Pack     *NewPackView // the one it is made of; then there is no choice of software
	Loaders  []Option
	Software SoftwareView
	Name     string
	Machine  MachineView
	Owner    string
	EULA     bool
	Problems []string // why the server was not created
}

// NewPackView is the version of a modpack that a new server is made of. If it
// could not be looked up, there is only Version.
type NewPackView struct {
	Version  string // its ID, for the form
	Pack     Link   // its page
	Icon     string
	Software string // what the server will run
	Java     string // which Java that needs, if known
}

// SoftwareView is the versions to choose from, in the forms that create and
// upgrade a server.
type SoftwareView struct {
	Loader   string
	URL      string // GET with loader and version: a fresh SoftwareView
	Versions []Option
	Java     string // which Java the chosen version needs, if known
	Unstable string // that the chosen version has no stable build, to be accepted
	Accepted bool   // it was accepted already
	Error    string // why there are no versions
}

// Option is one choice of a list.
type Option struct {
	Value, Label string
	Selected     bool
}

// ServerHead is what is above every page of a server: its name, its state and its
// tabs. Link leads to its first page.
type ServerHead struct {
	Link
	State StateView
	Tabs  []Place // those the user may open
}

// OverviewPage is the first page of a server.
type OverviewPage struct {
	Server   ServerHead
	Software string // "" for a jar of the server's own
	Dir      string // shown only when set: for admins
	MemMB    int
	Port     int
	Stats    StatsView
	Install  *InstallView // for owners, nil for a jar of the server's own
	Console  ConsoleView
}

// ConsoleView is a server's console.
type ConsoleView struct {
	URL        string // the console WebSocket, relative to the page's origin
	CanCommand bool   // the user may send console commands: show the input
	Small      bool   // it shares its page
}

// ConsolePage is the console of a server on a page of its own.
type ConsolePage struct {
	Server  ServerHead
	Console ConsoleView
}

// BackupsPage is the backups of a server, and for its owners when they are made.
type BackupsPage struct {
	Server   ServerHead
	Backups  BackupsView
	Schedule *SettingsView // nil unless the user may change it
	Copying  *SwitchView   // nil unless they may, and there is a storage for copies

	CopyingNotice string // what the last use of Copying did
}

// ServerSettingsPage is a server's own settings, for its owners and admins.
type ServerSettingsPage struct {
	Server ServerHead
	Parts  []Tab // of the settings; this is one of them
	Edit   EditView
	Sleep  SettingsView
}

// AccessPage is who may do what on a server, for its owners and admins.
type AccessPage struct {
	Server ServerHead
	Parts  []Tab
	Access AccessView
}

// DeletePage deletes a server, for admins.
type DeletePage struct {
	Server ServerHead
	Parts  []Tab
	Delete DeleteView
}

// DeleteView is the form that deletes a server.
type DeleteView struct {
	URL   string // POST confirm, the server's name
	Name  string
	Error string // why it was not deleted
}

// EditView is a server's own section, for owners and admins: its name, its
// software, and the machine's values.
type EditView struct {
	URL      string // POST the fields to change
	Name     string
	NameNote Note

	Machine     *MachineView // nil unless the user is an admin
	MachineNote Note

	Software       string       // what cblstk installed, "" for a jar of the server's own: then nothing below is set
	Install        *InstallView // how that went
	Upgrade        *UpgradeView // the open upgrade form, if asked for
	UpgradeURL     string       // GET: the upgrade form
	UpgradePageURL string       // GET: the page of the settings with it, without JavaScript
	SoftwareNote   Note
}

// Note is what the last use of a form did, or why it was refused.
type Note struct {
	Notice   string
	Problems []string
}

// MachineView is what only admins change of a server.
type MachineView struct {
	Memory   SettingField
	Port     SettingField
	Java     string
	JavaArgs string
}

// UpgradeView is the form that upgrades a server.
type UpgradeView struct {
	URL      string // POST version
	Software SoftwareView
	Check    UpgradeCheckView // of the chosen version
}

// InstallView is a server's install block.
type InstallView struct {
	URL     string // GET: a fresh InstallView; POST: install again
	Refresh string // hx-trigger: on a new state, and every 2 s while a task runs
	Task    string // what is being installed, if anything
	Failed  string // that the last install failed
	Retry   string // the label of the button to install again, "" for none
	Error   string // why installing again was refused
	Hidden  bool   // there is nothing to say, and the page is not about installs
}

// SettingsView is a form with some of a server's settings, each value as it shows
// it, with its bounds. Each form has only some of them.
type SettingsView struct {
	Note

	URL   string // POST the ones it has
	Sleep SettingField
	Every SettingField
	Keep  SettingField
}

// SettingField is one number of a form.
type SettingField struct {
	Value    string // as stored, or as the user typed it
	Min, Max string
}

// BackupsView is a server's backups block, for operators and better.
type BackupsView struct {
	URL        string // GET: a fresh BackupsView; POST: back up now
	Refresh    string // hx-trigger: on a new state, and every 2 s while a task runs
	Task       string // what the node is doing with the world, if anything
	Last       string // how the last task ended, without a failure's cause
	LastFailed bool   // it failed
	Notice     string // what the last action did
	Error      string // why the last action failed, or why there is no list
	CanBackUp  bool
	Owner      bool            // show Download, Restore and Delete
	Confirm    *RestoreConfirm // a restore to confirm, if asked for
	Rows       []BackupRow     // newest first
	Offsite    bool            // say of each if it is copied off-site
}

// BackupRow is one backup in the list, or the off-site copy that is left of it.
// The addresses of what it doesn't have are "".
type BackupRow struct {
	ID             string // its own among them, for the ids of its buttons
	Label          string // when it was made
	Kind           string // manual or scheduled
	Size           string
	DownloadURL    string
	RestoreURL     string // POST; asks to confirm without confirm=yes
	DeleteURL      string // POST
	CanRestore     bool   // no task runs, and no process uses the world
	Offsite        string // if it is copied
	RestoreCopyURL string // as RestoreURL
	DeleteCopyURL  string // POST
	DeleteAsk      string // what is asked before each of the two
	DeleteCopyAsk  string
}

// RestoreConfirm asks whether to replace the world with a backup.
type RestoreConfirm struct {
	What          string // the backup or its copy, by when it was made
	URL           string // POST confirm=yes to restore
	AskPassphrase bool   // the copy needs another than the stored one: POST passphrase too
}

// StatsView is a server's stats block. Every value is formatted in Go.
type StatsView struct {
	URL        string // polled for a fresh StatsView
	Running    bool   // the server has a process: show its numbers and graphs
	Memory     string
	CPU        string // of the whole machine
	Players    string
	Uptime     string
	MonthHours string
	// The last hour, as SVG polyline points in a 360 by 40 box: memory, and
	// the players while their count was known.
	MemoryPoints  string
	PlayersPoints string
	Error         string // the stats could not be read
}

// AccessView is who has which role on a server, for its owners and admins.
type AccessView struct {
	Grants    []GrantRow
	Revoked   Note     // what the last revoking did
	RevokeURL string   // POST username
	Granted   Note     // what the last granting did
	Username  string   // as typed, if that was refused
	Roles     []Option // the roles the user may grant, weakest first
	GrantURL  string   // POST username and role
}

// GrantRow is one user's role on a server.
type GrantRow struct {
	Username  string
	Role      string
	CanRevoke bool // the user may revoke this role: show the button
}

// AccountPage is the logged-in user's account page.
type AccountPage struct {
	TOTP          bool     // two-factor login is on: offer to turn it off
	TOTPKey       string   // with it off, the set-up key, in base32
	TOTPURI       string   // the otpauth link for TOTPKey, drawn as a QR code
	RecoveryCodes []string // the codes just made, shown this once
	RecoveryLeft  int      // with it on, how many codes are not used yet
	Passkeys      []PasskeyRow
	PasskeyHost   string // the host name passkeys are for; "" if none work at this address
	NewPasskey    string // the browser's options for the passkey to make now, in JSON
	NoPassword    bool   // a login provider made the account: it can confirm no change, so offer none
	LoginBy       string // the providers where the user has linked an account
	Linked        []LinkRow
	Linkable      []LinkRow      // providers where the user has linked none yet
	LinkOnlyAt    string         // the one address where linking works, if it isn't this one
	Continue      ProviderButton // where to go now to link an account, if URL is not ""
	Notice        string         // what the last change did
	Error         string         // why the last change failed
}

// LinkRow is a login provider and, if the user has linked an account there,
// what they are called there.
type LinkRow struct {
	ID   int64
	Name string
	As   string // "" if not linked or not known
}

// ProviderButton is a link that goes to a login provider.
type ProviderButton struct {
	Name string
	URL  string
}

// PasskeyRow is one of the user's passkeys.
type PasskeyRow struct {
	ID       int64
	Name     string
	Added    string // a day
	LastUsed string // a day, or never
}

// UsersPage is the admins' user list.
type UsersPage struct {
	Users    []UserRow
	Notice   string // what the last change did
	Password string // a generated password, shown once after Notice
	Error    string // why the last change failed
	New      NewUser
}

// NewUser is the form for a new user, as typed if it was refused.
type NewUser struct {
	Username string
	Admin    bool
}

// UserRow is one user in the list.
type UserRow struct {
	Username   string
	Admin      bool
	Disabled   bool
	TOTP       bool
	NoPassword bool   // only a login provider logs them in
	Self       bool   // the viewer: no disable or admin removal offered
	ActionURL  string // the user's actions are POSTed to ActionURL/<action>
}

// resetQuestion says what a new password for u changes.
func (u UserRow) resetQuestion() string {
	if u.NoPassword {
		return "Give " + u.Username + " a password? They are logged out, and can log in with it as well as with their linked account."
	}
	return "Give " + u.Username + " a new password? The old one stops working, their passkeys and linked accounts are removed, and they are logged out."
}

// ProvidersPage is where admins set up login providers.
type ProvidersPage struct {
	Providers   []ProviderRow
	New         ProviderForm
	NewCallback string   // the callback address of the next provider added
	Notice      string   // what the last change did
	Problems    []string // why the last change failed
}

// ProviderRow is a login provider that is set up.
type ProviderRow struct {
	Name     string
	Address  string
	Callback string // what to register there
	Links    string // how many users have linked an account there, as a sentence
	URL      string // changes are POSTed to URL, and URL/remove removes it
	Form     ProviderForm
}

// ProviderForm holds the values of a login provider's form, but for the client
// secret, which is never shown.
type ProviderForm struct {
	ID            int64  // 0 for a new one
	Address       string // of a new one: it can't be changed
	Name          string
	ClientID      string
	MakesAccounts bool
}

// AlertsPage is where admins set where alerts go.
type AlertsPage struct {
	Targets []AlertRow    // browsers too
	PushKey string        // what a browser needs to subscribe
	Bot     *AlertBotView // nil unless a Telegram bot waits for its chat
	Name    string        // as typed, after a target could not be added
	Notice  string        // what the last change did
	Error   string        // why the last change failed
}

// AlertRow is a place where alerts go.
type AlertRow struct {
	Name   string
	Place  string // the kind, and the host or the bot
	Last   string // how the last alert went, as a sentence
	Failed bool   // it did not arrive
	Paused bool   // nothing is sent there
	URL    string // POST URL/test sends a test there, and URL/remove removes it
}

// AlertBotView is a Telegram bot that waits for Code from the chat that alerts
// shall go to.
type AlertBotView struct {
	Name     string
	Code     string
	ChatURL  string // sends the code from a chat with the bot
	GroupURL string // adds the bot to a group and sends the code there
}

// OffsitePage is where backups are copied to.
type OffsitePage struct {
	Target                       *OffsiteTarget  // nil while there is none
	Machine                      *OffsiteMachine // to confirm; nil for none
	Kinds                        []Tab           // of storage, one of them open
	Storage                      StorageFields
	Keep                         SettingField // how many scheduled copies of a server
	MinPassphrase, MaxPassphrase string       // characters
	Notice                       string       // what the last change did
	Error                        string       // why the last change failed
}

// OffsiteTarget is the storage that is set up.
type OffsiteTarget struct {
	Place       string // the kind, the folder or bucket, and the host
	Fingerprint string // of the machine's key; "" but for SFTP
	Total       string // how much space the copies take, as a sentence
	Last        string // how the last copy went, as a sentence
	Failed      bool   // it was not made
}

// OffsiteMachine is a machine with SFTP that waits for an admin to confirm it.
type OffsiteMachine struct {
	Code        string
	Place       string
	Fingerprint string
	KeyLine     string // to add to authorized_keys there; "" with a password
}

// StorageFields are what the form for a storage begins with: only those of the kind
// that is open are there. They never have the secret.
type StorageFields struct {
	S3     *S3Fields
	SFTP   *SFTPFields
	WebDAV *WebDAVFields
}

// S3Fields are those of the form for S3.
type S3Fields struct {
	Address, Region, Bucket, Key string
}

// SFTPFields are those of the form for a machine with SFTP.
type SFTPFields struct {
	Host, Port, User, Folder string
}

// WebDAVFields are those of the form for WebDAV.
type WebDAVFields struct {
	Address, User string
}

// OlderCopiesPage lists the copies that no server here has.
type OlderCopiesPage struct {
	Copies  []OlderCopyRow
	Total   string        // the size of all Copies
	Listed  bool          // the storage gave Copies
	Confirm *OlderRestore // a restore to confirm, in place of the list
	Notice  string        // what the last change did
	Error   string        // why the last change failed, or why there is no list
}

// OlderCopyRow is one of these copies.
type OlderCopyRow struct {
	Copy   string // its name at the storage, to POST as copy
	Server string // the server's name when it was made
	Folder string // where it is at the storage
	Label  string // when the backup was made
	Kind   string // manual or scheduled
	Size   string
}

// OlderRestore asks into which server to restore a copy.
type OlderRestore struct {
	Copy          string // as in OlderCopyRow
	What          string // its server, and when the backup was made
	Servers       []ServerChoice
	AskPassphrase bool // the copy needs another than the stored one
}

// ServerChoice is a server to choose.
type ServerChoice struct {
	ID, Name string
	Chosen   bool
}

// LoginPage is the login form.
type LoginPage struct {
	Next      string // a local path to go to after logging in
	Username  string // kept after a failed attempt; the password never is
	Recovery  bool   // the failed attempt had a recovery code: show that field
	Passkeys  bool   // they work at this address: offer to log in with one
	Error     string
	Providers []ProviderButton
	NoUsers   bool // nobody can log in yet: say how to make the first admin
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

func onOff(b bool) string {
	if b {
		return "on"
	}
	return "off"
}

// ErrorPage is why there is no other page.
type ErrorPage struct {
	Title string
	Text  string
}
