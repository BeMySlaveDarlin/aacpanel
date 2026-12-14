package check

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestQueuedFileReferencesSurviveTheFeedHandoff(t *testing.T) {
	bundle := bundleFront(t, filepath.Join(webDir, "src/screens/chat/feed.js"))
	var got struct {
		Waiting []struct {
			Shots []struct{ Path string }
			Files []struct{ Path string }
		}
		Local, Delivered int
	}
	launchNode(t, bundle, `
import { outboxRows } from BUNDLE;
const since = "2026-10-09T12:00:00Z";
const text = "inspect this\n/srv/files/notes.txt";
const queue = { messages: [{ text, since, images: ["/srv/files/shot.png"],
    shots: [{ path: "/srv/files/shot.png", upload: "shot.png" }], files: [{ path: "/srv/files/notes.txt", name: "notes.txt" }] }] };
const waiting = outboxRows(queue, [], new Set(), []);
const local = outboxRows(queue, [{ text: "inspect this", from: { files: 2 } }], new Set(), []);
const delivered = outboxRows(queue, [], new Set(), [{ role: "me", at: since, text: text + "\n/srv/files/shot.png" }]);
process.stdout.write(JSON.stringify({ waiting, local: local.length, delivered: delivered.length }));
`, &got)
	if len(got.Waiting) != 1 || len(got.Waiting[0].Shots) != 1 || got.Waiting[0].Shots[0].Path != "/srv/files/shot.png" ||
		len(got.Waiting[0].Files) != 1 || got.Waiting[0].Files[0].Path != "/srv/files/notes.txt" || got.Local != 0 || got.Delivered != 0 {
		t.Fatalf("queued attachments were lost or duplicated at handoff: %+v", got)
	}
}

// A message just sent is drawn by the screen until the transcript echoes it.
// The rows still on their way are read at render time: the echo and the
// local row never share a frame, and the ones that failed or are held stay.
// A message sent with files reaches the session as its words and one path a
// line after them; the local row carries only the words. The echo is still
// its own, and the row leaves — or it hangs as queued under the delivered one.
func TestARowSentWithFilesLeavesOnItsEcho(t *testing.T) {
	local := []any{
		map[string]any{"key": "a", "text": "look at these", "sent": "look at these", "state": "queued",
			"from": map[string]any{"files": 2}},
		map[string]any{"key": "b", "text": "one.png", "sent": "", "state": "queued", "from": map[string]any{"files": 1}},
		map[string]any{"key": "c", "text": "/opt/x", "sent": "/opt/x", "state": "queued"},
	}
	items := []any{
		map[string]any{"role": "me", "pos": 10, "text": "look at these\n/home/u/.local/share/aacpanel-exec/files/1-a.png\n" +
			"/home/u/.local/share/aacpanel-exec/files/1-b.png"},
		map[string]any{"role": "me", "pos": 20, "text": "/home/u/.local/share/aacpanel-exec/files/2-one.png"},
		map[string]any{"role": "me", "pos": 30, "text": "something else"},
	}
	got := runModuleJS(t, "src/screens/chat/feed.js", "unarrived", [][]any{{local, items}})
	var left []string
	for _, row := range got[0].([]any) {
		left = append(left, row.(map[string]any)["key"].(string))
	}
	if strings.Join(left, ",") != "c" {
		t.Errorf("rows left waiting: %v — the ones sent with files did not recognise their echo, "+
			"or a path the person typed was taken for a file", left)
	}
}

