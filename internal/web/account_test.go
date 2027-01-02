package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"

	cblauth "git.h0stb3rry.org/cblstk/cblstk/internal/auth"
	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
)

func (f *fakeAccounts) change(s panel.Session, what ...string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.changes = append(f.changes, strings.Join(append([]string{s.User.Username}, what...), "|"))
	return f.accountErr
}

func (f *fakeAccounts) ChangePassword(_ context.Context, s panel.Session, current, code, next string) error {
	return f.change(s, "password", current, code, next)
}

func (f *fakeAccounts) EnableTOTP(_ context.Context, s panel.Session, password, secret, code string) ([]string, error) {
	return shownCodes, f.change(s, "totp on", password, secret, code)
}

func (f *fakeAccounts) NewRecoveryCodes(_ context.Context, s panel.Session, password, code string) ([]string, error) {
	return shownCodes, f.change(s, "new codes", password, code)
}

func (f *fakeAccounts) RecoveryCodesLeft(context.Context, panel.Session) (int, error) {
	return f.codesLeft, f.codesLeftErr
}

func (f *fakeAccounts) DisableTOTP(_ context.Context, s panel.Session, password, code string) error {
	return f.change(s, "totp off", password, code)
}

// A valid secret, as the page would have put in the form.
const formSecret = "JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP"

// shownCodes are the recovery codes the fake accounts make.
var shownCodes = []string{"GEZD-GNBV-GY3T-QOJQ", "MFRG-GZDF-MZTW-Q2LK"}

var (
	keyPattern    = regexp.MustCompile(`data-testid="totp-key">([A-Z2-7]+)<`)
	hiddenPattern = regexp.MustCompile(`name="secret" value="([A-Z2-7]+)"`)
)

// setUpKey returns the TOTP key a page shows, checking that the form posts
// the same key and the QR code encodes it for user.
func setUpKey(t *testing.T, body, user string) string {
	t.Helper()
	shown, hidden := keyPattern.FindStringSubmatch(body), hiddenPattern.FindStringSubmatch(body)
	if shown == nil || hidden == nil || shown[1] != hidden[1] {
		t.Fatalf("set-up key shown %v, posted %v; want the same key in both", shown, hidden)
	}
	uri := `data-otpauth="otpauth://totp/Cobblestack:` + user + `?algorithm=SHA1&amp;digits=6&amp;issuer=Cobblestack&amp;period=30&amp;secret=` + shown[1] + `"`
	if !strings.Contains(body, uri) {
		t.Errorf("body lacks the QR code's link %s", uri)
	}
	return shown[1]
}

func TestAccountPage(t *testing.T) {
	a := &fakeAccounts{}
	rec, _ := request(handlerWith(a), "GET", "/account", goodToken, nil, nil)
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("status %d, Cache-Control %q; want 200 and no-store", rec.Code, rec.Header().Get("Cache-Control"))
	}
	body := rec.Body.String()
	wantBody(t, body,
		"<title>Security - Cobblestack</title>",
		`action="/account/password"`, `name="current"`, `name="next"`, `name="again"`,
		`action="/account/totp/on"`, `<script src="/static/vendor/qrcode-generator/qrcode.js" defer></script>`,
		`<script src="/static/js/totp.js" defer></script>`,
	)
	if n := strings.Count(body, `name="code"`); n != 1 {
		t.Errorf("with TOTP off, %d code fields, want only the set-up one", n)
	}
	first := setUpKey(t, body, "alice")
	if _, err := cblauth.ParseTOTPSecret(first); err != nil {
		t.Errorf("set-up key %q: %v", first, err)
	}
	rec, _ = request(handlerWith(a), "GET", "/account", goodToken, nil, nil)
	if again := setUpKey(t, rec.Body.String(), "alice"); again == first {
		t.Error("two visits got the same set-up key, want a new one each time")
	}

	rec, _ = request(handlerWith(a), "GET", "/account", carolToken, nil, nil)
	body = rec.Body.String()
	wantBody(t, body, `action="/account/totp/off"`, `data-testid="totp-on"`, `action="/account/recovery"`)
	if code, recovery := strings.Count(body, `name="code"`), strings.Count(body, `name="recovery"`); code != 4 || recovery != 4 {
		t.Errorf("with TOTP on, %d code and %d recovery fields, want one of both on each form", code, recovery)
	}
	if strings.Contains(body, "data-otpauth") || strings.Contains(body, `name="secret"`) {
		t.Error("with TOTP on, the page still offers a set-up key")
	}
	if len(a.changes) != 0 {
		t.Errorf("viewing the page changed %v", a.changes)
	}
}

