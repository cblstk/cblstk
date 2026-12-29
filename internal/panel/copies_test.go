package panel

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
	"git.h0stb3rry.org/cblstk/cblstk/internal/offsite"
	"git.h0stb3rry.org/cblstk/cblstk/internal/offsite/offsitetest"
)

// putCopy puts a copy at the storage at host, called name there, whose content
// is "from " and its name.
func putCopy(t *testing.T, e elsewhere, host, name, passphrase string) CopyFile {
	t.Helper()
	storage, err := offsite.Client{Transport: e, WorkFactor: cheap}.Open(bucketAt(t, host))
	if err != nil {
		t.Fatal(err)
	}
	content := "from " + name
	if err := storage.Put(t.Context(), name, strings.NewReader(content), int64(len(content)), passphrase); err != nil {
		t.Fatal(err)
	}
	file, err := ParseCopyFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return file
}

func names(list []Copy) []string {
	var all []string
	for _, c := range list {
		all = append(all, c.Backup().String()+" of "+c.Server())
	}
	return all
}

func (f *fixture) nodeTasks() []string {
	f.node.mu.Lock()
	defer f.node.mu.Unlock()
	return slices.Clone(f.node.tasks)
}

// copiedFixture has a scheduled backup and one by hand of server 1, both
// copied, and a new one that waits.
func copiedFixture(t *testing.T) (f *fixture, e elsewhere, byHand, scheduled nodeapi.Backup) {
	f = newAccessFixture(t)
	e = withStorage(f, "a.example")
	f.copyTo(t, "a.example", 7)
	byHand, scheduled = realBackup(-1, manual), realBackup(-2, auto)
	f.has(1, byHand, scheduled)
	end := f.copying(t)
	synctest.Wait()
	end()
	// CopyOffsite has ended, as at a shutdown, but the tests go on.
	f.svc.offsite.restoring, f.svc.offsite.endRestores = context.WithCancel(context.Background())
	t.Cleanup(f.svc.offsite.endRestores)
	f.node.tasks = nil
	return f, e, byHand, scheduled
}

func TestCopies(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, _, byHand, scheduled := copiedFixture(t)
		owner := accessActors["owner"]
		fresh := realBackup(0, auto)
		f.has(1, fresh, scheduled) // the one by hand is gone here
		got, err := f.svc.Copies(t.Context(), owner, 1)
		want := []string{byHand.Name.String() + " of demo", scheduled.Name.String() + " of demo"}
		if err != nil || !got.On || !slices.Equal(names(got.List), want) || !slices.Equal(got.Waiting, []nodeapi.BackupName{fresh.Name}) {
			t.Errorf("Copies = %+v, %v; want %q and %v waiting", got, err, want, fresh.Name)
		}
		if got.List[0].Size != byHand.Size {
			t.Errorf("its size is %d, want %d", got.List[0].Size, byHand.Size)
		}

		if err := f.svc.DeleteCopy(t.Context(), owner, 1, scheduled.Name); err != nil {
			t.Fatal(err)
		}
		if err := f.svc.SwitchCopying(t.Context(), owner, 1, false); err != nil {
			t.Fatal(err)
		}
		got, err = f.svc.Copies(t.Context(), owner, 1)
		if err != nil || !got.On || !slices.Equal(names(got.List), want[:1]) || got.Waiting != nil {
			t.Errorf("Copies = %+v, %v; want %q and none waiting", got, err, want[:1])
		}
		if err := f.svc.RemoveOffsite(t.Context(), CLI); err != nil {
			t.Fatal(err)
		}
		if got, err := f.svc.Copies(t.Context(), owner, 1); err != nil || got.On || got.List != nil || got.Waiting != nil {
			t.Errorf("Copies without a storage = %+v, %v; want none", got, err)
		}
	})
}

