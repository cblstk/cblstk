package panel

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/alert"
	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
	"git.h0stb3rry.org/cblstk/cblstk/internal/offsite"
	"git.h0stb3rry.org/cblstk/cblstk/internal/offsite/offsitetest"
)

const (
	auto   = nodeapi.BackupAuto
	manual = nodeapi.BackupManual
)

// realBackup is backupAt with the size that the fake node's content has.
func realBackup(minutes int, kind nodeapi.BackupKind) nodeapi.Backup {
	b := backupAt(minutes, kind)
	b.Size = int64(len("backup " + b.Name.String()))
	return b
}

// has gives server id the backups in list on the node, newest first.
func (f *fixture) has(id int64, list ...nodeapi.Backup) {
	f.node.mu.Lock()
	defer f.node.mu.Unlock()
	if f.node.backups == nil {
		f.node.backups = map[int64]nodeapi.Backups{}
	}
	f.node.backups[id] = nodeapi.Backups{List: list}
}

// copying runs CopyOffsite until the test ends, or end is called.
func (f *fixture) copying(t *testing.T) (end func()) {
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		f.svc.CopyOffsite(ctx)
	}()
	end = func() { cancel(); <-done }
	t.Cleanup(end)
	return end
}

// copyOfBackup is the name of the copy of server id's backup b.
func copyOfBackup(id int64, server string, b nodeapi.Backup) string {
	return fmt.Sprintf("%d/%s.%s.tar.gz.age", id, b.Name, server)
}

func (f *fixture) wantStored(t *testing.T, step string, b *bucket, want ...string) {
	t.Helper()
	synctest.Wait()
	slices.Sort(want)
	if got := f.stored(t, b); !slices.Equal(got, want) {
		t.Errorf("%s: the storage has\n%q\nwant\n%q", step, got, want)
	}
}

// pass lets d go by, and waits until all that happened in it is done.
func pass(d time.Duration) {
	time.Sleep(d)
	synctest.Wait()
}

func TestParseCopyFile(t *testing.T) {
	install := "cblstk-" + strings.Repeat("a2", 13)
	tests := []struct {
		give string
		ok   bool
	}{
		{give: install + "/7/20261209T090000Z-auto.my-server.tar.gz.age", ok: true},
		{give: install + "/9223372036854775807/20261209T090000Z-manual.x.tar.gz.age", ok: true},
		{give: install + "/9223372036854775808/20261209T090000Z-manual.x.tar.gz.age"},
		{give: install + "/0/20261209T090000Z-auto.x.tar.gz.age"},
		{give: install + "/07/20261209T090000Z-auto.x.tar.gz.age"},
		{give: install + "/7/20261309T090000Z-auto.x.tar.gz.age"},
		{give: install + "/7/20261209T090000Z-auto.X.tar.gz.age"},
		{give: install + "/7/20261209T090000Z-auto..tar.gz.age"},
		{give: install + "/7/20261209T090000Z-auto.x.tar.gz"},
		{give: install + "/7/a/20261209T090000Z-auto.x.tar.gz.age"},
		{give: install + "/7/../20261209T090000Z-auto.x.tar.gz.age"},
		{give: install + "/7/20261209T090000Z-auto.x.tar.gz.age\n"},
		{give: "x" + install + "/7/20261209T090000Z-auto.x.tar.gz.age"},
		{give: "other/7/20261209T090000Z-auto.x.tar.gz.age"},
		{give: ""},
	}
	for _, tt := range tests {
		got, err := ParseCopyFile(tt.give)
		if !tt.ok {
			if !errors.Is(err, offsite.ErrNotFound) {
				t.Errorf("ParseCopyFile(%q) = %v, %v; want ErrNotFound", tt.give, got, err)
			}
			continue
		}
		if err != nil || got.String() != tt.give {
			t.Errorf("ParseCopyFile(%q) = %v, %v", tt.give, got, err)
		}
	}
	got, _ := ParseCopyFile(tests[0].give)
	if got.Server() != "my-server" || got.Backup().String() != "20261209T090000Z-auto" {
		t.Errorf("it is a copy of %s of %s", got.Backup(), got.Server())
	}
}