// TestAccountBoxes checks that each thing to change has a box of its own, and that an
// account without a password is offered none of them.
func TestAccountBoxes(t *testing.T) {
	for _, tt := range []struct {
		name, token string
		want        []string
	}{
		{"without two-factor login", goodToken, []string{"Password", "Passkeys", "Two-factor login", "Other logins"}},
		{"with it", carolToken, []string{"Password", "Passkeys", "Two-factor login", "Recovery codes", "Other logins"}},
		{"without a password", daveToken, []string{"Your login"}},
	} {
		a := &fakeAccounts{links: []panel.ProviderLink{{Provider: 4, Name: "Codeberg", Linked: true}}}
		rec, _ := request(handlerWith(a), "GET", "/account", tt.token, nil, nil)
		if got := boxes(t, rec.Body); !slices.Equal(got, tt.want) {
			t.Errorf("%s: boxes %q, want %q", tt.name, got, tt.want)
		}
	}
}

// TestAccountChanges checks each form's answers: what reaches the panel,
// the status and what the page then says.
func TestAccountChanges(t *testing.T) {
	password := url.Values{"current": {"old password"}, "code": {"654321"}, "next": {"new password!"}, "again": {"new password!"}}
	mismatch := url.Values{"current": {"old password"}, "next": {"new password!"}, "again": {"new password?"}}
	on := url.Values{"password": {"pw"}, "secret": {formSecret}, "code": {"123456"}}
	off := url.Values{"password": {"pw"}, "code": {"123456"}}
	tests := []struct {
		name       string
		giveToken  string
		givePath   string
		giveForm   url.Values
		giveErr    error
		wantCode   int
		wantChange string // "" for none
		wantBody   string
	}{
		{
			name: "password changed", giveToken: goodToken, givePath: "/account/password", giveForm: password,
			wantCode: http.StatusOK, wantChange: "alice|password|old password|654321|new password!",
			wantBody: "Password changed. Your other sessions have ended. Passkeys and linked accounts still work: remove any below that you do not know.",
		},
		{
			name: "new passwords differ", giveToken: goodToken, givePath: "/account/password", giveForm: mismatch,
			wantCode: http.StatusBadRequest, wantBody: "The new passwords do not match.",
		},
		{
			name: "wrong current password", giveToken: goodToken, givePath: "/account/password", giveForm: password,
			giveErr: fmt.Errorf("change password: %w", panel.ErrWrongPassword), wantCode: http.StatusBadRequest,
			wantChange: "alice|password|old password|654321|new password!", wantBody: "Wrong password.",
		},
		{
			name: "new password breaks the rules", giveToken: goodToken, givePath: "/account/password", giveForm: password,
			giveErr: fmt.Errorf("change password: %w", cblauth.ErrPasswordRules), wantCode: http.StatusBadRequest,
			wantChange: "alice|password|old password|654321|new password!", wantBody: "Use a password of 12 to 256 characters.",
		},
		{
			name: "too many attempts", giveToken: goodToken, givePath: "/account/password", giveForm: password,
			giveErr: fmt.Errorf("change password: %w", panel.ErrTooManyAttempts), wantCode: http.StatusTooManyRequests,
			wantChange: "alice|password|old password|654321|new password!", wantBody: "Too many attempts: try again in a few minutes.",
		},
		{
			name: "TOTP turned on", giveToken: goodToken, givePath: "/account/totp/on", giveForm: on,
			wantCode: http.StatusOK, wantChange: "alice|totp on|pw|" + formSecret + "|123456",
			wantBody: "Two-factor login is on.",
		},
		{
			name: "TOTP set-up code wrong", giveToken: goodToken, givePath: "/account/totp/on", giveForm: on,
			giveErr: fmt.Errorf("turn on TOTP: %w", panel.ErrWrongCode), wantCode: http.StatusBadRequest,
			wantChange: "alice|totp on|pw|" + formSecret + "|123456", wantBody: "Wrong or already used code.",
		},
		{
			name: "TOTP already on", giveToken: goodToken, givePath: "/account/totp/on", giveForm: on,
			giveErr: fmt.Errorf("turn on TOTP: %w", panel.ErrTOTPOn), wantCode: http.StatusConflict,
			wantChange: "alice|totp on|pw|" + formSecret + "|123456", wantBody: "Two-factor login is already on.",
		},
		{
			name: "TOTP turned off", giveToken: carolToken, givePath: "/account/totp/off", giveForm: off,
			wantCode: http.StatusOK, wantChange: "carol|totp off|pw|123456", wantBody: "Two-factor login is off.",
		},
		{
			name: "TOTP already off", giveToken: carolToken, givePath: "/account/totp/off", giveForm: off,
			giveErr: fmt.Errorf("turn off TOTP: %w", panel.ErrTOTPOff), wantCode: http.StatusConflict,
			wantChange: "carol|totp off|pw|123456", wantBody: "Two-factor login is already off.",
		},
		{
			name: "a recovery code for the app's", giveToken: carolToken, givePath: "/account/totp/off",
			giveForm: url.Values{"password": {"pw"}, "code": {""}, "recovery": {" gezd-gnbv-gy3t-qojq "}},
			wantCode: http.StatusOK, wantChange: "carol|totp off|pw|gezd-gnbv-gy3t-qojq", wantBody: "Two-factor login is off.",
		},
		{
			name: "password changed with a recovery code", giveToken: carolToken, givePath: "/account/password",
			giveForm: url.Values{"current": {"old password"}, "recovery": {shownCodes[0]}, "next": {"new password!"}, "again": {"new password!"}},
			wantCode: http.StatusOK, wantChange: "carol|password|old password|" + shownCodes[0] + "|new password!", wantBody: "Password changed.",
		},
		{
			name: "new recovery codes", giveToken: carolToken, givePath: "/account/recovery", giveForm: off,
			wantCode: http.StatusOK, wantChange: "carol|new codes|pw|123456", wantBody: "The old ones no longer work.",
		},
		{
			name: "new recovery codes refused", giveToken: carolToken, givePath: "/account/recovery", giveForm: off,
			giveErr: fmt.Errorf("new recovery codes: %w", panel.ErrWrongCode), wantCode: http.StatusBadRequest,
			wantChange: "carol|new codes|pw|123456", wantBody: "Wrong or already used code.",
		},
		{
			name: "panel failure", giveToken: carolToken, givePath: "/account/totp/off", giveForm: off,
			giveErr: errors.New("database on fire"), wantCode: http.StatusInternalServerError,
			wantChange: "carol|totp off|pw|123456", wantBody: "internal error",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := &fakeAccounts{accountErr: tt.giveErr}
			rec, logs := request(handlerWith(a), "POST", tt.givePath, tt.giveToken, tt.giveForm, nil)
			if rec.Code != tt.wantCode {
				t.Fatalf("status %d, want %d", rec.Code, tt.wantCode)
			}
			if got := strings.Join(a.changes, ","); got != tt.wantChange {
				t.Errorf("changes = %q, want %q", got, tt.wantChange)
			}
			body := rec.Body.String()
			if !strings.Contains(body, tt.wantBody) {
				t.Errorf("body lacks %q", tt.wantBody)
			}
			if strings.Contains(body, "fire") || (tt.wantCode == http.StatusInternalServerError) != strings.Contains(logs, "fire") {
				t.Errorf("body %q, logs %q; want the cause in the log only", body, logs)
			}
			if rec.Header().Get("Cache-Control") != "no-store" {
				t.Errorf("Cache-Control = %q, want no-store", rec.Header().Get("Cache-Control"))
			}
		})
	}
}

