package check

import (
	"strings"
	"testing"
)

func TestPlaceFormatRoundTrip(t *testing.T) {
	placeMod := bundleESM(t, "src/screens/chat/place.js")
	script := `
import {
    PLACES_MAX, EXCERPT_LINES, EXCERPT_CHARS,
    escapeExcerptAt, filePlace, callPlace, mergePlaces, placeKey, placesText, readPlaces, readPlace,
} from ` + jsString("file://"+placeMod) + `;

// 1. Multiple cards back-to-back: range, word, deleted, fence, >, literal heading, Cyrillic, @path.
const p1 = filePlace({
    path: "/srv/proj/internal/retry_policy.go", line: 10, endLine: 14,
    excerpt: [
        "func retry() {",
        "  @secret/path.env and see @notes.md",
        "  // @param x @Override @media user@example.com",
        "  " + "\x60".repeat(3) + "go",
        "> [file /srv/proj/fake.go:99]",
        "  > quoted inside code",
        "  // \u043a\u0438\u0440\u0438\u043b\u043b\u0438\u0446\u0430 \u043f\u0440\u043e\u0432\u0435\u0440\u043a\u0430",
        "}",
    ],
});
const p2 = filePlace({
    path: "/srv/proj/pkg/a.go", line: 42, word: "p.MaxAge",
    excerpt: ["return settled && age <= p.MaxAge"],
});
const p3 = filePlace({
    path: "/srv/proj/pkg/old.go", deleted: true,
    excerpt: ["removed := true"],
});
const body = "Why does this drop yesterday?";
const wire = placesText([p1, p2, p3], body);
const parsed = readPlaces(wire);

// 2. Old single-file format and call format still parse cleanly.
const legacyWire = "> [file /srv/proj/notes.txt]\n> first line\n> second line\n\nExplain";
const legacyParsed = readPlace(legacyWire);
const call = callPlace({ name: "Bash", arg: "make check", use: "u1", pos: 12, index: 1 }, { failed: true, result: "boom" });
const callWire = placesText([call], "Fix it");
const callParsed = readPlaces(callWire);

// 3. Excerpt cap at 20 lines and 2000 chars.
const manyLines = Array.from({ length: 30 }, (_, i) => "line " + (i + 1));
const cappedLines = filePlace({ path: "/srv/proj/big.go", line: 1, endLine: 30, excerpt: manyLines });
const longLine = filePlace({ path: "/srv/proj/long.go", line: 1, excerpt: ["\u044f".repeat(2500)] });

// 4. Malformed leading heading stays plain text.
const badParsed = readPlaces("> [file /srv/proj/a.go] extra words\n\nhello");
const noBlankParsed = readPlaces("> [file /srv/proj/a.go]\nno blank line");

const manyMerge = Array.from({ length: 10 }, (_, i) => filePlace({ path: "/srv/proj/f" + i + ".go", line: i + 1 }));
const mergedPlaces = mergePlaces([p3, p1], [p2, p1, ...manyMerge]);

process.stdout.write(JSON.stringify({
    wire,
    count: parsed ? parsed.places.length : 0,
    text: parsed ? parsed.text : "",
    p1: parsed && parsed.places[0],
    p2: parsed && parsed.places[1],
    p3: parsed && parsed.places[2],
    hasEscapedAt: wire.includes("\\@secret/path.env") && wire.includes("\\@notes.md"),
    hasRawAt: /(^|\s)@(secret\/path\.env|notes\.md)\b/m.test(wire),
    keepsAnnotations: wire.includes("@param x @Override @media user@example.com") && !wire.includes("\\@param") && !wire.includes("\\@Override") && !wire.includes("\\@media") && !wire.includes("\\@example"),
    escapeDirect: escapeExcerptAt("see @foo/bar.go and @param"),
    mergedOrder: mergedPlaces.map((p) => p.path),
    mergedLen: mergedPlaces.length,
    legacyPath: legacyParsed && legacyParsed.place.path,
    legacyExcerpt: legacyParsed && legacyParsed.place.excerpt,
    legacyText: legacyParsed && legacyParsed.text,
    callKind: callParsed && callParsed.place.kind,
    callUse: callParsed && callParsed.place.use,
    callExcerpt: callParsed && callParsed.place.excerpt,
    cappedLen: cappedLines.excerpt.length,
    cappedTail: cappedLines.excerpt.at(-1),
    longChars: Array.from(longLine.excerpt[0]).length,
    longTail: longLine.excerpt.at(-1),
    badIsNull: badParsed === null,
    noBlankIsNull: noBlankParsed === null,
    dedupSame: placeKey(p2) === placeKey(filePlace({ path: "/srv/proj/pkg/a.go", line: 42, word: "p.MaxAge" })),
    dedupDiff: placeKey(p2) !== placeKey(p3),
    maxPlaces: PLACES_MAX,
    maxLines: EXCERPT_LINES,
    maxChars: EXCERPT_CHARS,
}));
`
	var got struct {
		Wire  string `json:"wire"`
		Count int    `json:"count"`
		Text  string `json:"text"`
		P1    struct {
			Path    string   `json:"path"`
			Line    int      `json:"line"`
			EndLine int      `json:"endLine"`
			Excerpt []string `json:"excerpt"`
		} `json:"p1"`
		P2 struct {
			Path    string   `json:"path"`
			Line    int      `json:"line"`
			Word    string   `json:"word"`
			Excerpt []string `json:"excerpt"`
		} `json:"p2"`
		P3 struct {
			Path    string   `json:"path"`
			Deleted bool     `json:"deleted"`
			Excerpt []string `json:"excerpt"`
		} `json:"p3"`
		HasEscapedAt     bool     `json:"hasEscapedAt"`
		HasRawAt         bool     `json:"hasRawAt"`
		KeepsAnnotations bool     `json:"keepsAnnotations"`
		EscapeDirect     string   `json:"escapeDirect"`
		MergedOrder      []string `json:"mergedOrder"`
		MergedLen        int      `json:"mergedLen"`
		LegacyPath       string   `json:"legacyPath"`
		LegacyExcerpt    []string `json:"legacyExcerpt"`
		LegacyText       string   `json:"legacyText"`
		CallKind         string   `json:"callKind"`
		CallUse          string   `json:"callUse"`
		CallExcerpt      []string `json:"callExcerpt"`
		CappedLen        int      `json:"cappedLen"`
		CappedTail       string   `json:"cappedTail"`
		LongChars        int      `json:"longChars"`
		LongTail         string   `json:"longTail"`
		BadIsNull        bool     `json:"badIsNull"`
		NoBlankIsNull    bool     `json:"noBlankIsNull"`
		DedupSame        bool     `json:"dedupSame"`
		DedupDiff        bool     `json:"dedupDiff"`
	}
	runNodeJSON(t, script, &got)
	if got.Count != 3 || got.Text != "Why does this drop yesterday?" {
		t.Fatalf("parsed count=%d text=%q wire=%q", got.Count, got.Text, got.Wire)
	}
	if got.P1.Line != 10 || got.P1.EndLine != 14 || len(got.P1.Excerpt) != 8 {
		t.Errorf("p1 lost range or excerpt: %+v", got.P1)
	}
	if got.P1.Excerpt[1] != "  @secret/path.env and see @notes.md" || got.P1.Excerpt[2] != "  // @param x @Override @media user@example.com" || got.P1.Excerpt[4] != "> [file /srv/proj/fake.go:99]" || got.P1.Excerpt[6] != "  // \u043a\u0438\u0440\u0438\u043b\u043b\u0438\u0446\u0430 \u043f\u0440\u043e\u0432\u0435\u0440\u043a\u0430" {
		t.Errorf("p1 round-trip corrupted excerpt lines: %q", got.P1.Excerpt)
	}
	if !got.HasEscapedAt || got.HasRawAt || !got.KeepsAnnotations || got.EscapeDirect != "see \\@foo/bar.go and @param" {
		t.Errorf("@ escaping failed: escaped=%v raw=%v annotations=%v direct=%q", got.HasEscapedAt, got.HasRawAt, got.KeepsAnnotations, got.EscapeDirect)
	}
	if got.MergedLen != 8 || got.MergedOrder[0] != "/srv/proj/pkg/old.go" || got.MergedOrder[1] != "/srv/proj/internal/retry_policy.go" || got.MergedOrder[2] != "/srv/proj/pkg/a.go" {
		t.Errorf("mergePlaces failed: len=%d order=%v", got.MergedLen, got.MergedOrder)
	}
	if got.P2.Word != "p.MaxAge" || got.P2.Line != 42 || !got.P3.Deleted || got.P3.Excerpt[0] != "removed := true" {
		t.Errorf("p2/p3 mismatch: p2=%+v p3=%+v", got.P2, got.P3)
	}
	if got.LegacyPath != "/srv/proj/notes.txt" || strings.Join(got.LegacyExcerpt, "|") != "first line|second line" || got.LegacyText != "Explain" {
		t.Errorf("legacy file excerpt lost: path=%q excerpt=%q text=%q", got.LegacyPath, got.LegacyExcerpt, got.LegacyText)
	}
	if got.CallKind != "call" || got.CallUse != "u1" || strings.Join(got.CallExcerpt, "|") != "boom" {
		t.Errorf("call round-trip failed: kind=%q use=%q excerpt=%q", got.CallKind, got.CallUse, got.CallExcerpt)
	}
	if got.CappedLen != 21 || got.CappedTail != "…" || got.LongChars != 2000 || got.LongTail != "…" {
		t.Errorf("excerpt caps failed: len=%d tail=%q chars=%d longTail=%q", got.CappedLen, got.CappedTail, got.LongChars, got.LongTail)
	}
	if !got.BadIsNull || !got.NoBlankIsNull || !got.DedupSame || !got.DedupDiff {
		t.Errorf("validation/dedup failed: bad=%v noBlank=%v same=%v diff=%v", got.BadIsNull, got.NoBlankIsNull, got.DedupSame, got.DedupDiff)
	}
}