func TestPlanCopies(t *testing.T) {
	copyAt := func(minutes int, kind nodeapi.BackupKind, deleted bool) madeCopy {
		return madeCopy{Copy: Copy{CopyFile: CopyFile{base: copyName{backup: backupAt(minutes, kind).Name}}}, deleted: deleted}
	}
	there := func(minutes int, kind nodeapi.BackupKind) madeCopy { return copyAt(minutes, kind, false) }
	gone := func(minutes int, kind nodeapi.BackupKind) madeCopy { return copyAt(minutes, kind, true) }
	tests := []struct {
		name     string
		backups  []nodeapi.Backup
		made     []madeCopy
		keep     int
		wantSend []int // minutes
		wantDrop []int
	}{
		{name: "nothing", keep: 2},
		{
			name:    "the first time: every manual one, and as many scheduled ones as are kept",
			backups: []nodeapi.Backup{backupAt(-1, auto), backupAt(-2, manual), backupAt(-3, auto), backupAt(-4, auto), backupAt(-5, manual)},
			keep:    2, wantSend: []int{-1, -2, -3, -5},
		},
		{
			name:    "a new one: the oldest copy goes only once it is there",
			backups: []nodeapi.Backup{backupAt(-1, auto), backupAt(-2, auto), backupAt(-3, auto)},
			made:    []madeCopy{there(-2, auto), there(-3, auto)},
			keep:    2, wantSend: []int{-1},
		},
		{
			name:    "one too many",
			backups: []nodeapi.Backup{backupAt(-1, auto)},
			made:    []madeCopy{there(-1, auto), there(-2, manual), there(-3, auto), there(-4, auto), there(-5, manual), there(-6, auto)},
			keep:    2, wantDrop: []int{-4, -6},
		},
		{
			name:    "deleted on purpose: neither sent again, nor an older one in its place",
			backups: []nodeapi.Backup{backupAt(-1, auto), backupAt(-2, manual), backupAt(-3, auto), backupAt(-4, auto)},
			made:    []madeCopy{gone(-1, auto), gone(-2, manual), there(-3, auto)},
			keep:    2,
		},
		{
			name: "deleted ones don't count among those there",
			made: []madeCopy{gone(-1, auto), there(-2, auto), there(-3, auto), there(-4, auto)},
			keep: 2, wantDrop: []int{-4},
		},
		{
			name:    "more to keep than before",
			backups: []nodeapi.Backup{backupAt(-1, auto), backupAt(-2, auto), backupAt(-3, auto), backupAt(-4, auto)},
			made:    []madeCopy{there(-1, auto)},
			keep:    3, wantSend: []int{-2, -3},
		},
		{
			name:    "copies that are all that is left",
			backups: []nodeapi.Backup{backupAt(-1, auto)},
			made:    []madeCopy{there(-1, auto), there(-2, auto), there(-3, manual)},
			keep:    2,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			minutes := func(n nodeapi.BackupName) int { return int(n.At().Sub(t0) / time.Minute) }
			var send, drop []int
			gotSend, gotDrop := planCopies(tt.backups, tt.made, tt.keep)
			for _, b := range gotSend {
				send = append(send, minutes(b.Name))
			}
			for _, c := range gotDrop {
				drop = append(drop, minutes(c.Backup()))
			}
			if !slices.Equal(send, tt.wantSend) || !slices.Equal(drop, tt.wantDrop) {
				t.Errorf("planCopies = send %v, drop %v; want %v, %v", send, drop, tt.wantSend, tt.wantDrop)
			}
		})
	}
}

func TestCopyOffsite(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, seedDemo, seedOther)
		in := withInbox(t, f, "ntfy.sh")
		e := withStorage(f, "a.example")
		var sent []string
		a1, m2, a3, b4 := realBackup(-1, auto), realBackup(-2, manual), realBackup(-3, auto), realBackup(-4, manual)
		f.has(1, a1, m2, a3)
		f.has(2, b4)
		f.copying(t)
		pass(time.Hour)
		if len(f.node.tasks) != 0 {
			t.Errorf("without a storage: %q", f.node.tasks)
		}

		f.copyTo(t, "a.example", 1)
		e["a.example"].on(recorder(&sent))
		f.wantStored(t, "at once", e["a.example"], copyOfBackup(1, "demo", a1), copyOfBackup(1, "demo", m2), copyOfBackup(2, "another", b4))
		name := f.install(t) + "/" + copyOfBackup(1, "demo", m2)
		if got := decrypted(t, e, "a.example", name, passphrase); got != "backup "+m2.Name.String() {
			t.Errorf("a copy has %q", got)
		}
		if o, err := f.svc.Offsite(t.Context(), CLI); err != nil || o.Last != (Delivery{At: time.Now()}) {
			t.Errorf("the last copy = %+v, %v; want it now", o.Last, err)
		}

		// A new one takes the place of the oldest scheduled one, with the name
		// that its server has by now.
		mustExec(t, f, `UPDATE servers SET name = 'smp' WHERE id = 1`)
		a0 := realBackup(0, auto)
		f.has(1, a0, a1, m2, a3)
		pass(time.Minute)
		f.wantStored(t, "a minute later", e["a.example"], copyOfBackup(1, "smp", a0), copyOfBackup(1, "demo", m2), copyOfBackup(2, "another", b4))
		if got := f.query(t, `SELECT group_concat(coalesce(user_id, 'none') || ' ' || server_id || ' ' || detail) FROM audit_log WHERE action = 'copy_delete'`); got != "none 1 "+a1.Name.String() {
			t.Errorf("audit rows = %q, want the copy that went", got)
		}

		// What was copied isn't asked for or sent again, whatever happens to the
		// backups.
		sent = nil
		f.has(1)
		pass(time.Hour)
		f.wantStored(t, "without the backups", e["a.example"], copyOfBackup(1, "smp", a0), copyOfBackup(1, "demo", m2), copyOfBackup(2, "another", b4))
		wantAlerts(t, in, "all along")
		if len(sent) != 0 || f.logs.Len() != 0 {
			t.Errorf("sent again: %q; logs: %s", sent, f.logs)
		}
	})
}