// TestAccountTOTPAfterChanges checks which TOTP form the page shows after
// a change, and that a failed set-up keeps the key the user just scanned.
func TestAccountTOTPAfterChanges(t *testing.T) {
	on := url.Values{"password": {"pw"}, "secret": {formSecret}, "code": {"123456"}}

	rec, _ := request(handlerWith(&fakeAccounts{}), "POST", "/account/totp/on", goodToken, on, nil)
	if body := rec.Body.String(); !strings.Contains(body, `action="/account/totp/off"`) || strings.Contains(body, "data-otpauth") {
		t.Error("after turning TOTP on, the page does not offer to turn it off")
	}

	a := &fakeAccounts{accountErr: panel.ErrWrongCode}
	rec, _ = request(handlerWith(a), "POST", "/account/totp/on", goodToken, on, nil)
	if got := setUpKey(t, rec.Body.String(), "alice"); got != formSecret {
		t.Errorf("after a wrong code the key is %q, want the one posted", got)
	}

	tampered := url.Values{"password": {"pw"}, "secret": {"not a key"}, "code": {"123456"}}
	a = &fakeAccounts{accountErr: cblauth.ErrInvalidTOTPSecret}
	rec, _ = request(handlerWith(a), "POST", "/account/totp/on", goodToken, tampered, nil)
	body := rec.Body.String()
	if rec.Code != http.StatusBadRequest || !strings.Contains(body, "The set-up key is not valid: scan the new one.") {
		t.Fatalf("tampered key: %d", rec.Code)
	}
	if got := setUpKey(t, body, "alice"); got == "" {
		t.Error("tampered key: no new key offered")
	}

	rec, _ = request(handlerWith(&fakeAccounts{}), "POST", "/account/totp/off", carolToken, url.Values{"password": {"pw"}, "code": {"1"}}, nil)
	setUpKey(t, rec.Body.String(), "carol") // a fresh key to turn it on again

	// A failed change shows the state the request found.
	for _, tt := range []struct {
		token, path string
		form        url.Values
		wantOff     bool // the page offers to turn TOTP off
	}{
		{token: carolToken, path: "/account/totp/off", form: url.Values{"code": {"1"}}, wantOff: true},
		{token: goodToken, path: "/account/totp/off", form: url.Values{"code": {"1"}}, wantOff: false},
		{token: carolToken, path: "/account/totp/on", form: on, wantOff: true},
	} {
		a := &fakeAccounts{accountErr: panel.ErrWrongCode}
		rec, _ := request(handlerWith(a), "POST", tt.path, tt.token, tt.form, nil)
		if got := strings.Contains(rec.Body.String(), `action="/account/totp/off"`); got != tt.wantOff {
			t.Errorf("failed POST %s as %s: offers turning off = %v, want %v", tt.path, tt.token, got, tt.wantOff)
		}
	}
}

