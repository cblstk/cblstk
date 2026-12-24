package panel

import (
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"

	"git.h0stb3rry.org/cblstk/cblstk/internal/nodeapi"
)

func propertyOf(t *testing.T, ps Properties, key string) Property {
	t.Helper()
	i := slices.IndexFunc(ps.Fields, func(p Property) bool { return p.Key == key })
	if i < 0 {
		t.Fatalf("no field for %s in %+v", key, ps.Fields)
	}
	return ps.Fields[i]
}

func TestProperties(t *testing.T) {
	f := withFiles(t, map[string]string{propertiesFile: "#c\nmotd=\\u00a7aHi\nserver-port=1\nsecret-thing=x\ndifficulty=2\nwhite-list=true\nmax-players=20\n"})

	ps, err := f.svc.Properties(t.Context(), accessActors["owner"], 1)
	if err != nil {
		t.Fatalf("Properties: %v", err)
	}

	var keys []string
	for _, p := range ps.Fields {
		keys = append(keys, p.Key)
	}
	if want := []string{"motd", "difficulty", "max-players", "white-list"}; !slices.Equal(slices.Sorted(slices.Values(keys)), slices.Sorted(slices.Values(want))) {
		t.Errorf("fields = %q, want what the file has and cblstk knows: %q", keys, want)
	}
	if ps.New || ps.Sum != sumOf(f.node.files[propertiesFile]) {
		t.Errorf("New %t, Sum %q", ps.New, ps.Sum)
	}
	if got := propertyOf(t, ps, "motd"); got.Value != "§aHi" || got.Kind != PropertyText {
		t.Errorf("motd = %+v", got)
	}
	// Minecraft 1.13 and older write a number here: it stays a choice.
	if got := propertyOf(t, ps, "difficulty"); got.Value != "2" || !slices.Contains(got.Choices, "2") || !slices.Contains(got.Choices, "hard") {
		t.Errorf("difficulty = %+v", got)
	}
	if got := propertyOf(t, ps, "white-list"); !slices.Equal(got.Choices, []string{"true", "false"}) {
		t.Errorf("white-list = %+v", got)
	}
}

func TestPropertiesBeforeTheFirstStart(t *testing.T) {
	f := withFiles(t, nil)
	ctx, owner := t.Context(), accessActors["owner"]

	ps, err := f.svc.Properties(ctx, owner, 1)
	if err != nil || !ps.New || ps.Sum != "" {
		t.Fatalf("Properties = %+v, %v; want a new file's", ps, err)
	}
	propertyOf(t, ps, "level-seed")
	if got := propertyOf(t, ps, "online-mode"); got.Value != "true" {
		t.Errorf("online-mode starts as %q, want true", got.Value)
	}

	if err := f.svc.SetProperties(ctx, owner, 1, ps.Sum, map[string]string{"level-seed": "42", "online-mode": "true"}); err != nil {
		t.Fatalf("SetProperties: %v", err)
	}
	if got := f.node.files[propertiesFile]; got != "level-seed=42\nonline-mode=true\n" {
		t.Errorf("the file = %q", got)
	}
	// The server has started since the form was opened, and wrote its own.
	if err := f.svc.SetProperties(ctx, owner, 1, "", map[string]string{"level-seed": "1"}); !errors.Is(err, nodeapi.ErrFileChanged) {
		t.Errorf("SetProperties over a new file: %v, want ErrFileChanged", err)
	}
}

func TestSetPropertiesTellsHowItWent(t *testing.T) {
	const before = "motd=Hi\n"
	f := withFiles(t, map[string]string{propertiesFile: before})
	set := func(motd string) error {
		return f.svc.SetProperties(t.Context(), accessActors["owner"], 1, sumOf(before), map[string]string{"motd": motd})
	}
	f.node.taskErr = nodeapi.ErrNoSpace
	if err := set("Yo"); !errors.Is(err, nodeapi.ErrNoSpace) {
		t.Errorf("on a full disk: %v, want ErrNoSpace", err)
	}
	if got := scalar(t, f.db, auditRows); got != "" {
		t.Errorf("audit rows = %q for a change that failed", got)
	}
	f.node.taskErr = nil
	if err := set("Yo"); err != nil {
		t.Fatal(err)
	}
	if got := scalar(t, f.db, auditRows); got != "2|file_write|server.properties" {
		t.Errorf("audit rows = %q", got)
	}
}

