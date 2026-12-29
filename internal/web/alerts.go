package web

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"

	"git.h0stb3rry.org/cblstk/cblstk/internal/alert"
	"git.h0stb3rry.org/cblstk/cblstk/internal/panel"
	"git.h0stb3rry.org/cblstk/cblstk/web/templates"
)

const (
	alertsURL   = "/admin/alerts"
	browsersURL = alertsURL + "/browsers"
)

// The fields of the forms that add a place where alerts go; the address is
// fieldAddress.
const (
	fieldAlertName = "name"
	fieldToken     = "token"
	fieldCode      = "code"
	fieldBrowser   = "subscription"
)

// maxBrowserForm caps the body of the form that adds a browser: some push
// services have long addresses.
const maxBrowserForm = 16 << 10

// deliveryTime is how the page says when an alert was sent.
const deliveryTime = "2006-01-02 15:04 UTC"

// alerts serves the page where admins set where alerts go. As with admin, the
// panel decides who may.
type alerts struct {
	panel Panel
	log   *slog.Logger
	frame frame
}

func (a *alerts) register(private *http.ServeMux) {
	private.HandleFunc("GET "+alertsURL, a.page)
	private.HandleFunc("POST "+alertsURL+"/telegram", a.findBot)
	private.HandleFunc("POST "+alertsURL+"/telegram/chat", a.addChat)
	private.HandleFunc("POST "+alertsURL+"/ntfy", a.add(alert.ParseNtfy))
	private.HandleFunc("POST "+alertsURL+"/json", a.add(func(address, _ string) (alert.Target, error) {
		return alert.ParseJSON(address)
	}))
	private.HandleFunc("POST "+browsersURL, a.addBrowser)
	private.HandleFunc("POST "+browsersURL+"/{id}/test", a.change(Panel.TestAlertBrowser, "The browser's push service took the test. If no notification shows, look at the browser's and the system's settings for notifications."))
	private.HandleFunc("POST "+browsersURL+"/{id}/remove", a.change(Panel.RemoveAlertBrowser, "Removed. That browser gets no more alerts."))
	private.HandleFunc("POST "+alertsURL+"/{id}/test", a.change(Panel.TestAlertTarget, "The test arrived."))
	private.HandleFunc("POST "+alertsURL+"/{id}/remove", a.change(Panel.RemoveAlertTarget, "Removed. No more alerts go there."))
}

func (a *alerts) page(w http.ResponseWriter, r *http.Request) {
	a.render(w, r, templates.AlertsPage{}, nil)
}

// add adds what parse makes of the form's address and token.
func (a *alerts) add(parse func(address, token string) (alert.Target, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !readForm(w, r) {
			return
		}
		name := r.PostForm.Get(fieldAlertName)
		target, err := parse(r.PostForm.Get(fieldAddress), r.PostForm.Get(fieldToken))
		if err == nil {
			err = a.panel.AddAlertTarget(r.Context(), actor(r), name, target)
		}
		a.added(w, r, name, err)
	}
}

func (a *alerts) addBrowser(w http.ResponseWriter, r *http.Request) {
	if !readFormOf(w, r, maxBrowserForm) {
		return
	}
	name := r.PostForm.Get(fieldAlertName)
	browser, err := alert.ParseBrowser(r.PostForm.Get(fieldBrowser))
	if err == nil {
		err = a.panel.AddAlertBrowser(r.Context(), actor(r), name, browser)
	}
	a.added(w, r, name, err)
}

// added says that alerts go to name now, or why not.
func (a *alerts) added(w http.ResponseWriter, r *http.Request, name string, err error) {
	page := templates.AlertsPage{Notice: "Alerts go to " + name + " now. Send a test to see if they arrive."}
	if err != nil {
		page.Name = name // the address can be a secret, so it is not shown again
	}
	a.render(w, r, page, err)
}

func (a *alerts) findBot(w http.ResponseWriter, r *http.Request) {
	if !readForm(w, r) {
		return
	}
	bot, err := a.panel.FindAlertBot(r.Context(), actor(r), r.PostForm.Get(fieldToken))
	a.render(w, r, templates.AlertsPage{Bot: botView(bot)}, err)
}