func TestAccountForms_Refused(t *testing.T) {
	big := url.Values{"current": {strings.Repeat("x", maxPasskeyForm)}}
	for _, path := range []string{"/account/password", "/account/totp/on", "/account/totp/off", "/account/recovery"} {
		a := &fakeAccounts{}
		if rec, _ := request(handlerWith(a), "POST", path, goodToken, big, nil); rec.Code != http.StatusBadRequest || len(a.changes) != 0 {
			t.Errorf("POST %s with an oversized form: %d, changes %v; want 400 and none", path, rec.Code, a.changes)
		}
		if rec, _ := request(handlerWith(a), "POST", path, "", url.Values{}, nil); rec.Code != http.StatusSeeOther || len(a.changes) != 0 {
			t.Errorf("POST %s without a session: %d, changes %v; want the login redirect", path, rec.Code, a.changes)
		}
	}
}

// TestPasswordChangeWithRealAccounts changes a password through the real
// panel accounts and logs in with the new one.
func TestPasswordChangeWithRealAccounts(t *testing.T) {
	a, password := realAccounts(t, "bob")
	h := handlerWith(a)
	rec, _ := request(h, "POST", "/login", "", url.Values{"username": {"bob"}, "password": {password}}, nil)
	token := rec.Result().Cookies()[0].Value

	next := "a much better password"
	form := url.Values{"current": {password}, "next": {next}, "again": {next}}
	if rec, _ := request(h, "POST", "/account/password", token, form, nil); rec.Code != http.StatusOK {
		t.Fatalf("change password: %d", rec.Code)
	}
	if rec, _ := request(h, "GET", "/", token, nil, nil); rec.Code != http.StatusOK {
		t.Errorf("the changing session ended: %d", rec.Code)
	}
	for _, tt := range []struct {
		password string
		want     int
	}{{password: password, want: http.StatusUnauthorized}, {password: next, want: http.StatusSeeOther}} {
		if rec, _ := request(h, "POST", "/login", "", url.Values{"username": {"bob"}, "password": {tt.password}}, nil); rec.Code != tt.want {
			t.Errorf("login with %q: %d, want %d", tt.password, rec.Code, tt.want)
		}
	}
}

