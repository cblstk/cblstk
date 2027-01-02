package web

import (
	"bytes"
	"context"
	"net/http"
	"strings"

	"git.h0stb3rry.org/cblstk/cblstk/web/templates"
)

// errorPages is what the error page says for a status. They say no more than that: a
// server that is missing and one that the user has no role on get the same.
var errorPages = map[int]templates.ErrorPage{
	http.StatusBadRequest: {Title: "Not understood",
		Text: "What was sent here is broken or too big. With your browser's back button you may still find what you typed."},
	http.StatusForbidden:           {Title: "Not allowed", Text: "Your account may not do this. If it should, ask an admin."},
	http.StatusNotFound:            {Title: "Not found", Text: "There is nothing here that you may see. It may be gone, or the address is wrong."},
	http.StatusMethodNotAllowed:    {Title: "Nothing to see here", Text: "This address only takes what a button or a form sends to it."},
	http.StatusInternalServerError: {Title: "Something went wrong", Text: "Try again in a moment. If it stays like this, an admin finds the reason in cblstk's log."},
}

// refuse answers r with status: with a page if a browser opens one, and else with text
// alone. For a status that errorPages doesn't have, text is what the page says, too.
func refuse(w http.ResponseWriter, r *http.Request, status int, text string) {
	page, ok := errorPages[status]
	if !ok {
		page = templates.ErrorPage{Title: "That didn't work", Text: text}
	}
	var buf bytes.Buffer
	// Not r's context: the navigation in it may be what went wrong.
	if !wantsPage(r) || templates.Error(page).Render(context.Background(), &buf) != nil {
		http.Error(w, text, status)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = buf.WriteTo(w)
}

// notFound is refuse for what isn't there, in the words of http.NotFound.
func notFound(w http.ResponseWriter, r *http.Request) {
	refuse(w, r, http.StatusNotFound, "404 page not found")
}

// wantsPage reports whether r is from a browser that opens a page. htmx accepts pages as
// well, but shows none of an error.
func wantsPage(r *http.Request) bool {
	return r.Header.Get("HX-Request") != "true" && strings.Contains(r.Header.Get("Accept"), "text/html")
}

// withErrorPages is mux, but what mux answers by itself, as it has nothing for the address
// or the method, is answered by refuse.
func withErrorPages(mux *http.ServeMux) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		own, pattern := mux.Handler(r)
		if pattern != "" {
			mux.ServeHTTP(w, r)
			return
		}
		answer := statusOnly{header: w.Header()} // Allow, or the Location of another spelling
		own.ServeHTTP(&answer, r)
		switch answer.status {
		case http.StatusNotFound:
			notFound(w, r)
		case http.StatusMethodNotAllowed:
			refuse(w, r, answer.status, http.StatusText(answer.status))
		default:
			w.WriteHeader(answer.status)
		}
	})
}

// statusOnly keeps the status and the headers of an answer, and drops what it says.
type statusOnly struct {
	header http.Header
	status int
}

func (s *statusOnly) Header() http.Header         { return s.header }
func (s *statusOnly) WriteHeader(status int)      { s.status = status }
func (s *statusOnly) Write(p []byte) (int, error) { return len(p), nil }