// Gemini echoes a message of pictures alone as a row of pictures, with no row
// of words: the local row leaves on it, or it hangs as queued under the
// delivered pictures. A row of words with pictures still waits for its words,
// and pictures echoed before the row was sent are not its echo.
func TestAPictureOnlyRowLeavesOnItsPictures(t *testing.T) {
	local := []any{
		map[string]any{"key": "pic", "text": "shot.png", "sent": "", "state": "queued", "after": 5,
			"from": map[string]any{"files": 1}},
		map[string]any{"key": "words", "text": "look", "sent": "look", "state": "queued", "after": 5,
			"from": map[string]any{"files": 1}},
		map[string]any{"key": "late", "text": "later.png", "sent": "", "state": "queued", "after": 50,
			"from": map[string]any{"files": 1}},
	}
	items := []any{
		map[string]any{"role": "shots", "pos": 20, "shots": []any{map[string]any{"index": 0}}},
	}
	got := runModuleJS(t, "src/screens/chat/feed.js", "unarrived", [][]any{{local, items}})
	var left []string
	for _, row := range got[0].([]any) {
		left = append(left, row.(map[string]any)["key"].(string))
	}
	if strings.Join(left, ",") != "words,late" {
		t.Errorf("rows left waiting: %v, want words,late — a picture-only row must leave on the pictures echoed "+
			"after it, and only on those", left)
	}
}

func TestUnarrivedRowsAreTheOnesTheFeedHasNotEchoed(t *testing.T) {
	local := []any{
		map[string]any{"key": "a", "text": "hello", "sent": "hello", "state": "queued"},
		map[string]any{"key": "b", "text": "! git status", "sent": "! git status", "state": "queued"},
		map[string]any{"key": "c", "text": "hello", "sent": "hello", "state": "failed", "error": "no"},
		map[string]any{"key": "d", "text": "later", "sent": "later", "state": "held"},
		map[string]any{"key": "e", "text": "not yet", "sent": "not yet", "state": "sending"},
	}
	items := []any{
		map[string]any{"role": "me", "text": "hello", "pos": 10},
		map[string]any{"role": "shell", "text": "git status", "pos": 20},
		map[string]any{"role": "me", "text": "later", "pos": 30},
		map[string]any{"role": "ai", "text": "not yet", "pos": 40},
	}
	got := runModuleJS(t, "src/screens/chat/feed.js", "unarrived", [][]any{
		{local, items},
		{local, []any{}},
	})
	keys := func(rows any) string {
		var out []string
		for _, row := range rows.([]any) {
			out = append(out, row.(map[string]any)["key"].(string))
		}
		return strings.Join(out, ",")
	}
	if want := "c,d,e"; keys(got[0]) != want {
		t.Errorf("unarrived against the feed = %s, expected %s: the echoed message and the command the console ran leave, "+
			"a failed one, a held one and one the answer merely repeats stay", keys(got[0]), want)
	}
	if want := "a,b,c,d,e"; keys(got[1]) != want {
		t.Errorf("unarrived against an empty feed = %s, expected every row in the order it was sent", keys(got[1]))
	}

	screen := screenSrc(t, "src/screens/chat.js")
	for _, want := range []struct{ code, harm string }{
		{"const pending = unarrived(settled, state.items);", "the rows to draw are not read at render time"},
		{"tail=${away ? [] : waiting.map((row) => ({ key: `local-${row.key}`, role: row.role, node: html`",
			"the feed draws the rows straight from the state — a row the transcript echoed stays on screen for a frame, " +
				"twice — or under a key of another kind, or not set as a row of the feed at all; or it draws them under " +
				"a window away from the end, where they do not belong"},
		{"<${FeedRow} item=${row} />", "a pending row is not drawn as a row of the feed"},
		{"setLocal((was) => unarrived(queuedLocal(was, queue), state.items));", "the echoed rows never leave the state"},
	} {
		if !strings.Contains(screen, want.code) {
			t.Errorf("chat.js has no %q — %s", want.code, want.harm)
		}
	}
	if strings.Contains(screen, "${local.map(") {
		t.Error("chat.js draws local rows straight from the state, next to the ones already read as pending")
	}
	if !strings.Contains(screen, "if (box && atEnd) box.scrollTop = box.scrollHeight;\n    }, [waiting.length]);") {
		t.Error("chat.js does not take the feed to its end when a row is sent — the message stands under the edge until the echo comes, and the feed jumps to it then")
	}

	rows := screenSrc(t, "src/screens/chat/rows.js")
	if !strings.Contains(rows, "${mine && (wait || item.at) && html`<div class=\"mstamp\">${wait || stampText(item.at)}</div>`}") {
		t.Error("rows.js does not put the state of a message on its way where its stamp goes — the bubble changes height when the transcript echoes it, and the feed jumps by that")
	}
	for _, line := range []string{`<p class="mwait">queued`, `<p class="mwait"><span class="mclock">`, `<p class="mwait">will go out`} {
		if strings.Contains(rows, line) {
			t.Errorf("rows.js still draws %q inside the bubble — that line is the height the bubble loses on the echo", line)
		}
	}
}

