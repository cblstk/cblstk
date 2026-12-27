package alert

import (
	"errors"
	"net/http"
	"strings"
	"testing"
)

func TestBot(t *testing.T) {
	c := receiver(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.String() != "https://api.telegram.org/bot123:Ab_-9/getMe" {
			t.Errorf("asked for %s", r.URL)
		}
		_, _ = w.Write([]byte(`{"ok":true,"result":{"id":123,"is_bot":true,"first_name":"Al","username":"my_bot"}}`))
	}).client()
	b, err := c.Bot(t.Context(), " 123:Ab_-9\n")
	if err != nil || b != (Bot{Username: "my_bot", token: "123:Ab_-9"}) {
		t.Fatalf("Bot = %v, %v", b, err)
	}
	if got := b.ChatLink("C0DE"); got != "https://t.me/my_bot?start=C0DE" {
		t.Errorf("ChatLink = %s", got)
	}
	if got := b.GroupLink("C0DE"); got != "https://t.me/my_bot?startgroup=C0DE" {
		t.Errorf("GroupLink = %s", got)
	}
}

// A token becomes part of an address: nothing but a token may.
func TestBotRefusesAToken(t *testing.T) {
	c := receiver(func(_ http.ResponseWriter, r *http.Request) { t.Errorf("asked for %s", r.URL) }).client()
	for _, token := range []string{"", "123", "123:", ":abc", "a:b", "1:a/../x", "1:a?b", "1:a b", "1:a\nb", "1:ä", "1:" + strings.Repeat("a", maxToken)} {
		if b, err := c.Bot(t.Context(), token); !errors.Is(err, ErrToken) || b != (Bot{}) {
			t.Errorf("Bot(%.20q) = %v, %v; want ErrToken", token, b, err)
		}
	}
}

func TestBotFails(t *testing.T) {
	tests := []struct {
		name string
		give http.HandlerFunc
		want error // nil: any error
	}{
		{name: "an unknown token", give: telegramSays(401, `{"ok":false,"description":"Unauthorized"}`), want: ErrToken},
		{name: "no such address", give: telegramSays(404, `{"ok":false,"description":"Not Found"}`), want: ErrToken},
		{name: "Telegram is down", give: status(502)},
		{name: "broken JSON", give: telegramSays(200, `{"ok":true,`)},
		{name: "no name", give: telegramSays(200, `{"ok":true,"result":{}}`)},
		{name: "a name that isn't one", give: telegramSays(200, `{"ok":true,"result":{"username":"a/b?c"}}`)},
		{name: "a huge answer", give: telegramSays(200, `{"result":{"username":"a"}`+strings.Repeat(" ", maxAnswer)+`}`)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b, err := receiver(tt.give).client().Bot(t.Context(), "123:s3cret")
			if err == nil || tt.want != nil && !errors.Is(err, tt.want) || b != (Bot{}) || strings.Contains(err.Error(), "s3cret") {
				t.Errorf("Bot = %v, %v; want %v", b, err, tt.want)
			}
		})
	}
}

func TestFindChat(t *testing.T) {
	message := func(chat, text string) string {
		return `{"update_id":1,"message":{"chat":` + chat + `,"text":"` + text + `"}}`
	}
	anna := `{"id":42,"type":"private","first_name":"Anna"}`
	stranger := `{"id":66,"type":"private","first_name":"Mallory"}`
	group := `{"id":-1001,"type":"supergroup","title":"Admins"}`
	tests := []struct {
		name     string
		give     []string // the messages, oldest first
		wantChat int64    // 0: ErrNoChat
		wantName string
	}{
		{name: "the link", give: []string{message(anna, "/start C0DE")}, wantChat: 42, wantName: "Anna"},
		{name: "typed", give: []string{message(anna, " C0DE ")}, wantChat: 42, wantName: "Anna"},
		{name: "a group", give: []string{message(group, "/start@my_bot C0DE")}, wantChat: -1001, wantName: "Admins"},
		{name: "a stranger too", give: []string{message(anna, "/start C0DE"), message(stranger, "/start"), message(stranger, "hello")}, wantChat: 42, wantName: "Anna"},
		{name: "the newer of two", give: []string{message(anna, "/start C0DE"), message(group, "/start@my_bot C0DE")}, wantChat: -1001, wantName: "Admins"},
		{name: "a wrong code", give: []string{message(stranger, "/start C0DF")}},
		{name: "part of the code", give: []string{message(stranger, "/start C0D"), message(stranger, "/start C0DE1")}},
		{name: "no message", give: nil},
		{name: "no text", give: []string{message(stranger, "")}},
		{name: "something else", give: []string{`{"update_id":2,"my_chat_member":{"chat":` + stranger + `}}`}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := receiver(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.String() != "https://api.telegram.org/bot123:abc/getUpdates" {
					t.Errorf("asked for %s", r.URL)
				}
				// The newest are asked for, so that strangers can't push the code out.
				if got := jsonOf(t, r); got["offset"] != -100.0 {
					t.Errorf("asked with %v", got)
				}
				_, _ = w.Write([]byte(`{"ok":true,"result":[` + strings.Join(tt.give, ",") + `]}`))
			}).client()
			want, wantErr := Target{Kind: Telegram, Address: "my_bot", Secret: "123:abc", Chat: tt.wantChat}, error(nil)
			if tt.wantChat == 0 {
				want, wantErr = Target{}, ErrNoChat
			}
			got, name, err := c.FindChat(t.Context(), Bot{Username: "my_bot", token: "123:abc"}, "C0DE")
			if !errors.Is(err, wantErr) || got != want || name != tt.wantName {
				t.Errorf("FindChat = %+v in chat %d, %q, %v; want chat %d, %q, %v", got, got.Chat, name, err, tt.wantChat, tt.wantName, wantErr)
			}
		})
	}
}

// A bot that another program listens to says so.
func TestFindChatSaysWhyNot(t *testing.T) {
	c := receiver(telegramSays(409, `{"ok":false,"description":"Conflict: can't use getUpdates method while webhook is active"}`)).client()
	_, _, err := c.FindChat(t.Context(), Bot{Username: "my_bot", token: "123:abc"}, "C0DE")
	if err == nil || !strings.Contains(err.Error(), "webhook is active") {
		t.Errorf("FindChat = %v", err)
	}
}