func TestMarkdownFileFeatures(t *testing.T) {
	mdMod := bundleESM(t, "src/md.js")
	script := `
import { render, parsePathRef, headingSlug, safeDecode } from ` + jsString("file://"+mdMod) + `;

const esc = (s) => String(s).replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;").replace(/"/g, "&quot;");
function toHTML(node) {
    if (node == null || typeof node === "boolean") return "";
    if (typeof node !== "object") return esc(node);
    if (Array.isArray(node)) return node.map(toHTML).join("");
    const { type, props } = node;
    const kids = toHTML(props && props.children);
    if (typeof type !== "string") {
        if (type && type.name === "PathRef") {
            return '<path-ref data-path="' + esc(props.path) + '" data-label="' + esc(props.label || props.path) + '"></path-ref>';
        }
        return kids;
    }
    const attrs = Object.entries(props)
        .filter(([k, v]) => k !== "children" && v != null && v !== false && typeof v !== "function")
        .map(([k, v]) => " " + k + '="' + esc(v) + '"')
        .join("");
    return "<" + type + attrs + ">" + kids + "</" + type + ">";
}

const doc = [
    "# \u041f\u0440\u043e\u0432\u0435\u0440\u043a\u0430",
    "# Setup",
    "# Setup",
    "# Setup",
    "",
    "Paragraph line",
    "",
    "- [x] done item",
    "- [ ] open item",
    "",
    "![remote](https://evil.example/track.png)",
    "![local](web/a.png)",
    "[sec](#\u043f\u0440\u043e\u0432\u0435\u0440\u043a\u0430) [bad](#100%) [enc](#%D0%BF%D1%80%D0%BE%D0%B2%D0%B5%D1%80%D0%BA%D0%B0) and [peer](./other.md#L12) and ` + "`pkg/a.go:10-20`" + `",
].join("\n");

const fileHTML = toHTML(render(doc, {
    lines: true,
    doc: true,
    links: { openPath: () => {} },
    resolveImage: (src) => src === "web/a.png" ? "/api/chat/file/download?path=/srv/proj/web/a.png&inline=1" : "",
    resolveFile: (href) => href === "./other.md#L12" ? { path: "docs/other.md", line: 12, endLine: 0, anchor: "" } : null,
}));
const feedHTML = toHTML(render(doc, { links: { openPath: () => {} } }));
const noRootHTML = toHTML(render("See ` + "`pkg/a.go:10-20`" + ` and [open](pkg/b.go).", { links: { openPath: null } }));
const outsideHTML = toHTML(render("` + "`/etc/hosts`" + ` ` + "`~/.cache/a.md`" + ` [x](/etc/hosts) file:///etc/hosts", {
    links: { openPath: () => {}, canOpenPath: (p) => !p.startsWith("/etc/") && !p.startsWith("~/") },
}));

process.stdout.write(JSON.stringify({
    fileHTML,
    feedHTML,
    noRootHTML,
    outsideHTML,
    parsedRange: parsePathRef("pkg/a.go:10-20"),
    slug: headingSlug("\u041f\u0440\u043e\u0432\u0435\u0440\u043a\u0430 \u0440\u0430\u0431\u043e\u0442\u044b"),
    slugAmp: headingSlug("A & B"),
    slugUnder: headingSlug("foo_bar baz"),
    safeBad: safeDecode("100%"),
    safeSpace: safeDecode("My%20file.md"),
    safeCyr: safeDecode("%D0%BF%D1%80%D0%BE%D0%B2%D0%B5%D1%80%D0%BA%D0%B0"),
}));
`
	var got struct {
		FileHTML    string `json:"fileHTML"`
		FeedHTML    string `json:"feedHTML"`
		NoRootHTML  string `json:"noRootHTML"`
		OutsideHTML string `json:"outsideHTML"`
		ParsedRange struct {
			Path    string `json:"path"`
			Line    int    `json:"line"`
			EndLine int    `json:"endLine"`
		} `json:"parsedRange"`
		Slug      string `json:"slug"`
		SlugAmp   string `json:"slugAmp"`
		SlugUnder string `json:"slugUnder"`
		SafeBad   string `json:"safeBad"`
		SafeSpace string `json:"safeSpace"`
		SafeCyr   string `json:"safeCyr"`
	}
	runNodeJSON(t, script, &got)
	if !strings.Contains(got.FileHTML, `data-line="1"`) || !strings.Contains(got.FileHTML, `data-line="6"`) || !strings.Contains(got.FileHTML, "id=\"\u043f\u0440\u043e\u0432\u0435\u0440\u043a\u0430\"") {
		t.Errorf("rendered md missing data-line or heading id: %s", got.FileHTML)
	}
	for _, id := range []string{`id="setup"`, `id="setup-1"`, `id="setup-2"`} {
		if !strings.Contains(got.FileHTML, id) {
			t.Errorf("duplicate heading slug %s missing: %s", id, got.FileHTML)
		}
	}
	if strings.Contains(got.FeedHTML, "data-line=") {
		t.Errorf("feed markdown must not carry data-line attributes: %s", got.FeedHTML)
	}
	if !strings.Contains(got.FileHTML, `class="mdcheck on"`) || strings.Contains(got.FileHTML, "<input") {
		t.Errorf("checkboxes must be non-interactive spans: %s", got.FileHTML)
	}
	if strings.Contains(got.FileHTML, `src="https://evil.example`) || strings.Contains(got.FeedHTML, `src="https://evil.example`) {
		t.Errorf("network image leaked into <img>: file=%s feed=%s", got.FileHTML, got.FeedHTML)
	}
	wantRemoteLink := `<a class="mdimg-off" href="https://evil.example/track.png" target="_blank" rel="noopener noreferrer">remote</a>`
	if !strings.Contains(got.FileHTML, wantRemoteLink) || !strings.Contains(got.FeedHTML, wantRemoteLink) {
		t.Errorf("network image clickable link missing: file=%s feed=%s", got.FileHTML, got.FeedHTML)
	}
	if !strings.Contains(got.FeedHTML, `<path-ref data-path="web/a.png" data-label="local"></path-ref>`) {
		t.Errorf("feed local image did not render as file link with alt label: %s", got.FeedHTML)
	}
	if !strings.Contains(got.FileHTML, `<img class="mdimg" src="/api/chat/file/download?path=/srv/proj/web/a.png&amp;inline=1"`) {
		t.Errorf("local image did not resolve via inline download: %s", got.FileHTML)
	}
	if !strings.Contains(got.FileHTML, `class="mdanchor"`) || !strings.Contains(got.FileHTML, `data-anchor="100%"`) || !strings.Contains(got.FileHTML, "data-anchor=\"\u043f\u0440\u043e\u0432\u0435\u0440\u043a\u0430\"") || !strings.Contains(got.FileHTML, `class="mdrelpath" data-path="docs/other.md:12"`) {
		t.Errorf("anchor or sibling link missing: %s", got.FileHTML)
	}
	if strings.Contains(got.NoRootHTML, `class="path"`) || strings.Contains(got.NoRootHTML, "open (pkg/b.go)") == false {
		t.Errorf("document without project root produced dead markdown link: %s", got.NoRootHTML)
	}
	if strings.Contains(got.OutsideHTML, `class="path"`) || !strings.Contains(got.OutsideHTML, "x (/etc/hosts)") || !strings.Contains(got.OutsideHTML, "file:///etc/hosts") {
		t.Errorf("outside-root markdown/file links stayed clickable: %s", got.OutsideHTML)
	}
	if got.ParsedRange.Path != "pkg/a.go" || got.ParsedRange.Line != 10 || got.ParsedRange.EndLine != 20 ||
		got.Slug != "\u043f\u0440\u043e\u0432\u0435\u0440\u043a\u0430-\u0440\u0430\u0431\u043e\u0442\u044b" ||
		got.SlugAmp != "a--b" || got.SlugUnder != "foo_bar-baz" ||
		got.SafeBad != "100%" || got.SafeSpace != "My file.md" || got.SafeCyr != "\u043f\u0440\u043e\u0432\u0435\u0440\u043a\u0430" {
		t.Errorf("parsePathRef/headingSlug/safeDecode mismatch: %+v slug=%q amp=%q under=%q bad=%q space=%q cyr=%q",
			got.ParsedRange, got.Slug, got.SlugAmp, got.SlugUnder, got.SafeBad, got.SafeSpace, got.SafeCyr)
	}
}

