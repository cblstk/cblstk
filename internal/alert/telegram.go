package alert

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
)

// ErrNoChat means that no chat has sent the bot the code.
var ErrNoChat = errors.New("the bot has not got the code yet: send it, then try again")

var (
	telegramToken = regexp.MustCompile(`^[0-9]+:[-_A-Za-z0-9]+$`)
	telegramName  = regexp.MustCompile(`^[_A-Za-z0-9]+$`)
)

// Bot is a Telegram bot that Client.Bot has found.
type Bot struct {
	Username string
	token    string
}

// String keeps the token out of logs and error messages.
func (b Bot) String() string { return "@" + b.Username }

// ChatLink opens a chat with b that sends it code, as "/start <code>".
func (b Bot) ChatLink(code string) string { return "https://t.me/" + b.Username + "?start=" + code }

// GroupLink adds b to a group and sends it code there, as
// "/start@<bot> <code>": in a group, a bot sees only what is meant for it.
func (b Bot) GroupLink(code string) string {
	return "https://t.me/" + b.Username + "?startgroup=" + code
}

// Bot asks Telegram whose token is token.
func (c *Client) Bot(ctx context.Context, token string) (Bot, error) {
	token = strings.TrimSpace(token)
	if len(token) > maxToken || !telegramToken.MatchString(token) {
		return Bot{}, ErrToken
	}
	var me struct {
		Result struct {
			Username string `json:"username"`
		} `json:"result"`
	}
	err := c.telegramCall(ctx, token, "getMe", struct{}{}, &me)
	if r, ok := errors.AsType[refusal](err); ok && (r.status == http.StatusUnauthorized || r.status == http.StatusNotFound) {
		return Bot{}, fmt.Errorf("%w: Telegram doesn't know it", ErrToken)
	}
	if err != nil {
		return Bot{}, err
	}
	if !telegramName.MatchString(me.Result.Username) {
		return Bot{}, errors.New("the bot has no name")
	}
	return Bot{Username: me.Result.Username, token: token}, nil
}

// update is a message that a bot got. Its fields are empty for anything else
// that Telegram tells a bot.
type update struct {
	Message struct {
		Text string `json:"text"`
		Chat struct {
			ID        int64  `json:"id"`
			Title     string `json:"title"`      // of a group
			FirstName string `json:"first_name"` // of who it is with, otherwise
		} `json:"chat"`
	} `json:"message"`
}

// has is whether u is a message that ends with code.
func (u update) has(code string) bool {
	words := strings.Fields(u.Message.Text)
	return len(words) > 0 && words[len(words)-1] == code
}

// FindChat returns the chat that sent b the code last, and its name. Anyone
// can write to a bot, so code must be one that nobody can guess.
func (c *Client) FindChat(ctx context.Context, b Bot, code string) (Target, string, error) {
	var got struct {
		Result []update `json:"result"`
	}
	// The newest 100: that is all that one answer holds.
	query := map[string]any{"offset": -100, "allowed_updates": []string{"message"}}
	if err := c.telegramCall(ctx, b.token, "getUpdates", query, &got); err != nil {
		return Target{}, "", err
	}
	for _, u := range slices.Backward(got.Result) {
		if chat := u.Message.Chat; u.has(code) {
			return Target{Kind: Telegram, Address: b.Username, Secret: b.token, Chat: chat.ID}, chat.Title + chat.FirstName, nil
		}
	}
	return Target{}, "", ErrNoChat
}

// sendTelegram sends m to t's chat, or to the one that it has become: a group
// gets another id when it grows.
func (c *Client) sendTelegram(ctx context.Context, t Target, m Message) error {
	send := func(chat int64) error {
		return c.telegramCall(ctx, t.Secret, "sendMessage", map[string]any{"chat_id": chat, "text": m.Text()}, nil)
	}
	err := send(t.Chat)
	if r, ok := errors.AsType[refusal](err); ok && r.moved != 0 {
		return send(r.moved)
	}
	return err
}

// telegramCall calls one of the methods of the bot with token.
func (c *Client) telegramCall(ctx context.Context, token, method string, query, answer any) error {
	return c.postJSON(ctx, c.telegram+"/bot"+token+"/"+method, query, answer)
}
