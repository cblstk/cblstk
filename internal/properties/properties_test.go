package properties

import "testing"

func TestGet(t *testing.T) {
	const give = "#Minecraft server properties\n" +
		"! also a comment = no\n" +
		"# goes nowhere \\\n" +
		"after=a comment\n" +
		"\\\n" +
		"late=start\n" +
		"\n" +
		"motd=A Minecraft Server\r\n" +
		"  indented : colon\n" +
		"space separated\n" +
		"tabbed\t=\tx \n" +
		"escaped\\ key\\==\\u00a7aGreen\\tand\\\\\\q\n" +
		"wrapped=one, \\\n   two\n" +
		"backslashes=ends\\\\\n" +
		"empty=\n" +
		"bare\n" +
		"broken=\\u00g1\n" +
		"twice=1\ntwice=2\n" +
		"utf8=süß\n" +
		"last=no newline"
	tests := []struct {
		key    string
		want   string
		wantOK bool
	}{
		{key: "motd", want: "A Minecraft Server", wantOK: true},
		{key: "after", want: "a comment", wantOK: true},
		{key: "late", want: "start", wantOK: true},
		{key: "indented", want: "colon", wantOK: true},
		{key: "space", want: "separated", wantOK: true},
		{key: "tabbed", want: "x ", wantOK: true},
		{key: "escaped key=", want: "§aGreen\tand\\q", wantOK: true},
		{key: "wrapped", want: "one, two", wantOK: true},
		{key: "backslashes", want: "ends\\", wantOK: true},
		{key: "empty", want: "", wantOK: true},
		{key: "bare", want: "", wantOK: true},
		{key: "broken", want: "u00g1", wantOK: true},
		{key: "twice", want: "2", wantOK: true},
		{key: "utf8", want: "süß", wantOK: true},
		{key: "last", want: "no newline", wantOK: true},
		{key: "also", wantOK: false},
		{key: "#Minecraft", wantOK: false},
		{key: "missing", wantOK: false},
		{key: "", wantOK: false},
	}
	f := Parse(give)
	for _, tt := range tests {
		if got, ok := f.Get(tt.key); got != tt.want || ok != tt.wantOK {
			t.Errorf("Get(%q) = %q, %t; want %q, %t", tt.key, got, ok, tt.want, tt.wantOK)
		}
	}
	if got := f.String(); got != give {
		t.Errorf("String = %q, want the file as it was", got)
	}
}

// TestGetLatin1 is a file from before Minecraft wrote UTF-8.
func TestGetLatin1(t *testing.T) {
	if got, _ := Parse("motd=s\xfc\xdf").Get("motd"); got != "süß" {
		t.Errorf("Get = %q, want süß", got)
	}
}

func TestSet(t *testing.T) {
	tests := []struct {
		name  string
		give  string
		key   string
		value string
		want  string
	}{
		{name: "one of several", give: "# c\na=1\nb = 2\r\nc=3", key: "b", value: "4", want: "# c\na=1\nb=4\nc=3"},
		{name: "a new one", give: "a=1\n", key: "b", value: "2", want: "a=1\nb=2\n"},
		{name: "after a line that has no end", give: "a=1", key: "b", value: "2", want: "a=1\nb=2\n"},
		{name: "after a Windows line", give: "a=1\r\n", key: "b", value: "2", want: "a=1\r\nb=2\n"},
		{name: "after a comment that ends in a backslash", give: "# c\\\n", key: "b", value: "2", want: "# c\\\nb=2\n"},
		{name: "after a line that goes on over nothing", give: "a=1\\", key: "b", value: "2", want: "a=1\nb=2\n"},
		{name: "after two lines that go on over nothing", give: "a=1\\\n\\", key: "b", value: "2", want: "a=1\nb=2\n"},
		{name: "after three, with ends", give: "a=1\\\r\n\\\r\n\\\r\n", key: "b", value: "2", want: "a=1\nb=2\n"},
		{name: "after blanks", give: "a=1\n  ", key: "b", value: "2", want: "a=1\n  \nb=2\n"},
		{name: "the last characters of ASCII", give: "", key: "a", value: "}~\x7f", want: "a=}~\\u007f\n"},
		{name: "in no file", give: "", key: "motd", value: "hi", want: "motd=hi\n"},
		{name: "a wrapped one", give: "a=1,\\\n 2\nb=3\n", key: "a", value: "4", want: "a=4\nb=3\n"},
		{name: "one that starts on an empty line", give: "\\\na=1\nb=2\n", key: "a", value: "3", want: "a=3\nb=2\n"},
		{name: "one that is there twice", give: "a=1\na=2\n", key: "a", value: "3", want: "a=1\na=3\n"},
		{name: "the same value", give: "a : 1\n", key: "a", value: "1", want: "a : 1\n"},
		{name: "what needs escapes", give: "", key: "k 1", value: " §a\\n\n#=:\t😀", want: "k\\ 1=\\ \\u00a7a\\\\n\\n#=:\\t\\ud83d\\ude00\n"},
		{name: "a key like a comment", give: "", key: "#k=:!", value: "", want: "\\#k\\=\\:\\!=\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := Parse(tt.give)

			f.Set(tt.key, tt.value)

			if got := f.String(); got != tt.want {
				t.Errorf("after Set: %q, want %q", got, tt.want)
			}
			if got, ok := Parse(f.String()).Get(tt.key); got != tt.value || !ok {
				t.Errorf("read back: %q, %t; want %q", got, ok, tt.value)
			}
		})
	}
}

func TestSetTwice(t *testing.T) {
	var f File
	f.Set("a", "1")
	f.Set("a", "2")
	if got, _ := f.Get("a"); got != "2" || f.String() != "a=2\n" {
		t.Errorf("Get = %q from %q, want 2, there once", got, f.String())
	}
}

func FuzzParse(f *testing.F) {
	f.Add("a=1\nb:2\\\n  3\n#c\nd e", "a", "x")
	f.Add("k\\", "k", "\\")
	f.Add("\\u00", " ", "\r\n\f")
	f.Add("\r\r\n\n=v", "", "")
	f.Fuzz(func(t *testing.T, text, key, value string) {
		file := Parse(text)
		if got := file.String(); got != text {
			t.Fatalf("Parse(%q).String() = %q", text, got)
		}
		key, value = string([]rune(key)), string([]rune(value)) // what a form can hold
		other, had := file.Get("other")
		file.Set(key, value)
		again := Parse(file.String())
		if got, ok := again.Get(key); got != value || !ok {
			t.Fatalf("Set(%q, %q) on %q reads back %q, %t from %q", key, value, text, got, ok, file.String())
		}
		if got, ok := again.Get("other"); key != "other" && (got != other || ok != had) {
			t.Fatalf("Set(%q) changed another key from %q to %q", key, other, got)
		}
	})
}
