package alert

import "testing"

func TestText(t *testing.T) {
	tests := []struct {
		give Message
		want string
	}{
		{give: Message{Event: Crashed, Server: "survival", ExitCode: 137}, want: "survival crashed with exit code 137."},
		{give: Message{Event: Crashed, Server: "survival", ExitCode: -1}, want: "survival crashed: its process was killed."},
		{give: Message{Event: Runs, Server: "survival"}, want: "survival runs again after its crash."},
		{give: Message{Event: BackupFailed, Server: "survival"}, want: "A scheduled backup of survival failed. cblstk's log says why, and it is tried again every minute."},
		{give: Message{Event: BackupWorks, Server: "survival"}, want: "Scheduled backups of survival work again."},
		{give: Message{Event: CopyFailed, Server: "survival"}, want: "An off-site copy of survival failed. cblstk's log says why, and it is tried again."},
		{give: Message{Event: CopyWorks, Server: "survival"}, want: "Off-site copies of survival work again."},
		{give: Message{Event: Test}, want: "This is a test: alerts from cblstk arrive here."},
	}
	for _, tt := range tests {
		t.Run(string(tt.give.Event), func(t *testing.T) {
			if got := tt.give.Text(); got != tt.want {
				t.Errorf("Text = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestOver(t *testing.T) {
	for give, want := range map[Event]Event{Crashed: Runs, BackupFailed: BackupWorks, CopyFailed: CopyWorks, Test: Test} {
		if got := give.Over(); got != want {
			t.Errorf("%s is over with %s, want %s", give, got, want)
		}
	}
}