// The total is of the copies that are there, of all servers, and is known
// without asking the storage.
func TestOffsite_Total(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, e, byHand, scheduled := copiedFixture(t)
		e["a.example"].on(down)
		wantTotal := func(when string, want int64) {
			t.Helper()
			if got, err := f.svc.Offsite(t.Context(), CLI); err != nil || got.Total != want {
				t.Errorf("%s: the total is %d, %v; want %d", when, got.Total, err, want)
			}
		}
		wantTotal("two copies", byHand.Size+scheduled.Size)
		mustExec(t, f, `INSERT INTO offsite_copies (server_id, name, size, copied_at) VALUES (2, '20261209T090000Z-auto.other.tar.gz.age', 1000, 'c')`)
		wantTotal("one of another server", byHand.Size+scheduled.Size+1000)

		e["a.example"].on(nil)
		if err := f.svc.DeleteCopy(t.Context(), CLI, 1, byHand.Name); err != nil {
			t.Fatal(err)
		}
		wantTotal("one deleted", scheduled.Size+1000)
		mustExec(t, f, `DELETE FROM offsite_copies`)
		wantTotal("none", 0)
	})
}

// A copy that was deleted isn't made again, though its backup is still here.
func TestDeleteCopy(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, e, byHand, scheduled := copiedFixture(t)
		owner := accessActors["owner"]
		if err := f.svc.DeleteCopy(t.Context(), owner, 1, byHand.Name); err != nil {
			t.Fatal(err)
		}
		f.copying(t)
		pass(time.Hour)
		f.wantStored(t, "an hour later", e["a.example"], copyOfBackup(1, "demo", scheduled))
		if got := f.query(t, `SELECT group_concat(user_id || ' ' || server_id || ' ' || detail) FROM audit_log WHERE action = 'copy_delete'`); got != "2 1 "+byHand.Name.String() {
			t.Errorf("audit rows = %q", got)
		}
		for what, err := range map[string]error{
			"delete it again":  f.svc.DeleteCopy(t.Context(), owner, 1, byHand.Name),
			"restore it":       f.svc.RestoreCopy(t.Context(), owner, 1, byHand.Name, ""),
			"another server's": f.svc.DeleteCopy(t.Context(), CLI, 2, scheduled.Name),
		} {
			if !errors.Is(err, offsite.ErrNotFound) {
				t.Errorf("%s = %v, want ErrNotFound", what, err)
			}
		}
	})
}

func TestRestoreCopy(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, e, byHand, scheduled := copiedFixture(t)
		owner := accessActors["owner"]
		install := f.install(t)
		if err := f.svc.RestoreCopy(t.Context(), owner, 1, scheduled.Name, ""); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if got, want := f.nodeTasks(), []string{"restore 1 from a copy: backup " + scheduled.Name.String()}; !slices.Equal(got, want) {
			t.Errorf("the node was asked for %q, want %q", got, want)
		}
		wantAudit := "2 1 " + install + "/" + copyOfBackup(1, "demo", scheduled)
		if got := f.query(t, `SELECT group_concat(user_id || ' ' || server_id || ' ' || detail) FROM audit_log WHERE action = 'copy_restore'`); got != wantAudit {
			t.Errorf("audit rows = %q, want %q", got, wantAudit)
		}

		// One from before the passphrase was changed.
		if err := f.svc.ChangeOffsite(t.Context(), CLI, "a new passphrase", 7); err != nil {
			t.Fatal(err)
		}
		for _, wrong := range []string{"", "not that one either"} {
			if err := f.svc.RestoreCopy(t.Context(), owner, 1, byHand.Name, wrong); !errors.Is(err, offsite.ErrPassphrase) {
				t.Errorf("with the passphrase %q: %v, want ErrPassphrase", wrong, err)
			}
		}
		if err := f.svc.RestoreCopy(t.Context(), owner, 1, byHand.Name, passphrase); err != nil {
			t.Errorf("with the old passphrase: %v", err)
		}
		synctest.Wait()
		if got := f.nodeTasks(); len(got) != 2 {
			t.Errorf("the node was asked for %q, want two restores", got)
		}

		// One that someone deleted at the storage.
		e["a.example"].on(func(w http.ResponseWriter, _ *http.Request) bool {
			offsitetest.Refuse(w, http.StatusNotFound, "NoSuchKey", "")
			return true
		})
		if err := f.svc.RestoreCopy(t.Context(), owner, 1, byHand.Name, passphrase); !errors.Is(err, offsite.ErrNotFound) {
			t.Errorf("one that isn't there = %v, want ErrNotFound", err)
		}
	})
}