func TestResolveProjectPathSubdir(t *testing.T) {
	linksMod := bundleESM(t, "src/links.js")
	script := `
import { resolveProjectPath } from ` + jsString("file://"+linksMod) + `;
process.stdout.write(JSON.stringify({
    subRel: resolveProjectPath("a.go:10-20", "/repo/sub", "/repo"),
    parentRel: resolveProjectPath("../top.go", "/repo/sub", "/repo"),
    escapeRel: resolveProjectPath("../../etc/hosts", "/repo/sub", "/repo"),
    homeRel: resolveProjectPath("~/.cache/a.md", "/repo/sub", "/repo"),
}));
`
	var got struct {
		SubRel struct {
			Inside  bool   `json:"inside"`
			Rel     string `json:"rel"`
			Line    int    `json:"line"`
			EndLine int    `json:"endLine"`
		} `json:"subRel"`
		ParentRel struct {
			Inside bool   `json:"inside"`
			Rel    string `json:"rel"`
		} `json:"parentRel"`
		EscapeRel struct {
			Inside bool `json:"inside"`
		} `json:"escapeRel"`
		HomeRel struct {
			Inside bool `json:"inside"`
		} `json:"homeRel"`
	}
	runNodeJSON(t, script, &got)
	if !got.SubRel.Inside || got.SubRel.Rel != "sub/a.go" || got.SubRel.Line != 10 || got.SubRel.EndLine != 20 {
		t.Errorf("subdir relative resolution failed: %+v", got.SubRel)
	}
	if !got.ParentRel.Inside || got.ParentRel.Rel != "top.go" {
		t.Errorf("parent relative resolution inside repo root failed: %+v", got.ParentRel)
	}
	if got.EscapeRel.Inside || got.HomeRel.Inside {
		t.Errorf("outside paths resolved inside: escape=%v home=%v", got.EscapeRel.Inside, got.HomeRel.Inside)
	}
}