// The chat screen under a real engine: a message is typed and sent, the fake
// host answers, the stub stream echoes it. The feed follows the sent row,
// and no frame shows the message twice when the echo takes the local row's
// place.
func TestASentMessageIsEchoedInPlace(t *testing.T) {
	type shot struct {
		Count        int     `json:"count"`
		Unique       int     `json:"unique"`
		Cls          string  `json:"cls"`
		Stamp        string  `json:"stamp"`
		Wait         string  `json:"wait"`
		ScrollTop    float64 `json:"scrollTop"`
		ScrollHeight float64 `json:"scrollHeight"`
		ClientHeight float64 `json:"clientHeight"`
	}
	var got struct {
		Before  shot           `json:"before"`
		Queued  shot           `json:"queued"`
		Frames  []shot         `json:"frames"`
		Settled shot           `json:"settled"`
		Debug   map[string]any `json:"debug"`
	}
	if _, err := os.Stat(webPath("dist/bundle.css")); err != nil {
		t.Skip("web/dist/bundle.css is not built: the geometry of the feed is the stylesheet's — run make front first")
	}
	runFixture(t, "feed.html", &got)

	if got.Queued.Count != got.Before.Count+1 || !strings.Contains(got.Queued.Cls, "queued") {
		t.Fatalf("after the send the feed shows %d own messages against %d, the last one %q — the local row is not drawn (%v)",
			got.Queued.Count, got.Before.Count, got.Queued.Cls, got.Debug)
	}
	if got.Queued.Stamp != "queued" {
		t.Errorf("the sent row carries the stamp %q — its state belongs where the time will be", got.Queued.Stamp)
	}
	if got.Queued.Wait != "" {
		t.Errorf("the queued bubble carries a line of its own %q — that is the height it loses on the echo", got.Queued.Wait)
	}
	if left := got.Queued.ScrollHeight - got.Queued.ScrollTop - got.Queued.ClientHeight; left > 1 {
		t.Errorf("the feed stands %.0f px above its end after the send — the message goes under the edge until the echo comes", left)
	}
	for _, f := range got.Frames {
		if f.Count > got.Queued.Count {
			t.Errorf("a frame shows %d own messages against %d — the echo and the local row were on screen together", f.Count, got.Queued.Count)
			break
		}
	}
	if got.Settled.Count != got.Queued.Count || got.Settled.Unique != got.Settled.Count {
		t.Errorf("after the echo the feed shows %d own messages, %d distinct, against %d before it — a duplicate, or the message is gone",
			got.Settled.Count, got.Settled.Unique, got.Queued.Count)
	}
	if strings.Contains(got.Settled.Cls, "queued") || got.Settled.Stamp == "queued" || got.Settled.Stamp == "" {
		t.Errorf("after the echo the bubble is still %q with the stamp %q — the state and the time did not take over", got.Settled.Cls, got.Settled.Stamp)
	}
	if b, _ := json.Marshal(got.Settled); testing.Verbose() {
		t.Logf("settled: %s", b)
	}
}