// What keeps a restore from beginning is said at once. What ends it later is
// for the server's page, which shows how its last task went.
func TestRestoreCopy_Fails(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, e, byHand, _ := copiedFixture(t)
		owner, admin := accessActors["owner"], accessActors["admin"]
		restore := func(by Actor) error { return f.svc.RestoreCopy(t.Context(), by, 1, byHand.Name, "") }

		f.node.taskErr = nodeapi.ErrRunning
		if err := restore(owner); !errors.Is(err, nodeapi.ErrRunning) {
			t.Errorf("while the server runs = %v, want ErrRunning", err)
		}
		f.node.taskErr = nil
		if got := f.query(t, `SELECT count(*) FROM audit_log WHERE action = 'copy_restore'`); got != "0" {
			t.Errorf("%s audit rows of a restore that was refused", got)
		}

		e["a.example"].on(down)
		if message, ok := Refusal(restore(admin)); !ok || message != "the off-site storage can't be used: 503 SlowDown: s0mewhere is out of order" {
			t.Errorf("an admin is told %q", message)
		}
		if f.logs.Len() != 0 {
			t.Errorf("logs = %s", f.logs)
		}
		if message, ok := Refusal(restore(owner)); !ok || message != "the off-site storage can't be used: cblstk's log says why" {
			t.Errorf("an owner is told %q", message)
		}
		if !strings.Contains(f.logs.String(), "s0mewhere") {
			t.Errorf("logs = %s, want why", f.logs)
		}

		e["a.example"].on(nil)
		for name, content := range e["a.example"].Files() {
			e["a.example"].Put(name, content[:len(content)-1])
		}
		if err := restore(owner); err != nil {
			t.Errorf("a damaged copy = %v, want that it begins", err)
		}
		synctest.Wait()
		if got := f.nodeTasks(); len(got) != 0 {
			t.Errorf("the node got all of a damaged copy: %q", got)
		}
	})
}

// Only one key is made of a passphrase at a time: each takes 256 MiB.
func TestRestoreCopy_OneAtATime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, e, byHand, scheduled := copiedFixture(t)
		going := make(chan struct{})
		e["a.example"].on(func(http.ResponseWriter, *http.Request) bool { <-going; return false })
		first := make(chan error, 1)
		go func() { first <- f.svc.RestoreCopy(context.Background(), CLI, 1, byHand.Name, "") }()
		synctest.Wait()
		if err := f.svc.RestoreCopy(t.Context(), CLI, 1, scheduled.Name, ""); !errors.Is(err, nodeapi.ErrBusy) {
			t.Errorf("a second one = %v, want ErrBusy", err)
		}
		close(going)
		if err := <-first; err != nil {
			t.Errorf("the first one = %v", err)
		}
	})
}

// A restore outlives the request that asked for it, and ends with the panel.
func TestRestoreCopy_Shutdown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFixture(t, seedDemo)
		e := withStorage(f, "a.example")
		f.copyTo(t, "a.example", 7)
		f.has(1, realBackup(-1, manual))
		end := f.copying(t)
		synctest.Wait()
		e["a.example"].on(func(_ http.ResponseWriter, r *http.Request) bool { <-r.Context().Done(); return true })
		ended := make(chan error, 1)
		go func() {
			ended <- f.svc.RestoreCopy(context.Background(), CLI, 1, realBackup(-1, manual).Name, "")
		}()
		synctest.Wait()
		start := time.Now()
		end()
		if err := <-ended; err == nil || time.Since(start) != 0 {
			t.Errorf("RestoreCopy = %v after %v, want it cut short at once", err, time.Since(start))
		}
	})
}