func TestCopyOffsite_NewestFirst(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, seedDemo, seedOther)
		e := withStorage(f, "a.example")
		f.copyTo(t, "a.example", 7)
		var sent []string
		e["a.example"].on(recorder(&sent))
		f.has(1, realBackup(-1, manual), realBackup(-4, auto))
		f.has(2, realBackup(-2, auto), realBackup(-3, manual))
		f.copying(t)
		synctest.Wait()
		want := []string{
			"20261209T095900Z-manual.demo.tar.gz.age", "20261209T095800Z-auto.another.tar.gz.age",
			"20261209T095700Z-manual.another.tar.gz.age", "20261209T095600Z-auto.demo.tar.gz.age",
		}
		if !slices.Equal(sent, want) {
			t.Errorf("sent\n%q\nwant\n%q", sent, want)
		}
	})
}

// A server whose owner switched it off gets no new copies. It keeps its old
// ones, but no more than are kept of any other.
func TestCopyOffsite_SwitchedOff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, seedDemo)
		e := withStorage(f, "a.example")
		old, older := realBackup(-2, auto), realBackup(-3, auto)
		f.has(1, old, older)
		f.copyTo(t, "a.example", 2)
		f.copying(t)
		f.wantStored(t, "on", e["a.example"], copyOfBackup(1, "demo", old), copyOfBackup(1, "demo", older))
		if err := f.svc.SwitchCopying(t.Context(), CLI, 1, false); err != nil {
			t.Fatal(err)
		}
		f.has(1, realBackup(-1, auto), old, older)
		pass(time.Hour)
		f.wantStored(t, "off", e["a.example"], copyOfBackup(1, "demo", old), copyOfBackup(1, "demo", older))
		if err := f.svc.ChangeOffsite(t.Context(), CLI, "", 1); err != nil {
			t.Fatal(err)
		}
		pass(time.Minute)
		f.wantStored(t, "off, and fewer to keep", e["a.example"], copyOfBackup(1, "demo", old))
	})
}

// A storage that is out of order for a day is reported once and asked less and
// less often.
func TestCopyOffsite_Fails(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, seedDemo)
		in := withInbox(t, f, "ntfy.sh")
		e := withStorage(f, "a.example")
		f.copyTo(t, "a.example", 7)
		last := time.Now()
		var waits []time.Duration // between one try, which asks a few times, and the next
		e["a.example"].on(func(w http.ResponseWriter, r *http.Request) bool {
			if wait := time.Since(last); wait > 30*time.Second {
				waits = append(waits, wait)
			}
			last = time.Now()
			return down(w, r)
		})
		b := realBackup(-1, auto)
		f.has(1, b)
		f.copying(t)
		pass(4 * time.Hour)
		m := time.Minute
		if want := []time.Duration{m, 2 * m, 4 * m, 8 * m, 16 * m, 32 * m, 60 * m, 60 * m}; !slices.Equal(waits, want) {
			t.Errorf("waited %v, want %v", waits, want)
		}
		wantAlerts(t, in, "it fails", "ntfy.sh: "+alert.Message{Event: alert.CopyFailed, Server: "demo"}.Text())
		if o, err := f.svc.Offsite(t.Context(), CLI); err != nil || o.Last.Problem != "503 SlowDown: s0mewhere is out of order" {
			t.Errorf("the last copy = %+v, %v; want why it failed", o.Last, err)
		}
		logs := f.logs.String()
		if !strings.Contains(logs, "server=demo") || !strings.Contains(logs, "a.example") || strings.Contains(logs, e["a.example"].Secret) || strings.Contains(logs, passphrase) {
			t.Errorf("logs = %s, want the server and the storage, and no secret", logs)
		}

		e["a.example"].on(nil)
		pass(time.Hour)
		f.wantStored(t, "it works", e["a.example"], copyOfBackup(1, "demo", b))
		wantAlerts(t, in, "it works", "ntfy.sh: "+alert.Message{Event: alert.CopyWorks, Server: "demo"}.Text())
	})
}

