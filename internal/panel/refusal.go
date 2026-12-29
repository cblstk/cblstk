package panel

import (
	"errors"
	"strings"

	"git.h0stb3rry.org/cblstk/cblstk/internal/alert"
	"git.h0stb3rry.org/cblstk/cblstk/internal/endpoint"
	"git.h0stb3rry.org/cblstk/cblstk/internal/loaders"
	"git.h0stb3rry.org/cblstk/cblstk/internal/modrinth"
	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
	"git.h0stb3rry.org/cblstk/cblstk/internal/offsite"
)

// refusals are the answers of a Service that whoever asked can act on.
// Those with detail go on to say which server or build is in the way.
var refusals = []struct {
	err    error
	detail bool
}{
	{err: ErrInvalidServer, detail: true}, {err: ErrEULA}, {err: ErrUnstable, detail: true}, {err: ErrUserNotFound},
	{err: ErrNameTaken, detail: true}, {err: ErrPortTaken, detail: true}, {err: ErrDirTaken, detail: true},
	{err: ErrNotStopped}, {err: ErrNotNewer, detail: true}, {err: ErrOwnJar}, {err: ErrNotConfirmed},
	{err: ErrSource}, {err: loaders.ErrNoBuild}, {err: loaders.ErrUnknownLoader},
	{err: nodeapi.ErrBusy}, {err: ErrNotFound}, {err: ErrForbidden},
	{err: nodeapi.ErrRunning}, {err: nodeapi.ErrInvalidFilePath}, {err: nodeapi.ErrNoFile}, {err: nodeapi.ErrNotFile},
	{err: nodeapi.ErrNotFolder}, {err: nodeapi.ErrFileExists}, {err: nodeapi.ErrFileChanged},
	{err: nodeapi.ErrFileTooBig}, {err: nodeapi.ErrNoSpace}, {err: ErrNotText},
	{err: ErrModrinth}, {err: modrinth.ErrNotFound}, {err: modrinth.ErrTooMuch}, {err: modrinth.ErrUnknownKind},
	{err: modrinth.ErrInvalidPack, detail: true}, {err: ErrPackPending}, {err: ErrNoPack}, {err: ErrPackGone}, {err: ErrPackUnfinished},
	{err: ErrInstalled}, {err: ErrNothingChosen}, {err: ErrInvalidProperties, detail: true},
	{err: ErrNoAlertTarget}, {err: ErrAlertName}, {err: ErrUndelivered, detail: true}, {err: ErrTelegram, detail: true}, {err: ErrBotForgotten},
	{err: alert.ErrNoChat}, {err: alert.ErrToken, detail: true}, {err: endpoint.ErrInvalid}, {err: alert.ErrTopic}, {err: alert.ErrBrowser},
	{err: ErrNoOffsite}, {err: ErrPassphraseRules}, {err: ErrCopyKeep}, {err: ErrStorage, detail: true}, {err: offsite.ErrNotFound}, {err: offsite.ErrPassphrase},
	{err: offsite.ErrS3Address}, {err: offsite.ErrRegion}, {err: offsite.ErrBucket}, {err: offsite.ErrKey},
	{err: ErrMachineForgotten}, {err: offsite.ErrHost}, {err: offsite.ErrFolder}, {err: offsite.ErrWebDAV}, {err: offsite.ErrLogin},
}

// Refusal returns what to tell whoever asked for a change that err refused. ok is false if err is no refusal but a failure, whose cause is
// for the log only.
func Refusal(err error) (message string, ok bool) {
	for _, r := range refusals {
		if !errors.Is(err, r.err) {
			continue
		}
		if r.detail {
			return from(err, r.err.Error()), true
		}
		return r.err.Error(), true
	}
	return "", false
}

// from is err's text from where it says kind on, without what the calls
// around it added.
func from(err error, kind string) string {
	for e := err; e != nil; e = errors.Unwrap(e) {
		if strings.HasPrefix(e.Error(), kind) {
			return e.Error()
		}
	}
	return kind
}