func TestOlderCopies(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, e, _, _ := copiedFixture(t)
		admin, own := accessActors["admin"], f.install(t)
		lost := installPrefix + strings.Repeat("z", 26)
		const at8, at9 = "20261201T080000Z-auto.", "20261201T090000Z-manual."
		gone := putCopy(t, e, "a.example", own+"/7/"+at8+"gone.tar.gz.age", passphrase)
		putCopy(t, e, "a.example", lost+"/1/"+at8+"demo.tar.gz.age", "an old passphrase")
		old := putCopy(t, e, "a.example", lost+"/1/"+at9+"demo.tar.gz.age", "an old passphrase")
		putCopy(t, e, "a.example", lost+"/2/"+at9+"demo.tar.gz.age", "an old passphrase")
		for _, other := range []string{"photos/1.jpg", own + "/test", "cblstk-notes.txt"} {
			e["a.example"].Put(other, []byte("x"))
		}
		list, err := f.svc.OlderCopies(t.Context(), admin)
		want := []string{"20261201T090000Z-manual of demo", "20261201T080000Z-auto of demo", "20261201T090000Z-manual of demo", "20261201T080000Z-auto of gone"}
		if err != nil || !slices.Equal(names(list), want) || list[0].String() != old.String() || list[0].Size == 0 {
			t.Fatalf("OlderCopies = %v, %v; want %q", list, err, want)
		}

		if err := f.svc.RestoreOlder(t.Context(), admin, 2, old, ""); !errors.Is(err, offsite.ErrPassphrase) {
			t.Errorf("RestoreOlder with this passphrase = %v, want ErrPassphrase", err)
		}
		if err := f.svc.RestoreOlder(t.Context(), admin, 2, old, "an old passphrase"); err != nil {
			t.Error(err)
		}
		synctest.Wait()
		if got, want := f.nodeTasks(), []string{"restore 2 from a copy: from " + old.String()}; !slices.Equal(got, want) {
			t.Errorf("the node was asked for %q, want %q", got, want)
		}

		if err := f.svc.DeleteOlder(t.Context(), admin, gone); err != nil {
			t.Error(err)
		}
		if _, there := e["a.example"].Files()[gone.String()]; there {
			t.Error("the copy is still there")
		}
		if got := f.query(t, `SELECT group_concat(user_id || coalesce(server_id, '-') || action || detail) FROM audit_log WHERE action IN ('copy_delete', 'copy_restore')`); got != "12copy_restore"+old.String()+",1-copy_delete"+gone.String() {
			t.Errorf("audit rows = %q", got)
		}

		// One of a server that is here is its owner's to delete, where that is
		// recorded too.
		copies, err := f.svc.Copies(t.Context(), admin, 1)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.svc.DeleteOlder(t.Context(), admin, copies.List[0].CopyFile); !errors.Is(err, offsite.ErrNotFound) {
			t.Errorf("DeleteOlder of a server that is here = %v, want ErrNotFound", err)
		}

		e["a.example"].on(down)
		_, listErr := f.svc.OlderCopies(t.Context(), admin)
		for what, err := range map[string]error{"list": listErr, "delete": f.svc.DeleteOlder(t.Context(), admin, old)} {
			if !errors.Is(err, ErrStorage) {
				t.Errorf("%s at a storage that is down = %v, want ErrStorage", what, err)
			}
		}
	})
}