// Setting the storage up again, such as with a secret that is right, doesn't
// wait for the next try.
func TestCopyOffsite_StartsOver(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, seedDemo)
		e := withStorage(f, "a.example")
		f.copyTo(t, "a.example", 7)
		e["a.example"].on(down)
		b := realBackup(-1, auto)
		f.has(1, b)
		f.copying(t)
		pass(4 * time.Hour)
		e["a.example"].on(nil)
		f.copyTo(t, "a.example", 7)
		f.wantStored(t, "at once", e["a.example"], copyOfBackup(1, "demo", b))
	})
}

// One backup that can't be copied doesn't keep the others from it.
func TestCopyOffsite_OneFails(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, seedDemo, seedOther)
		in := withInbox(t, f, "ntfy.sh")
		e := withStorage(f, "a.example")
		bad, good, other := realBackup(-1, manual), realBackup(-2, manual), realBackup(-3, manual)
		bad.Size++ // it has fewer bytes than the node says
		f.has(1, bad, good)
		f.has(2, other)
		f.copyTo(t, "a.example", 7)
		f.copying(t)
		pass(2 * time.Minute)
		f.wantStored(t, "soon", e["a.example"], copyOfBackup(1, "demo", good), copyOfBackup(2, "another", other))
		if got := in.take(); len(got) == 0 || got[0] != "ntfy.sh: "+(alert.Message{Event: alert.CopyFailed, Server: "demo"}).Text() {
			t.Errorf("alerts = %q, want that it failed", got)
		}
		if strings.Contains(f.logs.String(), "server=another") {
			t.Errorf("logs = %s", f.logs)
		}
	})
}

func TestCopyOffsite_NodeFails(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, seedDemo)
		withStorage(f, "a.example")
		f.copying(t)
		synctest.Wait()
		f.node.err = errors.New("node down")
		f.copyTo(t, "a.example", 7)
		pass(30 * time.Second)
		if got := f.logs.String(); strings.Count(got, "node down") != 1 {
			t.Errorf("logs = %s, want the failure", got)
		}
	})
}

// What changes while a copy is on its way.
func TestCopyOffsite_Meanwhile(t *testing.T) {
	b := realBackup(-1, manual)
	tests := []struct {
		name  string
		do    func(*testing.T, *fixture)
		wantA []string // at the storage that it is on its way to
		wantB []string // at another one
	}{
		{name: "nothing", do: func(*testing.T, *fixture) {}, wantA: []string{copyOfBackup(1, "demo", b)}},
		{
			name: "the backup is deleted", wantA: []string{copyOfBackup(1, "demo", b)},
			do: func(_ *testing.T, f *fixture) { f.has(1) },
		},
		{
			name: "the server is deleted, and its copy stays", wantA: []string{copyOfBackup(1, "demo", b)},
			do: func(t *testing.T, f *fixture) {
				f.has(1)
				if err := f.svc.Delete(t.Context(), CLI, 1, "demo"); err != nil {
					t.Error(err)
				}
			},
		},
		{
			name: "another storage", wantB: []string{copyOfBackup(1, "demo", b)},
			do: func(t *testing.T, f *fixture) { f.copyTo(t, "b.example", 7) },
		},
		{
			name: "no storage",
			do: func(t *testing.T, f *fixture) {
				if err := f.svc.RemoveOffsite(t.Context(), CLI); err != nil {
					t.Error(err)
				}
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newFixture(t, seedDemo)
				in := withInbox(t, f, "ntfy.sh")
				e := withStorage(f, "a.example", "b.example")
				f.copyTo(t, "a.example", 7)
				install := f.install(t)
				f.has(1, b)
				going := make(chan struct{})
				e["a.example"].on(func(_ http.ResponseWriter, r *http.Request) bool {
					if r.Method != http.MethodPut {
						return false
					}
					select {
					case <-going:
						return false
					case <-r.Context().Done():
						return true
					}
				})
				f.copying(t)
				synctest.Wait() // the copy is on its way
				tt.do(t, f)
				synctest.Wait()
				close(going)
				pass(10 * time.Minute)
				for host, want := range map[string][]string{"a.example": tt.wantA, "b.example": tt.wantB} {
					var got []string
					for name := range e[host].Files() {
						got = append(got, strings.TrimPrefix(name, install+"/"))
					}
					if !slices.Equal(got, want) {
						t.Errorf("%s has %q, want %q", host, got, want)
					}
				}
				wantAlerts(t, in, "all along")
				if f.logs.Len() != 0 {
					t.Errorf("logs = %s", f.logs)
				}
			})
		})
	}
}