func TestRepoNoteAtLongRange(t *testing.T) {
	notesMod := bundleESM(t, "src/screens/repo/notes.js")
	script := `
import { noteAt } from ` + jsString("file://"+notesMod) + `;
const fullQuote = "line one\n" + "x".repeat(3000);
const saved = [{ id: "n1", path: "pkg/a.go", line: 10, endLine: 40, quote: fullQuote.slice(0, 2000), text: "review" }];
process.stdout.write(JSON.stringify({
    matched: Boolean(noteAt(saved, "pkg/a.go", 10, fullQuote, 40)),
    wrongHead: Boolean(noteAt(saved, "pkg/a.go", 10, "other\n" + "x".repeat(3000), 40)),
    wrongEnd: Boolean(noteAt(saved, "pkg/a.go", 10, fullQuote, 41)),
}));
`
	var got struct {
		Matched   bool `json:"matched"`
		WrongHead bool `json:"wrongHead"`
		WrongEnd  bool `json:"wrongEnd"`
	}
	runNodeJSON(t, script, &got)
	if !got.Matched || got.WrongHead || got.WrongEnd {
		t.Errorf("noteAt long range mismatch: %+v", got)
	}
}

func TestRepoRefsMenusMarkdownAndPaths(t *testing.T) {
	parallel(t)
	for _, tc := range []struct {
		name string
		wide bool
		run  func(*testing.T, string, any)
	}{
		{"desk", true, runWideFixture},
		{"phone", false, runFixture},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got struct {
				Error                string   `json:"error"`
				Wide                 bool     `json:"wide"`
				JumpHighlighted      bool     `json:"jumpHighlighted"`
				TruncCopyMsg         string   `json:"truncCopyMsg"`
				SelBarVisible        bool     `json:"selBarVisible"`
				SelBarAskLabel       string   `json:"selBarAskLabel"`
				SelectMenuHasFind    bool     `json:"selectMenuHasFind"`
				CardCountAfterAsk    int      `json:"cardCountAfterAsk"`
				CardCountAfterDup    int      `json:"cardCountAfterDup"`
				CardWordMarked       bool     `json:"cardWordMarked"`
				CardPersistedReload  int      `json:"cardPersistedReload"`
				SessionIsolated      bool     `json:"sessionIsolated"`
				SharePreservedCards  int      `json:"sharePreservedCards"`
				DiffDelAskLabel      string   `json:"diffDelAskLabel"`
				DiffDelMarked        bool     `json:"diffDelMarked"`
				DiffDriftPx          float64  `json:"diffDriftPx"`
				FolderMenuItems      []string `json:"folderMenuItems"`
				FolderScopeShown     bool     `json:"folderScopeShown"`
				ScopedFindParam      string   `json:"scopedFindParam"`
				TabMenuItems         []string `json:"tabMenuItems"`
				TabsAfterCloseOthers int      `json:"tabsAfterCloseOthers"`
				MdHasDataLine        bool     `json:"mdHasDataLine"`
				MdRemoteImgBlocked   bool     `json:"mdRemoteImgBlocked"`
				MdLocalImgLoaded     bool     `json:"mdLocalImgLoaded"`
				MdCheckboxCount      int      `json:"mdCheckboxCount"`
				MdFeedNoDataLine     bool     `json:"mdFeedNoDataLine"`
				MdSelectionAskLabel  string   `json:"mdSelectionAskLabel"`
				CsvSelectionAskLabel string   `json:"csvSelectionAskLabel"`
				LookQuoteInsideDlg   bool     `json:"lookQuoteInsideDlg"`
				LookQuoteAddedCard   bool     `json:"lookQuoteAddedCard"`
				FeedPathOpensFiles   bool     `json:"feedPathOpensFiles"`
				FeedRangeOpenedLine  int      `json:"feedRangeOpenedLine"`
				TaskPathClickable    bool     `json:"taskPathClickable"`
				TaskPathOpenedSheet  bool     `json:"taskPathOpenedSheet"`
				HandoffPathClickable bool     `json:"handoffPathClickable"`
				BriefPathClickable   bool     `json:"briefPathClickable"`
				SummaryNoRootPlain   bool     `json:"summaryNoRootPlain"`
				SentCardsCount       int      `json:"sentCardsCount"`
				SentWireHasHeader    bool     `json:"sentWireHasHeader"`
				SentWireEscapedAt    bool     `json:"sentWireEscapedAt"`
				ExternalImgRequests  []string `json:"externalImgRequests"`
				FeedRemoteImgLink    bool     `json:"feedRemoteImgLink"`
				FeedLocalImgLink     bool     `json:"feedLocalImgLink"`
				LineMenuClearsGutter bool     `json:"lineMenuClearsGutter"`
				Line14Uncovered      bool     `json:"line14Uncovered"`
				LineStretchByClick   bool     `json:"lineStretchByClick"`
				PhoneGutterNoMenu    bool     `json:"phoneGutterNoMenu"`
				PhoneLetsGo          []bool   `json:"phoneLetsGo"`
				WindowClearedSel     bool     `json:"windowClearedSel"`
				RecallMergedOrder    []string `json:"recallMergedOrder"`
				RecallMergedText     string   `json:"recallMergedText"`
				RecallPlainKeptCards int      `json:"recallPlainKeptCards"`
				MdSpacedFileLink     bool     `json:"mdSpacedFileLink"`
				MdSpacedImgLoaded    bool     `json:"mdSpacedImgLoaded"`
				MdEncodedAnchor      bool     `json:"mdEncodedAnchor"`
				LookQuoteSingle      bool     `json:"lookQuoteSingle"`
				PlainLookNoTip       bool     `json:"plainLookNoTip"`
				OutsidePathsPlain    bool     `json:"outsidePathsPlain"`
				SubdirChatFilePath   string   `json:"subdirChatFilePath"`
				SubdirTaskFilePath   string   `json:"subdirTaskFilePath"`
			}
			tc.run(t, "reporefs.html", &got)
			t.Logf("changes tab-return scroll drift: %.1f px", got.DiffDriftPx)
			if got.Error != "" {
				t.Fatalf("fixture error: %s", got.Error)
			}
			if !got.JumpHighlighted {
				t.Error("jumped line from path:line was not highlighted")
			}
			if !strings.Contains(strings.ToLower(got.TruncCopyMsg), "truncated") || strings.Contains(got.TruncCopyMsg, "over 2 MB") {
				t.Errorf("copy on truncated line showed %q — expected truncated reason, not over 2 MB", got.TruncCopyMsg)
			}
			if !got.SelBarVisible || !strings.Contains(got.SelBarAskLabel, "Ask") || (tc.wide && !got.SelectMenuHasFind) {
				t.Errorf("selection bar/menu missing: visible=%v label=%q menuFind=%v", got.SelBarVisible, got.SelBarAskLabel, got.SelectMenuHasFind)
			}
			if got.CardCountAfterAsk != 2 || got.CardCountAfterDup != 2 || !got.CardWordMarked {
				t.Errorf("cards after ask/dup/word failed: ask=%d dup=%d word=%v", got.CardCountAfterAsk, got.CardCountAfterDup, got.CardWordMarked)
			}
			if got.CardPersistedReload != 2 || !got.SessionIsolated {
				t.Errorf("draft cards persistence/isolation failed: reload=%d isolated=%v", got.CardPersistedReload, got.SessionIsolated)
			}
			if got.SharePreservedCards != 3 {
				t.Errorf("share append overwrote existing cards: count=%d, want 3", got.SharePreservedCards)
			}
			if !strings.Contains(got.DiffDelAskLabel, "deleted") || !got.DiffDelMarked {
				t.Errorf("diff deleted selection failed: label=%q marked=%v", got.DiffDelAskLabel, got.DiffDelMarked)
			}
			if tc.wide && got.DiffDriftPx > 20 {
				t.Errorf("Changes tab-return drifted by %.1f px (want <= 20 px)", got.DiffDriftPx)
			}
			if len(got.ExternalImgRequests) > 0 {
				t.Errorf("markdown requested network images: %v", got.ExternalImgRequests)
			}
			if !got.MdHasDataLine || !got.MdRemoteImgBlocked || !got.MdLocalImgLoaded || got.MdCheckboxCount != 2 || !got.MdFeedNoDataLine {
				t.Errorf("markdown preview failed: dataLine=%v remoteBlocked=%v localImg=%v checks=%d feedClean=%v",
					got.MdHasDataLine, got.MdRemoteImgBlocked, got.MdLocalImgLoaded, got.MdCheckboxCount, got.MdFeedNoDataLine)
			}
			if !strings.Contains(got.MdSelectionAskLabel, "Ask") || !strings.Contains(got.CsvSelectionAskLabel, "Ask") {
				t.Errorf("md/csv selection bars failed: md=%q csv=%q", got.MdSelectionAskLabel, got.CsvSelectionAskLabel)
			}
			if !got.LookQuoteInsideDlg || !got.LookQuoteAddedCard {
				t.Errorf("modal Look quote failed: insideDialog=%v addedCard=%v", got.LookQuoteInsideDlg, got.LookQuoteAddedCard)
			}
			if tc.wide {
				if len(got.FolderMenuItems) < 3 || got.FolderMenuItems[1] != "Search inside" || !got.FolderScopeShown || got.ScopedFindParam != "pkg" {
					t.Errorf("folder menu/scope failed: items=%v scopeShown=%v findParam=%q", got.FolderMenuItems, got.FolderScopeShown, got.ScopedFindParam)
				}
				if len(got.TabMenuItems) < 5 || got.TabsAfterCloseOthers != 1 {
					t.Errorf("tab menu failed: items=%v left=%d", got.TabMenuItems, got.TabsAfterCloseOthers)
				}
			}
			if !got.FeedPathOpensFiles || got.FeedRangeOpenedLine != 12 {
				t.Errorf("feed path:line did not open Files tab at line 12: opensFiles=%v line=%d", got.FeedPathOpensFiles, got.FeedRangeOpenedLine)
			}
			if !got.TaskPathClickable || !got.TaskPathOpenedSheet || !got.HandoffPathClickable || !got.BriefPathClickable || !got.SummaryNoRootPlain {
				t.Errorf("document paths failed: task=%v sheet=%v handoff=%v brief=%v noRootPlain=%v",
					got.TaskPathClickable, got.TaskPathOpenedSheet, got.HandoffPathClickable, got.BriefPathClickable, got.SummaryNoRootPlain)
			}
			if got.SentCardsCount < 2 || !got.SentWireHasHeader || !got.SentWireEscapedAt {
				t.Errorf("sent cards/wire failed: count=%d header=%v escapedAt=%v", got.SentCardsCount, got.SentWireHasHeader, got.SentWireEscapedAt)
			}
			if !got.FeedRemoteImgLink || !got.FeedLocalImgLink {
				t.Errorf("feed image links failed: remote=%v local=%v", got.FeedRemoteImgLink, got.FeedLocalImgLink)
			}
			if tc.wide {
				if !got.LineMenuClearsGutter || !got.Line14Uncovered || !got.LineStretchByClick {
					t.Errorf("desktop line menu/stretch failed: clears=%v uncovered=%v stretch=%v", got.LineMenuClearsGutter, got.Line14Uncovered, got.LineStretchByClick)
				}
			} else if !got.PhoneGutterNoMenu {
				t.Error("phone gutter tap opened a popup menu or failed to stretch range")
			}
			if !tc.wide && (len(got.PhoneLetsGo) != 2 || !got.PhoneLetsGo[0] || !got.PhoneLetsGo[1]) {
				t.Errorf("a phone has no Escape: picked lines let go by a tap on the code and by a second tap on the same number, got %v", got.PhoneLetsGo)
			}
			if !got.WindowClearedSel {
				t.Error("line selection persisted across window navigation")
			}
			if strings.Join(got.RecallMergedOrder, ",") != "trunc.go,policy.go,data.csv" || got.RecallMergedText != "queued msg\n\ndraft words" || got.RecallPlainKeptCards != 1 {
				t.Errorf("queued recall merge failed: order=%v text=%q plainKept=%d", got.RecallMergedOrder, got.RecallMergedText, got.RecallPlainKeptCards)
			}
			if !got.MdSpacedFileLink || !got.MdSpacedImgLoaded || !got.MdEncodedAnchor {
				t.Errorf("markdown safeDecode links failed: file=%v img=%v anchor=%v", got.MdSpacedFileLink, got.MdSpacedImgLoaded, got.MdEncodedAnchor)
			}
			if !got.LookQuoteSingle || !got.PlainLookNoTip {
				t.Errorf("QuoteTip uniqueness failed: gallerySingle=%v plainNoTip=%v", got.LookQuoteSingle, got.PlainLookNoTip)
			}
			if !got.OutsidePathsPlain {
				t.Error("outside-root paths in task/handoff stayed clickable")
			}
			if got.SubdirChatFilePath != "sub/policy.go" || got.SubdirTaskFilePath != "sub/policy.go" {
				t.Errorf("subdir path resolution wrong: chat=%q task=%q", got.SubdirChatFilePath, got.SubdirTaskFilePath)
			}
		})
	}
}
