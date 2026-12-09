package templates

// The view models the templates render. Package web builds them; a template
// only reads fields and decides nothing.

// StateView is a server's state block: its badge and the actions it allows.
type StateView struct {
	Label    string // the state's name, always shown as text
	Class    string // CSS class for the state's colour
	StateURL string // polled for a fresh StateView
	StartURL string
	StopURL  string
	CanStart bool
	CanStop  bool
	Error    string // the last action's failure, if any
}

// ServerRow is one line of the server list.
type ServerRow struct {
	Name       string
	URL        string
	StateLabel string
	StateClass string
	MemMB      int
	Port       int
}

// ServerPage is the page of one server.
type ServerPage struct {
	Name       string
	Dir        string
	MemMB      int
	Port       int
	State      StateView
	ConsoleURL string // the console WebSocket, relative to the page's origin
}