func (a *alerts) addChat(w http.ResponseWriter, r *http.Request) {
	if !readForm(w, r) {
		return
	}
	bot, err := a.panel.AddAlertChat(r.Context(), actor(r), r.PostForm.Get(fieldCode))
	a.render(w, r, templates.AlertsPage{Notice: "Alerts go to that chat now. Send a test to see if they arrive.", Bot: botView(bot)}, err)
}

// change does do to the target in the path, and says notice if that worked.
func (a *alerts) change(do func(Panel, context.Context, panel.Actor, int64) error, notice string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, ok := pathID(r)
		if !ok {
			http.NotFound(w, r)
			return
		}
		a.render(w, r, templates.AlertsPage{Notice: notice}, do(a.panel, r.Context(), actor(r), id))
	}
}

// render writes page with the list of targets, or, if err is not nil, with the
// status and message err calls for in place of its notice. A refusal gets a
// bare 403, and a cause the admin cannot act on goes to the log as a 500.
func (a *alerts) render(w http.ResponseWriter, r *http.Request, page templates.AlertsPage, err error) {
	w.Header().Set("Cache-Control", "no-store")
	status := http.StatusOK
	if err != nil {
		message, ok := panel.Refusal(err)
		if !ok || errors.Is(err, panel.ErrForbidden) {
			fail(w, r, a.log, err)
			return
		}
		status, page.Notice, page.Error = alertStatus(err), "", capitalized(message)+"."
	}
	if err := a.list(r, &page); err != nil {
		fail(w, r, a.log, err)
		return
	}
	a.frame.page(w, r, status, templates.Alerts(page))
}

// list puts on page where alerts go, and the key that a browser needs to become
// one of those places.
func (a *alerts) list(r *http.Request, page *templates.AlertsPage) error {
	targets, err := a.panel.AlertTargets(r.Context(), actor(r))
	if err != nil {
		return err
	}
	for _, t := range targets {
		page.Targets = append(page.Targets, templates.AlertRow{
			Name: t.Name, Place: kindName(t.Kind) + ", " + t.Place, Last: lastDelivery(t.Last), Failed: t.Last.Problem != "",
			URL: alertsURL + "/" + strconv.FormatInt(t.ID, 10),
		})
	}
	browsers, err := a.panel.AlertBrowsers(r.Context(), actor(r))
	if err != nil {
		return err
	}
	for _, b := range browsers {
		page.Targets = append(page.Targets, browserRow(b))
	}
	page.PushKey, err = a.panel.PushKey(r.Context(), actor(r))
	return err
}

func browserRow(b panel.AlertBrowser) templates.AlertRow {
	row := templates.AlertRow{
		Name: b.Name, Place: "Browser of " + b.User + ", " + b.Place, Last: lastDelivery(b.Last), Failed: b.Last.Problem != "",
		Paused: b.Paused, URL: browsersURL + "/" + strconv.FormatInt(b.ID, 10),
	}
	if b.Paused {
		row.Last, row.Failed = "Nothing is sent there: "+b.User+" is disabled or no longer an admin.", false
	}
	return row
}

// alertStatus is the status for a change that err refused.
func alertStatus(err error) int {
	switch {
	case errors.Is(err, panel.ErrNoAlertTarget):
		return http.StatusNotFound
	case errors.Is(err, panel.ErrUndelivered), errors.Is(err, panel.ErrTelegram):
		return http.StatusBadGateway
	}
	return http.StatusBadRequest
}

// botView is how the page shows a bot that waits for its chat, nil for none.
func botView(b panel.AlertBot) *templates.AlertBotView {
	if b.Code == "" {
		return nil
	}
	return &templates.AlertBotView{Name: b.Bot.String(), Code: b.Code, ChatURL: b.Bot.ChatLink(b.Code), GroupURL: b.Bot.GroupLink(b.Code)}
}

func kindName(k alert.Kind) string {
	switch k {
	case alert.Telegram:
		return "Telegram"
	case alert.JSON:
		return "JSON"
	}
	return string(k)
}

// lastDelivery says how the last alert to a target went.
func lastDelivery(d panel.Delivery) string {
	at := d.At.UTC().Format(deliveryTime)
	switch {
	case d.At.IsZero():
		return "Nothing was sent since cblstk started."
	case d.Problem != "":
		return "The last alert, on " + at + ", did not arrive: " + d.Problem + "."
	}
	return "The last alert arrived on " + at + "."
}
