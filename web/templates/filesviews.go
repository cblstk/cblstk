package templates

// Link is a link with its text.
type Link struct {
	Label, URL string
}

// FilesPage is a folder of a server, for its owners and admins.
type FilesPage struct {
	Server    Link
	Trail     []Link // the folders down to this one, the server's own first
	Rows      []FileRow
	More      string       // that the list is cut short
	Empty     string       // what to say of a folder without rows
	Running   bool         // the server has a process: say what that means
	Notice    string       // what the last change did
	Error     string       // why the last change, or the list, failed
	Path      string       // the folder, for the forms
	UploadURL string       // POST replace and file parts
	FolderURL string       // POST path and name
	Leftovers *CleanUpView // nil when upgrades left nothing
}

// FileRow is one entry of a folder. An empty URL is a thing the entry
// doesn't offer.
type FileRow struct {
	Name        string
	Folder      bool
	OpenURL     string // the folder's own page
	EditURL     string
	DownloadURL string
	ItemURL     string // the page that renames and deletes it
	Size        string
	Modified    string
}

// CleanUpView is what upgrades left behind, and the form that removes it.
type CleanUpView struct {
	URL   string // POST
	Names []string
}

// FileEditPage is a text file in an editor.
type FileEditPage struct {
	Server   Link
	Folder   Link
	Path     string
	Content  string // as in the file, or as typed when saving failed
	Sum      string
	CRLF     string // "1" if the file's lines end in \r\n
	URL      string // POST path, sum, crlf and content
	AgainURL string // GET: the file as it is now, when it has changed
	Running  bool
	Error    string // why it was not saved
}

// FileItemPage renames and deletes one file or folder.
type FileItemPage struct {
	Server    Link
	Folder    Link
	Path      string
	MoveURL   string // POST path and to
	RemoveURL string // POST path
}