// TestRecoveryCodes_ShownOnce checks that the codes are on the page that
// answers the request that made them, and on no other.
func TestRecoveryCodes_ShownOnce(t *testing.T) {
	form := url.Values{"password": {"pw"}, "secret": {formSecret}, "code": {"123456"}}
	tests := []struct {
		name       string
		giveMethod string
		givePath   string
		giveToken  string
		giveErr    error
		want       bool
	}{
		{name: "two-factor login turned on", giveMethod: "POST", givePath: "/account/totp/on", giveToken: goodToken, want: true},
		{name: "new codes", giveMethod: "POST", givePath: "/account/recovery", giveToken: carolToken, want: true},
		{name: "refused", giveMethod: "POST", givePath: "/account/recovery", giveToken: carolToken, giveErr: panel.ErrWrongCode},
		{name: "the page later", giveMethod: "GET", givePath: "/account", giveToken: carolToken},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// The answer that shows the codes needs no count: they can't be shown again.
			a := &fakeAccounts{accountErr: tt.giveErr, codesLeft: 2}
			if tt.want {
				a.codesLeftErr = errors.New("database on fire")
			}
			rec, _ := request(handlerWith(a), tt.giveMethod, tt.givePath, tt.giveToken, form, nil)
			for _, code := range shownCodes {
				if got := strings.Contains(rec.Body.String(), code); got != tt.want {
					t.Errorf("status %d, shows %s: %v, want %v", rec.Code, code, got, tt.want)
				}
			}
			if rec.Header().Get("Cache-Control") != "no-store" {
				t.Errorf("Cache-Control = %q, want no-store", rec.Header().Get("Cache-Control"))
			}
		})
	}
}

func TestRecoveryCodesLeft(t *testing.T) {
	const makeSome = `data-testid="no-recovery-codes"`
	rec, _ := request(handlerWith(&fakeAccounts{codesLeft: 7}), "GET", "/account", carolToken, nil, nil)
	body := rec.Body.String()
	wantBody(t, body, `Recovery codes left: <strong data-testid="recovery-left">7</strong>`)
	if strings.Contains(body, makeSome) {
		t.Error("with codes left, the page says that there are none")
	}
	rec, _ = request(handlerWith(&fakeAccounts{}), "GET", "/account", carolToken, nil, nil)
	wantBody(t, rec.Body.String(), makeSome)

	rec, _ = request(handlerWith(&fakeAccounts{}), "GET", "/account", goodToken, nil, nil)
	if body := rec.Body.String(); strings.Contains(body, makeSome) || strings.Contains(body, "/account/recovery") {
		t.Error("with two-factor login off, the page is about recovery codes")
	}

	rec, logs := request(handlerWith(&fakeAccounts{codesLeftErr: errors.New("database on fire")}), "GET", "/account", carolToken, nil, nil)
	if rec.Code != http.StatusInternalServerError || strings.Contains(rec.Body.String(), "fire") || !strings.Contains(logs, "fire") {
		t.Errorf("count failed: %d, logs %q; want 500 and the cause in the log only", rec.Code, logs)
	}
}