func TestSetProperties(t *testing.T) {
	const before = "#c\r\nmotd=Hi\r\ndifficulty=2\r\nunknown=x\r\nmax-players=20\r\n"
	tests := []struct {
		name     string
		give     map[string]string
		want     string
		problems []string // a part of each
	}{
		{name: "nothing new", give: map[string]string{"motd": "Hi", "difficulty": "2"}, want: before},
		{name: "two", give: map[string]string{"motd": "Yo §a", "max-players": "5"}, want: "#c\r\nmotd=Yo \\u00a7a\ndifficulty=2\r\nunknown=x\r\nmax-players=5\n"},
		{name: "a choice", give: map[string]string{"difficulty": "hard"}, want: "#c\r\nmotd=Hi\r\ndifficulty=hard\nunknown=x\r\nmax-players=20\r\n"},
		{name: "one the file lacks", give: map[string]string{"pvp": "false"}, want: before + "pvp=false\n"},
		{
			name: "everything wrong", problems: []string{"Difficulty", "Message", "Player limit", "Whitelist", "server-port"},
			give: map[string]string{"difficulty": "3", "motd": "a\nserver-port=1", "max-players": "many", "white-list": "yes", "server-port": "1"},
		},
		{name: "the fewest", give: map[string]string{"max-players": "0"}, want: strings.Replace(before, "max-players=20\r", "max-players=0", 1)},
		{name: "the most", give: map[string]string{"max-players": "100000"}, want: strings.Replace(before, "max-players=20\r", "max-players=100000", 1)},
		{name: "the longest", give: map[string]string{"motd": strings.Repeat("x", 1024)}, want: strings.Replace(before, "motd=Hi\r", "motd="+strings.Repeat("x", 1024), 1)},
		{name: "too few", give: map[string]string{"max-players": "-1"}, problems: []string{"Player limit"}},
		{name: "too long", give: map[string]string{"motd": strings.Repeat("x", 1025)}, problems: []string{"Message"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := withFiles(t, map[string]string{propertiesFile: before})

			err := f.svc.SetProperties(t.Context(), accessActors["owner"], 1, sumOf(before), tt.give)

			if len(tt.problems) == 0 {
				if err != nil || f.node.files[propertiesFile] != tt.want {
					t.Errorf("SetProperties = %v, the file %q; want %q", err, f.node.files[propertiesFile], tt.want)
				}
				return
			}
			pe, ok := errors.AsType[*ProblemsError](err)
			if !ok || !errors.Is(err, ErrInvalidProperties) || len(pe.Problems) != len(tt.problems) {
				t.Fatalf("SetProperties = %v, want %d problems", err, len(tt.problems))
			}
			for _, part := range tt.problems {
				if !strings.Contains(err.Error(), part) {
					t.Errorf("problems = %q, want one about %s", pe.Problems, part)
				}
			}
			if f.node.files[propertiesFile] != before {
				t.Errorf("the file = %q, want it as it was", f.node.files[propertiesFile])
			}
		})
	}
}

func TestSetPropertiesOnAChangedFile(t *testing.T) {
	f := withFiles(t, map[string]string{propertiesFile: "motd=now\n"})
	err := f.svc.SetProperties(t.Context(), accessActors["owner"], 1, sumOf("motd=before\n"), map[string]string{"motd": "x"})
	if !errors.Is(err, nodeapi.ErrFileChanged) {
		t.Errorf("SetProperties: %v, want ErrFileChanged", err)
	}
}

// TestPropertyTable keeps the table of known settings usable.
func TestPropertyTable(t *testing.T) {
	seen := map[string]bool{}
	for _, p := range knownProperties {
		if p.Key == "" || p.Label == "" || seen[p.Key] || p.Key == "server-port" {
			t.Errorf("bad row %+v", p)
		}
		seen[p.Key] = true
		if p.starter != "" || slices.Contains([]string{"motd", "level-seed"}, p.Key) {
			if problem := p.problem(p.starter); problem != "" {
				t.Errorf("%s starts with %q: %s", p.Key, p.starter, problem)
			}
		}
	}
	if len(slices.Collect(maps.Keys(seen))) < 20 {
		t.Errorf("only %d settings", len(seen))
	}
}
