package web

import (
	"net/http"
	"testing"
)

// TestHints checks that the fields whose names don't say enough explain
// themselves, where someone fills them in.
func TestHints(t *testing.T) {
	for path, want := range map[string][]string{
		"/admin/offsite": {
			"(without the bucket, such as https://&lt;account ID&gt;.r2.cloudflarestorage.com)",
			"(auto for Cloudflare R2, usually garage for Garage, otherwise as your service names it)",
			"(only its name)", "(the access key ID)", "(the secret access key; it is not shown again)",
			"(empty: as it is)", "(the same once more)",
		},
		"/admin/offsite?storage=sftp": {
			"(a name or an IP address)", "(22 unless it was changed)", "(it must be there already; in the user's home folder, or a whole path such as /srv/backups)",
			"(empty: cblstk logs in with a key of its own)",
		},
		"/admin/offsite?storage=webdav": {
			"(Nextcloud: https://cloud.example.com/remote.php/dav/files/your-name/folder)", "(an app password, from Nextcloud's settings, Security)",
		},
		"/admin/alerts":     {"(from @BotFather)", `name="address" value="https://ntfy.sh/"`, "(add the topic's name, or use your own server's address)"},
		"/admin/providers":  {"(from the application you made there)", "(from the same place; it is not shown again)"},
		"/servers/new":      {"(what the server runs on; mods need Fabric, Forge or NeoForge, plugins need Paper)", "(MB for Java; the whole server takes about a quarter more, at least 512)", "(where players connect; each server needs its own)"},
		"/servers/1/access": {"(of someone who has an account here)"},
	} {
		t.Run(path, func(t *testing.T) {
			rec, _ := serve(offsitePanel(), http.MethodGet, path, false)
			if rec.Code != http.StatusOK {
				t.Fatalf("status %d", rec.Code)
			}
			wantBody(t, rec.Body.String(), want...)
		})
	}
}