// Without a storage there is nothing to do, and no reason to fail.
func TestCopies_NoStorage(t *testing.T) {
	f := newAccessFixture(t)
	file := CopyFile{install: "x", server: 1}
	_, err := f.svc.OlderCopies(t.Context(), CLI)
	for what, err := range map[string]error{
		"list older":    err,
		"restore":       f.svc.RestoreCopy(t.Context(), CLI, 1, backupAt(0, auto).Name, ""),
		"delete":        f.svc.DeleteCopy(t.Context(), CLI, 1, backupAt(0, auto).Name),
		"restore older": f.svc.RestoreOlder(t.Context(), CLI, 1, file, ""),
		"delete older":  f.svc.DeleteOlder(t.Context(), CLI, file),
	} {
		if !errors.Is(err, ErrNoOffsite) {
			t.Errorf("%s = %v, want ErrNoOffsite", what, err)
		}
	}
}

func TestCopiesAccess(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, e, byHand, _ := copiedFixture(t)
		file := putCopy(t, e, "a.example", f.install(t)+"/7/"+byHand.Name.String()+".gone.tar.gz.age", passphrase)
		var asked bytes.Buffer
		e["a.example"].on(func(_ http.ResponseWriter, r *http.Request) bool { asked.WriteString(r.Method); return false })
		forOwners := map[string]error{"operator": ErrForbidden, "viewer": ErrForbidden, "stranger": ErrNotFound}
		for who, want := range forOwners {
			by := accessActors[who]
			for what, err := range map[string]error{
				"restore": f.svc.RestoreCopy(t.Context(), by, 1, byHand.Name, ""),
				"delete":  f.svc.DeleteCopy(t.Context(), by, 1, byHand.Name),
			} {
				if !errors.Is(err, want) {
					t.Errorf("%s by %s = %v, want %v", what, who, err, want)
				}
			}
		}
		for _, who := range []string{"owner", "operator", "viewer", "stranger"} {
			by := accessActors[who]
			_, err := f.svc.OlderCopies(t.Context(), by)
			for what, err := range map[string]error{
				"list": err, "restore": f.svc.RestoreOlder(t.Context(), by, 1, file, ""), "delete": f.svc.DeleteOlder(t.Context(), by, file),
			} {
				if !errors.Is(err, ErrForbidden) {
					t.Errorf("%s older ones by %s = %v, want ErrForbidden", what, who, err)
				}
			}
		}
		if asked.Len() != 0 || len(f.nodeTasks()) != 0 {
			t.Errorf("the storage was asked %q and the node %q", &asked, f.nodeTasks())
		}
	})
}

// Opening a copy can take minutes, in which whoever asked may lose their role,
// and the server may go.
func TestRestoreCopy_ChangesMeanwhile(t *testing.T) {
	tests := []struct {
		name string
		do   func(*testing.T, *fixture)
		want error
	}{
		{name: "a weaker role", want: ErrForbidden, do: func(t *testing.T, f *fixture) {
			mustExec(t, f, `UPDATE server_roles SET role = 'operator' WHERE user_id = 2`)
		}},
		{name: "no role", want: ErrNotFound, do: func(t *testing.T, f *fixture) {
			mustExec(t, f, `DELETE FROM server_roles WHERE user_id = 2`)
		}},
		{name: "no server", want: ErrNotFound, do: func(t *testing.T, f *fixture) {
			if err := f.svc.Delete(t.Context(), CLI, 1, "demo"); err != nil {
				t.Error(err)
			}
			f.node.tasks = nil
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f, e, byHand, _ := copiedFixture(t)
				going := make(chan struct{})
				e["a.example"].on(func(http.ResponseWriter, *http.Request) bool { <-going; return false })
				ended := make(chan error, 1)
				go func() { ended <- f.svc.RestoreCopy(context.Background(), accessActors["owner"], 1, byHand.Name, "") }()
				synctest.Wait() // the copy is being opened
				tt.do(t, f)
				close(going)
				if err := <-ended; !errors.Is(err, tt.want) {
					t.Errorf("RestoreCopy = %v, want %v", err, tt.want)
				}
				synctest.Wait()
				if got := f.nodeTasks(); len(got) != 0 {
					t.Errorf("the node was asked for %q", got)
				}
			})
		})
	}
}