// A backup can go between the look at the list and its copy.
func TestCopyOffsite_BackupIsGone(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, seedDemo)
		in := withInbox(t, f, "ntfy.sh")
		e := withStorage(f, "a.example")
		f.has(1, realBackup(-1, manual))
		f.node.taskErr = fmt.Errorf("open: %w", nodeapi.ErrNoBackup)
		f.copying(t)
		synctest.Wait()
		f.copyTo(t, "a.example", 7)
		pass(90 * time.Second)
		f.wantStored(t, "never", e["a.example"])
		wantAlerts(t, in, "never")
		if len(f.node.tasks) != 2 || f.logs.Len() != 0 {
			t.Errorf("asked for it %d times in 90 s, and logged %q", len(f.node.tasks), f.logs)
		}
	})
}

// What an upload cut short left goes before the first copy, once. One that a
// storage doesn't list is no reason not to copy.
func TestCopyOffsite_CleansUp(t *testing.T) {
	for _, refuses := range []bool{false, true} {
		t.Run(fmt.Sprintf("the storage refuses: %t", refuses), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newFixture(t, seedDemo)
				e := withStorage(f, "a.example")
				f.copyTo(t, "a.example", 7)
				lists := 0
				e["a.example"].on(func(w http.ResponseWriter, r *http.Request) bool {
					if r.Method != http.MethodGet || !r.URL.Query().Has("uploads") {
						return false
					}
					lists++
					if refuses {
						offsitetest.Refuse(w, http.StatusNotImplemented, "NotImplemented", "")
					}
					return refuses
				})
				first, second := realBackup(-2, manual), realBackup(-1, manual)
				f.has(1, first)
				f.copying(t)
				pass(time.Minute)
				f.has(1, second, first)
				pass(2 * time.Minute)
				f.wantStored(t, "both", e["a.example"], copyOfBackup(1, "demo", first), copyOfBackup(1, "demo", second))
				if logged := strings.Contains(f.logs.String(), "unfinished uploads"); logged != refuses || !refuses && lists != 1 {
					t.Errorf("asked %d times, and logged %q", lists, f.logs)
				}
			})
		})
	}
}

// Old copies that can't be deleted are tried again, and new ones still made.
func TestCopyOffsite_CantDelete(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, seedDemo)
		e := withStorage(f, "a.example")
		f.copyTo(t, "a.example", 1)
		old, b := realBackup(-2, auto), realBackup(-1, auto)
		f.has(1, old)
		f.copying(t)
		synctest.Wait()
		e["a.example"].on(func(w http.ResponseWriter, r *http.Request) bool {
			if r.Method != http.MethodDelete {
				return false
			}
			offsitetest.Refuse(w, http.StatusForbidden, "AccessDenied", "")
			return true
		})
		f.has(1, b, old)
		pass(time.Hour)
		f.wantStored(t, "refused", e["a.example"], copyOfBackup(1, "demo", b), copyOfBackup(1, "demo", old))
		if got := strings.Count(f.logs.String(), "AccessDenied"); got != 6 {
			t.Errorf("logged %d times in an hour, want at growing waits", got)
		}
		e["a.example"].on(nil)
		pass(time.Hour)
		f.wantStored(t, "allowed", e["a.example"], copyOfBackup(1, "demo", b))
	})
}

// A shutdown ends a copy, which is no failure.
func TestCopyOffsite_Shutdown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, seedDemo)
		in := withInbox(t, f, "ntfy.sh")
		e := withStorage(f, "a.example")
		f.copyTo(t, "a.example", 7)
		f.has(1, realBackup(-1, manual))
		e["a.example"].on(func(_ http.ResponseWriter, r *http.Request) bool {
			if r.Method == http.MethodPut {
				<-r.Context().Done()
			}
			return false
		})
		end := f.copying(t)
		synctest.Wait()
		start := time.Now()
		end()
		wantAlerts(t, in, "the end")
		if f.logs.Len() != 0 || time.Since(start) != 0 {
			t.Errorf("it took %v, and logged %q", time.Since(start), f.logs)
		}
	})
}
