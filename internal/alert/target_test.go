package alert

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestParseJSON(t *testing.T) {
	for give, want := range map[string]string{
		"https://ha.example/api/webhook/s3cret":  "https://ha.example/api/webhook/s3cret",
		" https://ha.example:8443/x?key=s3cret ": "https://ha.example:8443/x?key=s3cret",
		"http://localhost:8123/hook":             "http://localhost:8123/hook",
		"http://127.0.0.1:5678/":                 "http://127.0.0.1:5678/",
		"http://[::1]:5678/":                     "http://[::1]:5678/",
	} {
		if got, err := ParseJSON(give); err != nil || got != (Target{Kind: JSON, Address: want}) {
			t.Errorf("ParseJSON(%q) = %q to %q, %v", give, got, got.Address, err)
		}
	}
}

func TestParseRefusesAnAddress(t *testing.T) {
	for _, give := range []string{
		"", "ha.example/hook", "http://ha.example/hook", "http://127.0.0.1.example/", "http://localhost.example/", "http://192.168.1.2/",
		"ftp://ha.example/", "https://", "https:///hook", "https://:443/", "https://ha.example/#x", "https://ha.example/\nx", "https://%zz/",
		"https://ha.example/" + strings.Repeat("x", maxAddress),
	} {
		if got, err := ParseJSON(give); !errors.Is(err, ErrAddress) || got != (Target{}) {
			t.Errorf("ParseJSON(%.40q) = %v, %v; want ErrAddress", give, got, err)
		}
		if got, err := ParseNtfy(give, ""); !errors.Is(err, ErrAddress) || got != (Target{}) {
			t.Errorf("ParseNtfy(%.40q) = %v, %v; want ErrAddress", give, got, err)
		}
	}
}

func TestParseNtfy(t *testing.T) {
	topic64 := strings.Repeat("a", 64)
	tests := []struct {
		name, address, token string
		want                 error
	}{
		{name: "a topic", address: "https://ntfy.sh/my_topic-1"},
		{name: "a token", address: "https://ntfy.sh/topic", token: "tk_AgQdq7mVBoFD37zQVN29RhuMzNIz2"},
		{name: "below a path", address: "https://home.example/ntfy/topic"},
		{name: "the longest topic", address: "https://ntfy.sh/" + topic64},
		{name: "a topic too long", address: "https://ntfy.sh/" + topic64 + "a", want: ErrTopic},
		{name: "no topic", address: "https://ntfy.sh/", want: ErrTopic},
		{name: "no path", address: "https://ntfy.sh", want: ErrTopic},
		{name: "a slash at the end", address: "https://ntfy.sh/topic/", want: ErrTopic},
		{name: "a bad topic", address: "https://ntfy.sh/my%20topic", want: ErrTopic},
		{name: "a query", address: "https://ntfy.sh/topic?auth=x", want: ErrTopic},
		{name: "a token of two lines", address: "https://ntfy.sh/topic", token: "tk_a\r\nX-Evil: 1", want: ErrToken},
		{name: "a token too long", address: "https://ntfy.sh/topic", token: strings.Repeat("a", maxToken+1), want: ErrToken},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			want := Target{Kind: Ntfy, Address: tt.address, Secret: tt.token}
			if tt.want != nil {
				want = Target{}
			}
			got, err := ParseNtfy(tt.address, tt.token)
			if !errors.Is(err, tt.want) || got != want {
				t.Errorf("ParseNtfy = %q to %q, %v; want %v", got, got.Address, err, tt.want)
			}
		})
	}
}

// What is printed of a target ends up on pages and in the log.
func TestTargetShowsNoSecret(t *testing.T) {
	for want, target := range map[string]Target{
		"ntfy.sh":         {Kind: Ntfy, Address: "https://ntfy.sh/s3cret", Secret: "tk_s3cret"},
		"ha.example:8443": {Kind: JSON, Address: "https://s3cret:s3cret@ha.example:8443/s3cret?k=s3cret"},
		"@my_bot":         {Kind: Telegram, Address: "my_bot", Secret: "1:s3cret", Chat: 5},
	} {
		if got := target.String(); got != want {
			t.Errorf("String = %q, want %q", got, want)
		}
		if got := fmt.Sprintf("%v %+v %s", target, target, target); strings.Contains(got, "s3cret") {
			t.Errorf("printed, it is %q", got)
		}
	}
}
