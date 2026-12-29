package check

import (
	"strings"
	"testing"
)

// An address in an answer is a link wherever it stands: set in bold, in
// italics, or as a markdown link inside bold. Only code keeps it as text, to
// be copied. A markdown link goes where its address says, with or without a
// space before the address: a path opens its file as a path in code does, a
// web address opens in a tab, and any other scheme stays words.
func TestAnAddressIsALinkInBoldAndItalicsToo(t *testing.T) {
	type became struct {
		Text  string `json:"text"`
		Tag   string `json:"tag"`
		Href  string `json:"href"`
		Opens string `json:"opens"`
	}
	type chip struct {
		Text string `json:"text"`
		Path string `json:"path"`
	}
	var got struct {
		Links        []string `json:"links"`
		InBold       int      `json:"inBold"`
		InItalic     int      `json:"inItalic"`
		CodeLinked   bool     `json:"codeLinked"`
		Each         []became `json:"each"`
		BarePaths    []chip   `json:"barePaths"`
		BareInBold   []chip   `json:"bareInBold"`
		BareCopyable []string `json:"bareCopyable"`
		BareLinks    int      `json:"bareLinks"`
		BareText     string   `json:"bareText"`
		NoRootPaths  []chip   `json:"noRootPaths"`
		BracketLinks []string `json:"bracketLinks"`
		BracketText  string   `json:"bracketText"`
		LongMs       float64  `json:"longMs"`
	}
	runFixture(t, "mdlinks.html", &got)
	want := "http://192.168.1.20:8093/board.html,https://b.example/y,https://c.example/z"
	if strings.Join(got.Links, ",") != want {
		t.Errorf("the answer links %v, expected %s", got.Links, want)
	}
	if got.InBold != 2 || got.InItalic != 1 {
		t.Errorf("%d links in bold and %d in italics — an address set in them is dead words", got.InBold, got.InItalic)
	}
	if got.CodeLinked {
		t.Error("an address in code became a link — code is there to be copied")
	}

	cases := []struct {
		name string
		want became
	}{
		{"[a]( /abs/x.md) — a path after a space opens the file", became{Text: "a", Tag: "code", Opens: "/abs/x.md"}},
		{"[a](/abs/x.md) — a path opens the file", became{Text: "a", Tag: "code", Opens: "/abs/x.md"}},
		{"[a](https://x) — a web address is a link", became{Text: "a", Tag: "a", Href: "https://x"}},
		{"[a](javascript:x) — another scheme stays words", became{Text: "a (javascript:x)"}},
		{"[a](javascript:file://...) — embedded file:// inside javascript: stays words", became{Text: "a (javascript:file:///opt/book1/x.md)"}},
		{"[a](data:...) — data scheme stays words", became{Text: "a (data:text/plain,hi)"}},
		{"file:/// inside root — labelled relative to root, opens decoded absolute path", became{Text: "docs/analytics/kontur-lore-audit.md", Tag: "code", Opens: "/opt/book1/docs/analytics/kontur-lore-audit.md"}},
		{"file:/// with percent-encoding and fragment — decoded without fragment", became{Text: "docs/chapter 1.md", Tag: "code", Opens: "/opt/book1/docs/chapter 1.md"}},
		{"file:/// with UTF-8 percent-encoding", became{Text: "docs/caf\u00e9.md", Tag: "code", Opens: "/opt/book1/docs/caf\u00e9.md"}},
		{"file://localhost/ — local host accepted", became{Text: "README.md", Tag: "code", Opens: "/opt/book1/README.md"}},
		{"file:/// outside root — keeps absolute path as label", became{Text: "/etc/hosts", Tag: "code", Opens: "/etc/hosts"}},
		{"file:/// in sibling prefix — keeps absolute path as label", became{Text: "/opt/book10/notes.md", Tag: "code", Opens: "/opt/book10/notes.md"}},
		{"file:/// with .. traversal — refused", became{Text: "climb (file:///opt/book1/../secret.env)"}},
		{"file:/// with encoded .. traversal — refused", became{Text: "encoded-climb (file:///opt/book1/%2e%2e/secret.env)"}},
		{"file:// with foreign host — refused", became{Text: "remote (file://other.host/etc/hosts)"}},
		{"[#N [title]](https://…) — brackets in the name belong to the name", became{Text: "#1851 [Check of the extension]", Tag: "a", Href: "https://ex.test/pull/1851"}},
		{"[#N [title]](/abs/x.md) — a path under such a name opens the file", became{Text: "#12 [The title]", Tag: "code", Opens: "/abs/x.md"}},
		{"such a link in bold", became{Text: "#12 [The title]", Tag: "b"}},
		{"[ ] [a](https://x) — a box before a link stays a box", became{Text: "[ ] a", Tag: "a", Href: "https://x"}},
		{"[a [b](https://x) — a bracket left open is text before the link", became{Text: "[a b", Tag: "a", Href: "https://x"}},
	}
	if len(got.Each) != len(cases) {
		t.Fatalf("%d links drawn for %d written: %+v", len(got.Each), len(cases), got.Each)
	}
	for i, c := range cases {
		if got.Each[i] != c.want {
			t.Errorf("%s: drawn as %+v, expected %+v", c.name, got.Each[i], c.want)
		}
	}

	wantBare := []chip{
		{Text: "docs/bare note.md", Path: "/opt/book1/docs/bare note.md"},
		{Text: "Makefile", Path: "/opt/book1/Makefile"},
		{Text: "/etc/hosts", Path: "/etc/hosts"},
	}
	if len(got.BarePaths) != len(wantBare) {
		t.Fatalf("bare file:// paths = %+v, want %+v", got.BarePaths, wantBare)
	}
	for i, w := range wantBare {
		if got.BarePaths[i] != w {
			t.Errorf("bare path %d = %+v, want %+v", i, got.BarePaths[i], w)
		}
	}
	if len(got.BareInBold) != 1 || got.BareInBold[0] != (chip{Text: "Makefile", Path: "/opt/book1/Makefile"}) {
		t.Errorf("bare file:// inside bold = %+v", got.BareInBold)
	}
	if len(got.BareCopyable) != 1 || got.BareCopyable[0] != "file:///opt/book1/in-code.md" {
		t.Errorf("file:// inside backticks = %+v, want literal copyable code", got.BareCopyable)
	}
	if got.BareLinks != 0 {
		t.Errorf("file:// produced %d <a> elements, want 0", got.BareLinks)
	}
	if !strings.Contains(got.BareText, "javascript:file:///opt/book1/nope.md") ||
		!strings.Contains(got.BareText, "file:///opt/book1/../nope.env") {
		t.Errorf("refused bare URIs were altered: %q", got.BareText)
	}
	if want := "a [one] https://x/1,b https://x/2"; strings.Join(got.BracketLinks, ",") != want {
		t.Errorf("a line with brackets links %v, expected %s", got.BracketLinks, want)
	}
	if want := "First a [one] and b, a [note] (not a link), #1224 [Title]."; got.BracketText != want {
		t.Errorf("a line with brackets reads %q, expected %q", got.BracketText, want)
	}
	if got.LongMs > 1000 {
		t.Errorf("a long line of open brackets took %.0f ms to read", got.LongMs)
	}
	if len(got.NoRootPaths) != 1 || got.NoRootPaths[0] != (chip{Text: "/opt/book1/docs/a.md", Path: "/opt/book1/docs/a.md"}) {
		t.Errorf("file:// without PathRoot = %+v", got.NoRootPaths)
	}
}
