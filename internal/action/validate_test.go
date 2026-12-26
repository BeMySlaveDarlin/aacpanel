package action

import (
	"fmt"
	"strings"
	"testing"
)

func TestResumeIdentifier(t *testing.T) {
	const uuid = "e29e01f1-748c-4a99-9fd6-e3d8827ed5d1"

	cases := []struct {
		name string
		req  Request
		ok   bool
	}{
		{"resume with a uuid", Request{ID: "1", Kind: SessionResume, Target: "aacpanel", Resume: uuid}, true},
		{"resume without a uuid", Request{ID: "1", Kind: SessionResume, Target: "aacpanel"}, false},
		{"a command instead of a uuid", Request{ID: "1", Kind: SessionResume, Target: "aacpanel", Resume: "$(rm -rf /)"}, false},
		{"uuid without dashes", Request{ID: "1", Kind: SessionResume, Target: "aacpanel", Resume: "e29e01f1748c4a999fd6e3d8827ed5d1"}, false},
		{"uuid of the wrong length", Request{ID: "1", Kind: SessionResume, Target: "aacpanel", Resume: "e29e01f1-748c-4a99-9fd6-e3d8827ed5d"}, false},
		{"not hexadecimal", Request{ID: "1", Kind: SessionResume, Target: "aacpanel", Resume: "z29e01f1-748c-4a99-9fd6-e3d8827ed5d1"}, false},
		{"resume of a codex thread", Request{ID: "1", Kind: SessionResume, Target: "codex-27ed5d1a", Resume: uuid,
			Agent: ResumeCodex, Contour: "work"}, true},
		{"resume of codex without the contour", Request{ID: "1", Kind: SessionResume, Target: "codex-27ed5d1a",
			Resume: uuid, Agent: ResumeCodex}, false},
		{"resume of codex with a project", Request{ID: "1", Kind: SessionResume, Target: "codex-27ed5d1a",
			Resume: uuid, Agent: ResumeCodex, Contour: "work", Project: &Project{Path: "/srv/x", Session: "x"}}, false},
		{"resume of another agent", Request{ID: "1", Kind: SessionResume, Target: "x", Resume: uuid, Agent: "gemini",
			Contour: "work"}, false},
		{"an agent on another action", Request{ID: "1", Kind: SessionOpen, Target: "x", Agent: ResumeCodex,
			Contour: "work"}, false},
		{"a contour on a resume of claude", Request{ID: "1", Kind: SessionResume, Target: "x", Resume: uuid,
			Contour: "work"}, false},
		{"open with a uuid", Request{ID: "1", Kind: SessionOpen, Target: "aacpanel", Resume: uuid}, false},
		{"open without a uuid", Request{ID: "1", Kind: SessionOpen, Target: "aacpanel"}, true},
		{"a restart going on with its conversation", Request{ID: "1", Kind: SessionRestart, Target: "aacpanel", Resume: uuid}, true},
		{"a restart starting anew", Request{ID: "1", Kind: SessionRestart, Target: "aacpanel"}, true},
		{"a Codex restart with a handoff", Request{ID: "1", Kind: SessionRestart, Target: "codex-0000abcd",
			Agent: ResumeCodex, Conversation: uuid, Text: "Read the handoff"}, true},
		{"a Codex restart can resume", Request{ID: "1", Kind: SessionRestart, Target: "codex-0000abcd",
			Agent: ResumeCodex, Resume: uuid}, true},
		{"a restart going on with a command", Request{ID: "1", Kind: SessionRestart, Target: "aacpanel", Resume: "$(rm -rf /)"}, false},
		{"a restart going on with a message of the session's", Request{ID: "1", Kind: SessionRestart, Target: "aacpanel",
			Resume: uuid, Text: "Writing the restart tests; next, the executor's case.\nThen make check."}, true},
		{"a message to go on with on a restart starting anew", Request{ID: "1", Kind: SessionRestart,
			Target: "aacpanel", Text: "go on"}, false},
		{"a message to go on with of spaces", Request{ID: "1", Kind: SessionRestart, Target: "aacpanel",
			Resume: uuid, Text: "  \n "}, false},
		{"a message to go on with at the ceiling", Request{ID: "1", Kind: SessionRestart, Target: "aacpanel",
			Resume: uuid, Text: strings.Repeat("é", IntentMax)}, true},
		{"a message to go on with past the ceiling", Request{ID: "1", Kind: SessionRestart, Target: "aacpanel",
			Resume: uuid, Text: strings.Repeat("é", IntentMax+1)}, false},
		{"a message to go on with that a terminal reads as an option", Request{ID: "1", Kind: SessionRestart,
			Target: "aacpanel", Resume: uuid, Text: " - wrote the tests"}, false},
		{"a message to go on with that clears the conversation", Request{ID: "1", Kind: SessionRestart,
			Target: "aacpanel", Resume: uuid, Text: "/clear"}, false},
		{"a message to go on with that runs a command", Request{ID: "1", Kind: SessionRestart,
			Target: "aacpanel", Resume: uuid, Text: " /compact then go on"}, false},
		{"a message to go on with that names a path", Request{ID: "1", Kind: SessionRestart,
			Target: "aacpanel", Resume: uuid, Text: "Go on in /srv/proj with the tests"}, true},
		{"a message to go on with with a control character", Request{ID: "1", Kind: SessionRestart,
			Target: "aacpanel", Resume: uuid, Text: "go\x1b[2Jon"}, false},
		{"a close with a uuid", Request{ID: "1", Kind: SessionClose, Target: "aacpanel", Resume: uuid}, false},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := c.req.Validate()
			if c.ok && err != nil {
				t.Errorf("a sound request is rejected: %v", err)
			}
			if !c.ok && err == nil {
				t.Error("the request is accepted, though it must not be")
			}
		})
	}
}

// A session with no name of its own on the map answers to the name of its
// directory, and a resume from the archive takes the name from the directory
// the conversation ran in: a directory named in Cyrillic, with a space, is
// resumed as claude's under its project and as codex's by its thread.
func TestADirectoryNameInAnotherScriptIsATarget(t *testing.T) {
	const uuid = "e29e01f1-748c-4a99-9fd6-e3d8827ed5d1"
	// "my project" in Russian, and the same with its short i spelled as i and a
	// combining breve.
	name := "\u043c\u043e\u0439 \u043f\u0440\u043e\u0435\u043a\u0442"
	decomposed := "\u043c\u043e\u0438\u0306 \u043f\u0440\u043e\u0435\u043a\u0442"
	dir := "/srv/" + name

	for _, req := range []Request{
		{ID: "1", Kind: SessionResume, Target: name, Resume: uuid, Project: &Project{Path: dir, Session: name}},
		{ID: "1", Kind: SessionResume, Target: name, Resume: uuid, Agent: ResumeCodex, Contour: "work"},
		{ID: "1", Kind: SessionResume, Target: decomposed, Resume: uuid,
			Project: &Project{Path: "/srv/" + decomposed, Session: decomposed}},
		{ID: "1", Kind: SessionOpen, Target: name, Project: &Project{Path: dir, Session: name}},
		{ID: "1", Kind: SessionSend, Target: name, Text: "hello"},
		{Ask: AskWindow, Target: name},
	} {
		if err := req.Validate(); err != nil {
			t.Errorf("%s of %q is refused: %v", req.Kind+Kind(req.Ask), req.Target, err)
		}
	}

	// What stays out is still out with a letter of another script beside it.
	for _, target := range []string{name + ":0.1", name + "\n", name + "\u00a0", "%" + name, name + "/../x"} {
		req := Request{ID: "1", Kind: SessionResume, Target: target, Resume: uuid,
			Project: &Project{Path: dir, Session: name}}
		if err := req.Validate(); err == nil {
			t.Errorf("target %q is taken", target)
		}
	}
	for _, path := range []string{dir + "\n", dir + "/$(id)", "/srv/" + name + "/../etc"} {
		req := Request{ID: "1", Kind: SessionResume, Target: name, Resume: uuid,
			Project: &Project{Path: path, Session: name}}
		if err := req.Validate(); err == nil {
			t.Errorf("project path %q is taken", path)
		}
	}
}

func TestResumeIsKnown(t *testing.T) {
	if !Valid(SessionResume) {
		t.Fatal("session.resume is missing from Kinds — the executor would reject it as unknown")
	}
}

func TestFileRequestChecksNameAndSize(t *testing.T) {
	ok := func(f *File, text string) Request {
		return Request{ID: "a1", Kind: SessionFile, Target: "aacpanel", Text: text, Files: []File{*f}}
	}

	if err := ok(&File{Name: "shot.png", Data: []byte{1, 2, 3}}, "take a look").Validate(); err != nil {
		t.Fatalf("a plain file is rejected: %v", err)
	}
	if err := ok(&File{Name: "shot.png", Data: []byte{1}}, "").Validate(); err != nil {
		t.Fatalf("a file without a caption is rejected: %v", err)
	}
	if err := ok(&File{Name: "Снимок_экрана_2026-08-31_в_01.05.png", Data: []byte{1}}, "").Validate(); err != nil {
		t.Fatalf("a name in Cyrillic is rejected: %v", err)
	}

	bad := map[string]*File{
		"empty name":             {Name: "", Data: []byte{1}},
		"a way out of the path":  {Name: "..shot.png", Data: []byte{1}},
		"slash in the name":      {Name: "etc/passwd", Data: []byte{1}},
		"space in the name":      {Name: "my photo.png", Data: []byte{1}},
		"right-to-left override": {Name: "shot\u202egnp.exe", Data: []byte{1}},
		"hidden file":            {Name: ".bashrc", Data: []byte{1}},
		"empty content":          {Name: "shot.png", Data: nil},
		"over the size ceiling":  {Name: "shot.png", Data: make([]byte, FileMax+1)},
		"name over the ceiling":  {Name: strings.Repeat("a", fileNameMax+1) + ".png", Data: []byte{1}},
	}
	for name, f := range bad {
		t.Run(name, func(t *testing.T) {
			if err := ok(f, "").Validate(); err == nil {
				t.Errorf("accepted what must not be accepted: %q", f.Name)
			}
		})
	}

	stop := Request{ID: "a1", Kind: ContainerStop, Target: "app", Files: []File{{Name: "a.png", Data: []byte{1}}}}
	if err := stop.Validate(); err == nil {
		t.Error("container.stop accepted a file — the field would reach the executor unnoticed")
	}
}

func TestFilePackChecksCountAndTotal(t *testing.T) {
	pack := func(files ...File) Request {
		return Request{ID: "a1", Kind: SessionFile, Target: "aacpanel", Files: files}
	}
	one := func(name string, n int) File { return File{Name: name, Data: make([]byte, n)} }

	if err := pack(one("a.png", 3), one("b.png", 5), one("c.log", 7)).Validate(); err != nil {
		t.Fatalf("a batch of three files is rejected: %v", err)
	}

	full := make([]File, 0, FilesMax)
	for i := range FilesMax {
		full = append(full, one(fmt.Sprintf("f%d.png", i), 1))
	}
	if err := pack(full...).Validate(); err != nil {
		t.Fatalf("a batch exactly at the ceiling is rejected: %v", err)
	}
	if err := pack(append(full, one("extra.png", 1))...).Validate(); err == nil {
		t.Error("a batch over the count ceiling is accepted")
	}

	half := FilesBytesMax/2 + 1
	if err := pack(one("a.bin", half), one("b.bin", half)).Validate(); err == nil {
		t.Errorf("a batch weighing %d against a ceiling of %d is accepted — it would break in transit",
			2*half, FilesBytesMax)
	}
	if err := pack(one("a.bin", FilesBytesMax/2), one("b.bin", FilesBytesMax/2)).Validate(); err != nil {
		t.Errorf("a batch exactly at the ceiling is rejected: %v", err)
	}

	if err := pack().Validate(); err == nil {
		t.Error("session.file with no attachments is accepted")
	}
	if err := pack(one("a.png", 3), File{Name: "b.png"}).Validate(); err == nil {
		t.Error("an empty file in the middle of the batch is accepted — the session would go read an empty one")
	}
}

// The copy of a picture for the feed is served as a JPEG, and it is held to
// that and to its own ceiling; it does not count against the batch.
func TestFilePreviewIsASmallJPEG(t *testing.T) {
	jpeg := func(n int) []byte { return append([]byte{0xff, 0xd8, 0xff, 0xe0}, make([]byte, n-4)...) }
	req := func(files ...File) Request {
		return Request{ID: "a1", Kind: SessionFile, Target: "aacpanel", Files: files}
	}

	if err := req(File{Name: "IMG_0001.HEIC", Data: []byte("the photo"), Preview: jpeg(PreviewMax)}).Validate(); err != nil {
		t.Fatalf("a copy at its ceiling is rejected: %v", err)
	}
	if err := req(File{Name: "IMG_0001.HEIC", Data: []byte("the photo"), Preview: jpeg(PreviewMax + 1)}).Validate(); err == nil {
		t.Error("a copy over its ceiling is accepted")
	}
	if err := req(File{Name: "IMG_0001.HEIC", Data: []byte("the photo"), Preview: []byte("<html>a page</html>")}).Validate(); err == nil {
		t.Error("a copy that is not a JPEG is accepted — the collector would serve it as one")
	}
	if err := req(File{Name: "a.bin", Data: make([]byte, FilesBytesMax), Preview: jpeg(PreviewMax)}).Validate(); err != nil {
		t.Errorf("a batch at its ceiling is rejected for the copy beside it: %v", err)
	}
}

func TestCommandRequestKeepsClosedList(t *testing.T) {
	req := func(c *Command) Request {
		return Request{ID: "a1", Kind: SessionCommand, Target: "aacpanel", Command: c}
	}

	if err := req(&Command{Name: "clear"}).Validate(); err != nil {
		t.Fatalf("/clear is rejected: %v", err)
	}
	if err := req(&Command{Name: "model", Arg: "opus[1m]"}).Validate(); err != nil {
		t.Fatalf("/model opus[1m] is rejected: %v", err)
	}
	// The cards of the context and of the plan are drawn by claude itself: the
	// list under the composer sends them as commands, not as messages.
	for _, name := range []string{"context", "usage"} {
		if err := req(&Command{Name: name}).Validate(); err != nil {
			t.Errorf("/%s is rejected: %v", name, err)
		}
	}
	// A reload has the session read its plugins or its skills again, and the
	// dash is part of the name.
	for _, name := range []string{"reload-plugins", "reload-skills"} {
		if err := req(&Command{Name: name}).Validate(); err != nil {
			t.Errorf("/%s is rejected: %v", name, err)
		}
	}

	bad := map[string]*Command{
		"no command at all":            nil,
		"command outside the list":     {Name: "permissions"},
		"argument where none is taken": {Name: "clear", Arg: "everything"},
		"an argument to a card":        {Name: "context", Arg: "all"},
		"an argument to a reload":      {Name: "reload-skills", Arg: "all"},
		"half of a reload":             {Name: "reload"},
		"option outside the list":      {Name: "model", Arg: "gpt"},
		"option not named":             {Name: "effort"},
		"a line of its own":            {Name: "clear && rm -rf ~"},
	}
	for name, c := range bad {
		t.Run(name, func(t *testing.T) {
			if err := req(c).Validate(); err == nil {
				t.Errorf("accepted what must not be accepted: %+v", c)
			}
		})
	}

	send := Request{ID: "a1", Kind: SessionSend, Target: "aacpanel", Text: "hello",
		Command: &Command{Name: "clear"}}
	if err := send.Validate(); err == nil {
		t.Error("session.send accepted a slash command — two actions in one request")
	}
}

func TestProjectLimits(t *testing.T) {
	long := Request{ID: "1", Kind: SessionOpen, Target: "aacpanel",
		Project: &Project{Path: "/opt/" + strings.Repeat("a", pathMax), Session: "aacpanel"}}
	if err := long.Validate(); err == nil {
		t.Error("a path over the ceiling is accepted")
	}
	big := Request{ID: "1", Kind: SessionOpen, Target: "aacpanel",
		Project: &Project{Path: "/opt/x", Session: "aacpanel",
			Launch: []byte(`{"a":"` + strings.Repeat("b", launchMax) + `"}`)}}
	if err := big.Validate(); err == nil {
		t.Error("launch parameters over the ceiling are accepted")
	}
}

// The parent of a session goes into its environment and back into the
// snapshot, so it is a session name like any other: one with a way out of a
// path or a character the names never carry is refused, and none is no
// parent at all.
func TestTheParentOfASessionIsASessionName(t *testing.T) {
	open := func(parent string) Request {
		return Request{ID: "1", Kind: SessionOpen, Target: "person",
			Project: &Project{Path: "/srv/person", Session: "person", Parent: parent}}
	}
	for _, good := range []string{"", "aacpanel", "codex-5afc361b", "shop.stage_2", "my lab"} {
		if err := open(good).Validate(); err != nil {
			t.Errorf("parent %q is refused: %v", good, err)
		}
	}
	for _, bad := range []string{"../x", "a/b", "a:b", "x;rm", "x\ny", strings.Repeat("a", targetMax+1)} {
		if err := open(bad).Validate(); err == nil {
			t.Errorf("parent %q is accepted", bad)
		}
	}
}

// session.parent names the session its target stands under by the same rule,
// and names one: a parent missing or the target itself stands it under
// nothing. No other action carries a parent.
func TestAStandUnderNamesAnotherSession(t *testing.T) {
	under := func(target, parent string) Request {
		return Request{ID: "1", Kind: SessionParent, Target: target, Parent: parent}
	}
	if err := under("db-split-01", "db-split").Validate(); err != nil {
		t.Errorf("a child under its parent is refused: %v", err)
	}
	for name, r := range map[string]Request{
		"no parent":          under("db-split-01", ""),
		"itself":             under("db-split-01", "db-split-01"),
		"a way out":          under("db-split-01", "../x"),
		"a slash":            under("db-split-01", "a/b"),
		"a parent elsewhere": {ID: "1", Kind: SessionRename, Target: "person", Rename: "lab", Parent: "lead"},
	} {
		if err := r.Validate(); err == nil {
			t.Errorf("%s is accepted", name)
		}
	}
}

// A resumed codex thread stands under a parent by its address, the tail of
// its id: the target is the base of the title it is given, and a helper that
// ran in its parent's project is resumed with the parent's name there.
func TestAResumedCodexThreadStandsUnderAParentByItsAddress(t *testing.T) {
	const thread = "019a2000-0000-7000-8000-0000000000a1"
	resume := func(target, parent string) Request {
		return Request{ID: "1", Kind: SessionResume, Target: target, Resume: thread, Agent: ResumeCodex,
			Contour: "acme", Parent: parent}
	}
	if err := resume("lead", "lead").Validate(); err != nil {
		t.Errorf("a helper resumed in its parent's project is refused: %v", err)
	}
	if err := resume("lead", "codex-000000a1").Validate(); err == nil {
		t.Error("a thread standing under itself is accepted")
	}
}

// A resumed agy session comes up under a free name after its target (as a
// project open does), never taking its parent's name: a helper resumed in its
// parent's project carries the parent's name in target and must be accepted,
// and CodexSessionName does not apply to agy.
func TestAResumedAgySessionStandsUnderAParentFromTheSameProject(t *testing.T) {
	const conv = "019a2000-0000-7000-8000-0000000000a1"
	resume := func(target, parent string) Request {
		return Request{ID: "1", Kind: SessionResume, Target: target, Resume: conv, Agent: ResumeAgy,
			Contour: "acme", Parent: parent}
	}
	if err := resume("lead", "lead").Validate(); err != nil {
		t.Errorf("an agy helper resumed in its parent's project is refused: %v", err)
	}
	if err := resume("lead", "codex-000000a1").Validate(); err != nil {
		t.Errorf("an agy helper under a codex parent sharing the tail is refused: %v", err)
	}
	if err := resume("lead", "../bad").Validate(); err == nil {
		t.Error("an agy resume with an invalid parent name is accepted")
	}
}

// session.detach names the session alone: what it stands under is the
// snapshot's, and a parent in the request would stand it under that one.
func TestADetachNamesTheSessionAlone(t *testing.T) {
	if !Valid(SessionDetach) {
		t.Fatal("session.detach is missing from Kinds — the executor would reject it as unknown")
	}
	if err := (Request{ID: "1", Kind: SessionDetach, Target: "db-split-01"}).Validate(); err != nil {
		t.Errorf("a detach of a session is refused: %v", err)
	}
	if err := (Request{ID: "1", Kind: SessionDetach, Target: "db-split-01", Parent: "db-split"}).Validate(); err == nil {
		t.Error("a detach naming a parent is accepted")
	}
}

func TestAnswerRequestChecksOwnWords(t *testing.T) {
	ask := func(a *Answer) Request {
		return Request{ID: "a1", Kind: SessionAnswer, Target: "aacpanel", Answer: a}
	}

	good := &Answer{AskID: "toolu_42", Picks: [][]int{{}, {2}}, Texts: []string{"words of my own", ""}}
	if err := ask(good).Validate(); err != nil {
		t.Fatalf("a plain free-form answer is rejected: %v", err)
	}
	multi := &Answer{AskID: "toolu_42", Picks: [][]int{{}}, Texts: []string{"first line\nsecond\twith a tab"}}
	if err := ask(multi).Validate(); err != nil {
		t.Fatalf("a multi-line answer of my own is rejected: %v", err)
	}
	if err := ask(&Answer{AskID: "toolu_42", Picks: [][]int{{1}}}).Validate(); err != nil {
		t.Fatalf("a plain pick is rejected: %v", err)
	}
	// Every option of a multiple choice and words of one's own beside them:
	// whether the question takes both is the executor's, which holds it.
	if err := ask(&Answer{AskID: "toolu_42", Picks: [][]int{{1, 2, 3}}, Texts: []string{"and the rest of it"}}).Validate(); err != nil {
		t.Fatalf("picks beside words of one's own are rejected before the question is seen: %v", err)
	}

	bad := map[string]*Answer{
		"nothing but spaces":        {AskID: "toolu_42", Picks: [][]int{{}}, Texts: []string{"   \n  "}},
		"control character":         {AskID: "toolu_42", Picks: [][]int{{}}, Texts: []string{"my \x1b[31mwords"}},
		"over the ceiling":          {AskID: "toolu_42", Picks: [][]int{{}}, Texts: []string{strings.Repeat("a", AskTextMax+1)}},
		"more words than questions": {AskID: "toolu_42", Picks: [][]int{{1}}, Texts: []string{"", "extra"}},
		"without an id":             {AskID: "", Picks: [][]int{{}}, Texts: []string{"words of my own"}},
	}
	for name, a := range bad {
		t.Run(name, func(t *testing.T) {
			if err := ask(a).Validate(); err == nil {
				t.Error("accepted what must not be accepted")
			}
		})
	}
}

func TestAnswerNotesStandBesidePicks(t *testing.T) {
	ask := func(a *Answer) Request {
		return Request{ID: "a1", Kind: SessionAnswer, Target: "aacpanel", Answer: a}
	}
	if err := ask(&Answer{AskID: "toolu_42", Picks: [][]int{{1}, {2}}, Notes: []string{"darker", ""}}).Validate(); err != nil {
		t.Fatalf("a note beside a pick is rejected: %v", err)
	}
	bad := map[string]*Answer{
		"a note beside nothing":     {AskID: "toolu_42", Picks: [][]int{{}}, Texts: []string{"mine"}, Notes: []string{"why"}},
		"more notes than questions": {AskID: "toolu_42", Picks: [][]int{{1}}, Notes: []string{"", "extra"}},
		"nothing but spaces":        {AskID: "toolu_42", Picks: [][]int{{1}}, Notes: []string{"  "}},
		"control character":         {AskID: "toolu_42", Picks: [][]int{{1}}, Notes: []string{"a \x1b[31mnote"}},
		"over the ceiling":          {AskID: "toolu_42", Picks: [][]int{{1}}, Notes: []string{strings.Repeat("a", AskTextMax+1)}},
	}
	for name, a := range bad {
		t.Run(name, func(t *testing.T) {
			if err := ask(a).Validate(); err == nil {
				t.Error("accepted what must not be accepted")
			}
		})
	}
	dismiss := Request{ID: "a1", Kind: SessionDismiss, Target: "aacpanel",
		Answer: &Answer{AskID: "toolu_42", Notes: []string{"why"}}}
	if err := dismiss.Validate(); err == nil {
		t.Error("dismissing a question carried a note")
	}
}

func TestDismissRequestCarriesOnlyQuestion(t *testing.T) {
	drop := func(a *Answer) Request {
		return Request{ID: "a1", Kind: SessionDismiss, Target: "aacpanel", Answer: a}
	}

	if err := drop(&Answer{AskID: "toolu_42"}).Validate(); err != nil {
		t.Fatalf("dismissing a question is rejected: %v", err)
	}

	bad := map[string]*Answer{
		"no question":   nil,
		"without an id": {AskID: ""},
		"with a pick":   {AskID: "toolu_42", Picks: [][]int{{1}}},
		"with words":    {AskID: "toolu_42", Texts: []string{"words of my own"}},
	}
	for name, a := range bad {
		t.Run(name, func(t *testing.T) {
			if err := drop(a).Validate(); err == nil {
				t.Error("accepted what must not be accepted")
			}
		})
	}

	withText := Request{ID: "a1", Kind: SessionDismiss, Target: "aacpanel",
		Answer: &Answer{AskID: "toolu_42"}, Text: "hello"}
	if err := withText.Validate(); err == nil {
		t.Error("dismissing a question accepted reply text")
	}
}

func TestWorkStopCarriesWhatTheScreenShows(t *testing.T) {
	cases := []struct {
		name string
		req  Request
		ok   bool
	}{
		{"task with a line", Request{ID: "1", Kind: TaskStop, Target: "aacpanel",
			Work: &Work{ID: "bqjjajuiv", Line: "sleep 400"}}, true},
		{"task without work", Request{ID: "1", Kind: TaskStop, Target: "aacpanel"}, false},
		{"task by its id alone, as the stream stops it", Request{ID: "1", Kind: TaskStop, Target: "aacpanel",
			Work: &Work{ID: "bqjjajuiv"}}, true},
		{"task without an id", Request{ID: "1", Kind: TaskStop, Target: "aacpanel",
			Work: &Work{Line: "sleep 400"}}, false},
		{"id with a newline", Request{ID: "1", Kind: TaskStop, Target: "aacpanel",
			Work: &Work{ID: "bqjjajuiv\nrm -rf /", Line: "sleep 400"}}, false},
		{"line over the ceiling", Request{ID: "1", Kind: TaskStop, Target: "aacpanel",
			Work: &Work{ID: "bqjjajuiv", Line: strings.Repeat("a", workLineMax+1)}}, false},
		{"line exactly at the ceiling", Request{ID: "1", Kind: TaskStop, Target: "aacpanel",
			Work: &Work{ID: "bqjjajuiv", Line: strings.Repeat("a", workLineMax)}}, true},
		{"line spanning two lines", Request{ID: "1", Kind: TaskStop, Target: "aacpanel",
			Work: &Work{ID: "bqjjajuiv", Line: "sleep 400\nrm -rf /"}}, false},
		{"agent by name", Request{ID: "1", Kind: AgentStop, Target: "aacpanel",
			Work: &Work{ID: "probe-a"}}, true},
		{"agent with a line", Request{ID: "1", Kind: AgentStop, Target: "aacpanel",
			Work: &Work{ID: "probe-a", Line: "@probe-a"}}, false},
		{"agent without a name", Request{ID: "1", Kind: AgentStop, Target: "aacpanel", Work: &Work{}}, false},
		{"observer by its id", Request{ID: "1", Kind: ObserverStop, Target: "aacpanel",
			Work: &Work{ID: "0123456789abcdef"}}, true},
		{"observer by its name", Request{ID: "1", Kind: ObserverStop, Target: "aacpanel",
			Work: &Work{ID: "wake-2030msk"}}, false},
		{"observer with a line", Request{ID: "1", Kind: ObserverStop, Target: "aacpanel",
			Work: &Work{ID: "0123456789abcdef", Line: "sleep 400"}}, false},
		{"observer without work", Request{ID: "1", Kind: ObserverStop, Target: "aacpanel"}, false},
		{"alarm by its id", Request{ID: "1", Kind: AlarmCancel, Target: "aacpanel",
			Work: &Work{ID: "fedcba9876543210"}}, true},
		{"alarm by an id in capitals", Request{ID: "1", Kind: AlarmCancel, Target: "aacpanel",
			Work: &Work{ID: "FEDCBA9876543210"}}, false},
		{"work on an action that takes none", Request{ID: "1", Kind: SessionStop, Target: "aacpanel",
			Work: &Work{ID: "bqjjajuiv", Line: "sleep 400"}}, false},
		{"Esc into a session", Request{ID: "1", Kind: SessionEscape, Target: "aacpanel"}, true},
		{"Esc carrying words", Request{ID: "1", Kind: SessionEscape, Target: "aacpanel",
			Text: "restart the router"}, false},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := c.req.Validate()
			if c.ok && err != nil {
				t.Errorf("a sound request is rejected: %v", err)
			}
			if !c.ok && err == nil {
				t.Error("an unsound request is let through")
			}
		})
	}
}

// A change of MCP names one server as the session reported it and one of three
// things to do to it; nothing else carries it.
func TestMcpChangeNamesAServerAndWhatToDo(t *testing.T) {
	cases := []struct {
		name string
		req  Request
		ok   bool
	}{
		{"a reconnect", Request{ID: "1", Kind: SessionMcp, Target: "aacpanel",
			Mcp: &McpChange{Server: "claude.ai Gmail", Do: McpReconnect}}, true},
		{"a disable", Request{ID: "1", Kind: SessionMcp, Target: "aacpanel",
			Mcp: &McpChange{Server: "plugin:data:hex", Do: McpDisable}}, true},
		{"something else", Request{ID: "1", Kind: SessionMcp, Target: "aacpanel",
			Mcp: &McpChange{Server: "docker", Do: "authenticate"}}, false},
		{"no server", Request{ID: "1", Kind: SessionMcp, Target: "aacpanel",
			Mcp: &McpChange{Server: " ", Do: McpReconnect}}, false},
		{"a line break in the name", Request{ID: "1", Kind: SessionMcp, Target: "aacpanel",
			Mcp: &McpChange{Server: "docker\nrm", Do: McpReconnect}}, false},
		{"nothing to change", Request{ID: "1", Kind: SessionMcp, Target: "aacpanel"}, false},
		{"a change riding another action", Request{ID: "1", Kind: SessionStop, Target: "aacpanel",
			Mcp: &McpChange{Server: "docker", Do: McpReconnect}}, false},
		{"the question", Request{Ask: AskMcp, Target: "aacpanel"}, true},
		{"the question with no session", Request{Ask: AskMcp}, false},
		{"a discovery", Request{Ask: AskMcp, Target: "aacpanel", Discover: true}, true},
		{"a discovery riding another question", Request{Ask: AskModels, Target: "aacpanel", Discover: true}, false},
		{"a discovery riding an action", Request{ID: "1", Kind: SessionMcp, Target: "aacpanel",
			Mcp: &McpChange{Server: "docker", Do: McpReconnect}, Discover: true}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := c.req.Validate()
			if c.ok && err != nil {
				t.Errorf("a sound request is rejected: %v", err)
			}
			if !c.ok && err == nil {
				t.Error("the request is accepted, though it must not be")
			}
		})
	}
}

// A new name of a session keeps to what a URL, a file name and the list take,
// and only session.rename carries one.
func TestRenameNamesTheSessionSafely(t *testing.T) {
	rename := func(name string) Request {
		return Request{ID: "a1", Kind: SessionRename, Target: "person", Rename: name}
	}
	if err := rename("person-pilot_2.b").Validate(); err != nil {
		t.Fatalf("a sound name is rejected: %v", err)
	}
	bad := map[string]Request{
		"no name":                 rename(""),
		"the same name":           rename("person"),
		"a path":                  rename("a/b"),
		"a flag":                  rename("-rf"),
		"a hidden file":           rename(".env"),
		"a space":                 rename("my session"),
		"a letter outside a-z":    rename("naïve"),
		"too long":                rename(strings.Repeat("a", 65)),
		"a name riding a message": {ID: "a1", Kind: SessionSend, Target: "person", Text: "hi", Rename: "x"},
	}
	for name, r := range bad {
		t.Run(name, func(t *testing.T) {
			if err := r.Validate(); err == nil {
				t.Errorf("accepted %+v", r)
			}
		})
	}
}

// A question for a screen of settings names one the panel shows, and no other
// question carries a screen. The rules of permissions are not among them.
func TestSetupQuestionNamesAScreen(t *testing.T) {
	cases := []struct {
		name string
		req  Request
		ok   bool
	}{
		{"a screen of settings", Request{Ask: AskSetup, Target: "aacpanel", Part: SetupHooks}, true},
		{"a screen the panel does not know", Request{Ask: AskSetup, Target: "aacpanel", Part: "permissions"}, false},
		{"a setup question naming no screen", Request{Ask: AskSetup, Target: "aacpanel"}, false},
		{"a screen riding another question", Request{Ask: AskMcp, Target: "aacpanel", Part: SetupHooks}, false},
		{"a screen with no session", Request{Ask: AskSetup, Part: SetupHooks}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := c.req.Validate()
			if c.ok && err != nil {
				t.Errorf("a sound request is rejected: %v", err)
			}
			if !c.ok && err == nil {
				t.Error("the request is accepted, though it must not be")
			}
		})
	}
}

func TestSwitchSaysWhereAndCarriesItsProject(t *testing.T) {
	project := &Project{Path: "/opt/x", Session: "aacpanel"}
	cases := []struct {
		name string
		req  Request
		ok   bool
	}{
		{"to tmux", Request{ID: "1", Kind: SessionSwitch, Target: "aacpanel",
			Switch: &Switch{To: SwitchConsole}, Project: project}, true},
		{"to the stream, agreeing to what stops", Request{ID: "1", Kind: SessionSwitch, Target: "aacpanel",
			Switch: &Switch{To: SwitchStream, Force: true}, Project: project}, true},
		{"to tmux with a window", Request{ID: "1", Kind: SessionSwitch, Target: "aacpanel",
			Switch: &Switch{To: SwitchConsole, Window: true}, Project: project}, true},
		{"to the stream with a window", Request{ID: "1", Kind: SessionSwitch, Target: "aacpanel",
			Switch: &Switch{To: SwitchStream, Window: true}, Project: project}, false},
		{"nowhere", Request{ID: "1", Kind: SessionSwitch, Target: "aacpanel", Project: project}, false},
		{"somewhere unknown", Request{ID: "1", Kind: SessionSwitch, Target: "aacpanel",
			Switch: &Switch{To: "tmux"}, Project: project}, false},
		{"to tmux without its project, as a terminal asks with the panel down",
			Request{ID: "1", Kind: SessionSwitch, Target: "aacpanel", Switch: &Switch{To: SwitchConsole}}, true},
		{"to the stream without its project", Request{ID: "1", Kind: SessionSwitch, Target: "aacpanel",
			Switch: &Switch{To: SwitchStream}}, false},
		{"a switch riding another action", Request{ID: "1", Kind: SessionClose, Target: "aacpanel",
			Switch: &Switch{To: SwitchConsole}}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := c.req.Validate()
			if c.ok && err != nil {
				t.Errorf("a sound request is rejected: %v", err)
			}
			if !c.ok && err == nil {
				t.Error("the request is accepted, though it must not be")
			}
		})
	}
	if !Valid(SessionSwitch) {
		t.Fatal("session.switch is missing from Kinds — the executor would reject it as unknown")
	}
}

func TestAMessageIDNamesASentOrQueuedMessage(t *testing.T) {
	const id = "e29e01f1-748c-4a99-9fd6-e3d8827ed5d1"
	cases := []struct {
		name string
		req  Request
		ok   bool
	}{
		{"a send that names its message", Request{ID: "1", Kind: SessionSend, Target: "a", Text: "hi", MessageID: id}, true},
		{"a send without one", Request{ID: "1", Kind: SessionSend, Target: "a", Text: "hi"}, true},
		{"taking a message back", Request{ID: "1", Kind: SessionUnqueue, Target: "a", MessageID: id}, true},
		{"taking back nothing", Request{ID: "1", Kind: SessionUnqueue, Target: "a"}, false},
		{"a message id that is not a uuid", Request{ID: "1", Kind: SessionUnqueue, Target: "a", MessageID: "$(rm)"}, false},
		{"a message id riding another action", Request{ID: "1", Kind: SessionClose, Target: "a", MessageID: id}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := c.req.Validate()
			if c.ok && err != nil {
				t.Errorf("a sound request is rejected: %v", err)
			}
			if !c.ok && err == nil {
				t.Error("the request is accepted, though it must not be")
			}
		})
	}
}

// A call is named by the id of the tool_use block that started it, and only
// the move to the background names one: the id reaches claude as a field of a
// request, and nothing else takes it.
func TestACallToMoveIsNamedByItsUse(t *testing.T) {
	cases := []struct {
		name string
		req  Request
		ok   bool
	}{
		{"one call", Request{ID: "1", Kind: SessionBackground, Target: "a", Use: "toolu_01AbCdEf"}, true},
		{"every call in the foreground", Request{ID: "1", Kind: SessionBackground, Target: "a"}, true},
		{"an id with a quote", Request{ID: "1", Kind: SessionBackground, Target: "a", Use: `toolu_"x`}, false},
		{"an id over the ceiling", Request{ID: "1", Kind: SessionBackground, Target: "a",
			Use: "toolu_" + strings.Repeat("a", idMax)}, false},
		{"a call riding another action", Request{ID: "1", Kind: SessionStop, Target: "a", Use: "toolu_01AbCdEf"}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := c.req.Validate()
			if c.ok && err != nil {
				t.Errorf("a sound request is rejected: %v", err)
			}
			if !c.ok && err == nil {
				t.Error("the request is accepted, though it must not be")
			}
		})
	}
}

// A letter names the conversation it comes from, as a uuid, and nothing else
// carries one: a message of the person that named a sender would be taken
// for a letter. Its text is held to what any message is, and it does not wait
// in the queue of the stream to be taken back from there; a slash in it runs
// no command, since the model reads it inside the envelope.
func TestALetterNamesTheConversationItComesFrom(t *testing.T) {
	const id = "e29e01f1-748c-4a99-9fd6-e3d8827ed5d1"
	cases := []struct {
		name string
		req  Request
		ok   bool
	}{
		{"a letter", Request{ID: "1", Kind: SessionLetter, Target: "a", Text: "hi", From: id}, true},
		{"a letter that starts with a slash", Request{ID: "1", Kind: SessionLetter, Target: "a", Text: "/clear the cache", From: id}, true},
		{"a letter from nobody", Request{ID: "1", Kind: SessionLetter, Target: "a", Text: "hi"}, false},
		{"a letter from a command", Request{ID: "1", Kind: SessionLetter, Target: "a", Text: "hi", From: "$(rm)"}, false},
		{"a letter with a message id", Request{ID: "1", Kind: SessionLetter, Target: "a", Text: "hi", From: id, MessageID: id}, false},
		{"a message that names a sender", Request{ID: "1", Kind: SessionSend, Target: "a", Text: "hi", From: id}, false},
		{"a sender riding another action", Request{ID: "1", Kind: SessionRestart, Target: "a", From: id}, false},
		{"a letter without text", Request{ID: "1", Kind: SessionLetter, Target: "a", From: id}, false},
		{"a letter longer than a message", Request{ID: "1", Kind: SessionLetter, Target: "a",
			Text: strings.Repeat("x", TextMax+1), From: id}, false},
		{"a letter with a control character", Request{ID: "1", Kind: SessionLetter, Target: "a", Text: "a\x1bb", From: id}, false},
		{"a letter to a path", Request{ID: "1", Kind: SessionLetter, Target: "../a", Text: "hi", From: id}, false},
		{"a letter of codex", Request{ID: "1", Kind: SessionLetter, Target: "a", Text: "hi", From: id,
			FromCodex: &CodexSender{Home: "/home/u/.codex", Dir: "/srv/proj/shop lab"}}, true},
		{"a letter of codex from no thread", Request{ID: "1", Kind: SessionLetter, Target: "a", Text: "hi",
			FromCodex: &CodexSender{Home: "/home/u/.codex", Dir: "/srv/proj"}}, false},
		{"a letter of codex without its home", Request{ID: "1", Kind: SessionLetter, Target: "a", Text: "hi", From: id,
			FromCodex: &CodexSender{Dir: "/srv/proj"}}, false},
		{"a letter of codex from a relative directory", Request{ID: "1", Kind: SessionLetter, Target: "a", Text: "hi",
			From: id, FromCodex: &CodexSender{Home: "/home/u/.codex", Dir: "srv/proj"}}, false},
		{"a letter of codex from a winding directory", Request{ID: "1", Kind: SessionLetter, Target: "a", Text: "hi",
			From: id, FromCodex: &CodexSender{Home: "/home/u/.codex", Dir: "/srv/../etc"}}, false},
		{"a letter of codex from a directory with a control", Request{ID: "1", Kind: SessionLetter, Target: "a",
			Text: "hi", From: id, FromCodex: &CodexSender{Home: "/home/u/.codex", Dir: "/srv/a\nb"}}, false},
		{"a codex sender riding a message", Request{ID: "1", Kind: SessionSend, Target: "a", Text: "hi",
			FromCodex: &CodexSender{Home: "/home/u/.codex", Dir: "/srv/proj"}}, false},
	}
	err := Request{ID: "1", Kind: SessionLetter, Target: "a", Text: "hi"}.Validate()
	if err == nil || !strings.Contains(err.Error(), "without the conversation it comes from") {
		t.Errorf("a letter from nobody is refused as %v, not for having no sender", err)
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := c.req.Validate()
			if c.ok && err != nil {
				t.Errorf("a sound request is rejected: %v", err)
			}
			if !c.ok && err == nil {
				t.Error("the request is accepted, though it must not be")
			}
		})
	}
}

// The older models of a catalogue have no alias, and /model takes them by id;
// the id goes to the session as a line of text, so its shape is all it may be.
func TestAModelIsTakenByAliasOrByItsID(t *testing.T) {
	req := func(arg string) Request {
		return Request{ID: "a1", Kind: SessionCommand, Target: "aacpanel", Command: &Command{Name: "model", Arg: arg}}
	}
	for _, arg := range []string{"sonnet", "claude-opus-4-8", "claude-fable-5-1[1m]", "claude-haiku-4-5-20251001"} {
		if err := req(arg).Validate(); err != nil {
			t.Errorf("/model %s is rejected: %v", arg, err)
		}
	}
	for _, arg := range []string{"claude-", "claude-opus", "opus-4-8", "claude-opus 4-8", "claude-opus-4-8\n/clear",
		"claude-opus-4-8;rm", "claude-Opus-4-8", "claude-opus-4-8[2m]"} {
		if err := req(arg).Validate(); err == nil {
			t.Errorf("/model %q is accepted", arg)
		}
	}
	effort := Request{ID: "a1", Kind: SessionCommand, Target: "aacpanel",
		Command: &Command{Name: "effort", Arg: "claude-opus-4-8"}}
	if err := effort.Validate(); err == nil {
		t.Error("a model id passed for an effort")
	}
}

// A pick changes one setting — a model of codex may bring its effort — and a
// mode is one of claude's four or codex's four: the ones that stop a session
// asking at all are not a tap away. Which models and efforts of codex exist
// is the daemon's to say, and the executor asks it; here they are held to
// their shape.
func TestASettingIsOneAtATime(t *testing.T) {
	req := func(set *Setting) Request {
		return Request{ID: "a1", Kind: SessionSet, Target: "aacpanel", Setting: set}
	}
	on, off := true, false
	for _, set := range []*Setting{{Mode: "default"}, {Mode: "acceptEdits"}, {Mode: "plan"}, {Mode: "auto"},
		{Model: "sonnet"}, {Model: "claude-opus-4-8"}, {Effort: "xhigh"}, {Effort: Ultracode},
		{Model: "fable", Scope: ScopeDefault}, {Effort: "high", Scope: ScopeSession}, {Effort: Ultracode, Scope: ScopeSession},
		{Mode: "ask"}, {Model: "gpt-6.1-sol"}, {Model: "gpt-5.6-luna", Effort: "low"},
		{Effort: "ultra"}, {Plan: &on}, {Plan: &off}} {
		if err := req(set).Validate(); err != nil {
			t.Errorf("%+v is rejected: %v", *set, err)
		}
	}
	for name, set := range map[string]*Setting{
		"nothing":            nil,
		"an empty setting":   {},
		"two at once":        {Model: "sonnet", Mode: "auto"},
		"an effort and mode": {Effort: "low", Mode: "ask"},
		"a plan and a model": {Model: "gpt-6.1-sol", Plan: &on},
		"no questions":       {Mode: "bypassPermissions"},
		"asking nobody":      {Mode: "dontAsk"},
		"a mode in caps":     {Mode: "Auto"},
		"a model of words":   {Model: "gpt 6"},
		"a model of a path":  {Model: "../gpt"},
		"a model effort":     {Effort: "claude-opus-4-8"},
		"an unknown scope":   {Effort: "high", Scope: "forever"},
		"a mode's scope":     {Mode: "plan", Scope: ScopeSession},
		"a plan's scope":     {Plan: &on, Scope: ScopeSession},
		"ultracode saved":    {Effort: Ultracode, Scope: ScopeDefault},
	} {
		if err := req(set).Validate(); err == nil {
			t.Errorf("%s is accepted", name)
		}
	}
	for _, mode := range []string{"full-access", "never"} {
		err := req(&Setting{Mode: mode}).Validate()
		if err == nil || !strings.Contains(err.Error(), "is not set from the panel") {
			t.Errorf("codex's %s mode: %v", mode, err)
		}
	}
	send := Request{ID: "a1", Kind: SessionSend, Target: "aacpanel", Text: "hi", Setting: &Setting{Mode: "auto"}}
	if err := send.Validate(); err == nil {
		t.Error("session.send carried a setting — two actions in one request")
	}
	if err := (Request{Ask: AskModels}).Validate(); err == nil {
		t.Error("a question about models without a session is accepted")
	}
	if err := (Request{Ask: AskModels, Target: "aacpanel"}).Validate(); err != nil {
		t.Errorf("a question about the models of a session is rejected: %v", err)
	}
}

// The rules of permissions are not opened from the panel in any form: typed as
// a message it would reach a terminal as the command all the same.
func TestPermissionsIsRefusedInEveryForm(t *testing.T) {
	for _, text := range []string{"/permissions", "  /permissions  ", "/Permissions", "/permissions allow Bash",
		"/allowed-tools"} {
		send := Request{ID: "a1", Kind: SessionSend, Target: "aacpanel", Text: text}
		if err := send.Validate(); err == nil || !strings.Contains(err.Error(), "not sent from the panel") {
			t.Errorf("%q went out as a message: %v", text, err)
		}
		file := Request{ID: "a1", Kind: SessionFile, Target: "aacpanel", Text: text,
			Files: []File{{Name: "a.png", Data: []byte("x")}}}
		if err := file.Validate(); err == nil {
			t.Errorf("%q went out as the words beside a file", text)
		}
	}
	command := Request{ID: "a1", Kind: SessionCommand, Target: "aacpanel", Command: &Command{Name: "permissions"}}
	if err := command.Validate(); err == nil {
		t.Error("/permissions went out as a command")
	}
	for _, text := range []string{"tell me about /permissions", "/perm", "/", "permissions"} {
		send := Request{ID: "a1", Kind: SessionSend, Target: "aacpanel", Text: text}
		if err := send.Validate(); err != nil {
			t.Errorf("%q is refused, though it is not the command: %v", text, err)
		}
	}
}

// A question aside carries the question and the side chat so far, and no
// other question carries text at all.
func TestAQuestionAsideIsBoundedLikeAMessage(t *testing.T) {
	turn := SideTurn{Question: "which word?", Response: "tangerine"}
	ok := Request{Ask: AskSide, Target: "aacpanel", Text: "and its first letter?", History: []SideTurn{turn}}
	if err := ok.Validate(); err != nil {
		t.Errorf("a question aside is rejected: %v", err)
	}
	long := make([]SideTurn, sideHistoryMax+1)
	for i := range long {
		long[i] = turn
	}
	for name, r := range map[string]Request{
		"no question":           {Ask: AskSide, Target: "aacpanel"},
		"a question too long":   {Ask: AskSide, Target: "aacpanel", Text: strings.Repeat("a", TextMax+1)},
		"a side chat too long":  {Ask: AskSide, Target: "aacpanel", Text: "why?", History: long},
		"an empty turn":         {Ask: AskSide, Target: "aacpanel", Text: "why?", History: []SideTurn{{Response: "x"}}},
		"no session":            {Ask: AskSide, Text: "why?"},
		"commands with a text":  {Ask: AskCommands, Target: "aacpanel", Text: "why?"},
		"models with a history": {Ask: AskModels, Target: "aacpanel", History: []SideTurn{turn}},
	} {
		if err := r.Validate(); err == nil {
			t.Errorf("%s is accepted", name)
		}
	}
	if err := (Request{Ask: AskCommands, Target: "aacpanel"}).Validate(); err != nil {
		t.Errorf("a question about commands is rejected: %v", err)
	}
}

// Remote Control is switched on or off by saying which, and only
// session.remote says it.
func TestRemoteSaysOnOrOff(t *testing.T) {
	on, off := true, false
	for _, want := range []*bool{&on, &off} {
		if err := (Request{ID: "a1", Kind: SessionRemote, Target: "person", Remote: want}).Validate(); err != nil {
			t.Fatalf("remote control %v is rejected: %v", *want, err)
		}
	}
	bad := map[string]Request{
		"neither on nor off":      {ID: "a1", Kind: SessionRemote, Target: "person"},
		"a switch riding a reply": {ID: "a1", Kind: SessionSend, Target: "person", Text: "hi", Remote: &on},
	}
	for name, r := range bad {
		t.Run(name, func(t *testing.T) {
			if err := r.Validate(); err == nil {
				t.Errorf("accepted %+v", r)
			}
		})
	}
}

// A role is what session.role carries, an empty one clearing it, and what a
// session is opened with; it is held to the length of a role and to text
// without control characters, and no other action carries one.
func TestARoleIsHeldToALengthOfARole(t *testing.T) {
	text := func(s string) *string { return &s }
	opened := func(r *OpenRole) Request {
		return Request{ID: "a1", Kind: SessionOpen, Target: "lab", Project: &Project{Path: "/srv/lab", Session: "lab", Role: r}}
	}
	for name, r := range map[string]Request{
		"a role":                    {ID: "a1", Kind: SessionRole, Target: "person", Role: text("the lead of the db split\non main")},
		"a role cleared":            {ID: "a1", Kind: SessionRole, Target: "person", Role: text("")},
		"the longest role":          {ID: "a1", Kind: SessionRole, Target: "person", Role: text(strings.Repeat("é", 500))},
		"an open with a role":       opened(&OpenRole{Text: "the db split", Opener: "lead"}),
		"an open clearing the role": opened(&OpenRole{}),
	} {
		if err := r.Validate(); err != nil {
			t.Errorf("%s is rejected: %v", name, err)
		}
	}
	for name, r := range map[string]Request{
		"no role":                 {ID: "a1", Kind: SessionRole, Target: "person"},
		"a role too long":         {ID: "a1", Kind: SessionRole, Target: "person", Role: text(strings.Repeat("é", 501))},
		"a bell in a role":        {ID: "a1", Kind: SessionRole, Target: "person", Role: text("a\abell")},
		"a role riding a rename":  {ID: "a1", Kind: SessionRename, Target: "person", Rename: "lab", Role: text("x")},
		"an open with a long one": opened(&OpenRole{Text: strings.Repeat("é", 501)}),
		"an opener of no name":    opened(&OpenRole{Text: "x", Opener: "../lead"}),
	} {
		if err := r.Validate(); err == nil {
			t.Errorf("%s is accepted: %+v", name, r)
		}
	}
}

// A command of codex says what it does in a field of its own, and the check
// holds each field to its command and to the shape codex takes.
func TestTheCommandsOfCodexCarryTheirOwnFields(t *testing.T) {
	cmd := func(c Command) Request {
		return Request{ID: "a1", Kind: SessionCommand, Target: "codex-0000abcd", Command: &c}
	}
	good := map[string]Command{
		"compact":            {Name: "compact"},
		"stop":               {Name: "stop"},
		"uncommitted":        {Name: "review", Review: &Review{Target: ReviewUncommitted}},
		"a branch":           {Name: "review", Review: &Review{Target: ReviewBranch, Branch: "origin/main"}},
		"a commit":           {Name: "review", Review: &Review{Target: ReviewCommit, Commit: "abc1234", Title: "fix it"}},
		"words":              {Name: "review", Review: &Review{Target: ReviewCustom, Instructions: "look at the locks"}},
		"a goal":             {Name: "goal", Goal: &Goal{Do: GoalSet, Objective: "ship it", Budget: 50_000}},
		"a goal, no budget":  {Name: "goal", Goal: &Goal{Do: GoalSet, Objective: "ship it"}},
		"a pause":            {Name: "goal", Goal: &Goal{Do: GoalPause}},
		"a resume":           {Name: "goal", Goal: &Goal{Do: GoalResume}},
		"a clear":            {Name: "goal", Goal: &Goal{Do: GoalClear}},
		"claude's own model": {Name: "model", Arg: "opus"},
	}
	for name, c := range good {
		if err := cmd(c).Validate(); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	bad := map[string]Command{
		"a review that says nothing":      {Name: "review"},
		"a review of nothing known":       {Name: "review", Review: &Review{Target: "everything"}},
		"a branch with no name":           {Name: "review", Review: &Review{Target: ReviewBranch}},
		"a branch that is a flag":         {Name: "review", Review: &Review{Target: ReviewBranch, Branch: "--force"}},
		"a branch out of the path":        {Name: "review", Review: &Review{Target: ReviewBranch, Branch: "a/../b"}},
		"a commit that is no hash":        {Name: "review", Review: &Review{Target: ReviewCommit, Commit: "HEAD~1"}},
		"a title on two lines":            {Name: "review", Review: &Review{Target: ReviewCommit, Commit: "abc1234", Title: "a\nb"}},
		"words with nothing in them":      {Name: "review", Review: &Review{Target: ReviewCustom, Instructions: "  "}},
		"a branch beside the uncommitted": {Name: "review", Review: &Review{Target: ReviewUncommitted, Branch: "main"}},
		"a goal with no objective":        {Name: "goal", Goal: &Goal{Do: GoalSet}},
		"a goal with a debt":              {Name: "goal", Goal: &Goal{Do: GoalSet, Objective: "x", Budget: -1}},
		"a pause with an objective":       {Name: "goal", Goal: &Goal{Do: GoalPause, Objective: "x"}},
		"a goal that does nothing known":  {Name: "goal", Goal: &Goal{Do: "finish"}},
		"a goal that says nothing":        {Name: "goal"},
		"a review beside compact":         {Name: "compact", Review: &Review{Target: ReviewUncommitted}},
		"a goal beside stop":              {Name: "stop", Goal: &Goal{Do: GoalClear}},
		"stop with a word":                {Name: "stop", Arg: "all"},
		"a command nobody has":            {Name: "ps"},
	}
	for name, c := range bad {
		if err := cmd(c).Validate(); err == nil {
			t.Errorf("%s went", name)
		}
	}
}

// A codex thread is named with any printable words on one line; a claude
// session with a key.
func TestTheNameOfACodexThreadIsWords(t *testing.T) {
	rename := func(target, name string) Request {
		return Request{ID: "a1", Kind: SessionRename, Target: target, Rename: name}
	}
	for _, name := range []string{"Σφάλμα σύνδεσης — δεύτερη φορά", "login bug (take 2)"} {
		if err := rename("codex-0000abcd", name).Validate(); err != nil {
			t.Errorf("%q for a codex thread: %v", name, err)
		}
		if err := rename("aacpanel", name).Validate(); err == nil {
			t.Errorf("%q went for a claude session", name)
		}
	}
	for _, name := range []string{"   ", "two\nlines", "a\tb", strings.Repeat("ω", 121), "x\u0085y"} {
		if err := rename("codex-0000abcd", name).Validate(); err == nil {
			t.Errorf("%q went for a codex thread", name)
		}
	}
	for name, codex := range map[string]bool{"codex-0000abcd": true, "codex-0000ABCD": false, "codex-000abcd": false,
		"xcodex-0000abcd": false} {
		if CodexName(name) != codex {
			t.Errorf("%s is a codex name: %v", name, !codex)
		}
	}
}

func TestAgyProtocolValidation(t *testing.T) {
	const uuid = "e29e01f1-748c-4a99-9fd6-e3d8827ed5d1"

	if got := LaunchAgent([]byte(`{"agent":"agy"}`)); got != ResumeAgy {
		t.Fatalf("LaunchAgent(agy) = %q, want %q", got, ResumeAgy)
	}
	for _, tc := range []struct {
		launch, fallback, want string
	}{
		{`{}`, "codex", "codex"},
		{``, "agy", "agy"},
		{`{}`, "", "claude"},
		{`{"agent":"claude"}`, "codex", "claude"},
		{`{"agent":"codex"}`, "agy", "codex"},
		{`{"agent":"agy"}`, "codex", "agy"},
		{`{"agent":"other"}`, "codex", "codex"},
	} {
		if got := LaunchAgentOr([]byte(tc.launch), tc.fallback); got != tc.want {
			t.Errorf("LaunchAgentOr(%s, %q) = %q, want %q", tc.launch, tc.fallback, got, tc.want)
		}
	}

	good := map[string]Request{
		"ask agy models": {Ask: AskAgyModels},
		"open on agy account": {
			ID: "1", Kind: SessionOpen, Target: "site",
			Project: &Project{
				Path: "/srv/site", Session: "site",
				Launch:  []byte(`{"agent":"agy"}`),
				Account: &AccountRef{Contour: "work", Agent: ResumeAgy, Name: "one"},
			},
		},
		"resume agy by contour": {
			ID: "1", Kind: SessionResume, Target: "site", Resume: uuid,
			Agent: ResumeAgy, Contour: "personal",
		},
		"resume agy silently with project and parent": {
			ID: "1", Kind: SessionResume, Target: "site", Resume: uuid,
			Agent: ResumeAgy, Contour: "work", Silent: true, Parent: "lead",
			Project: &Project{
				Path: "/srv/site", Session: "site",
				Launch:  []byte(`{"agent":"agy"}`),
				Account: &AccountRef{Contour: "work", Agent: ResumeAgy, Name: "one"},
			},
		},
		"resume agy on account without project": {
			ID: "1", Kind: SessionResume, Target: "site", Resume: uuid,
			Agent: ResumeAgy, Contour: "work",
			Account: &AccountRef{Contour: "work", Agent: ResumeAgy, Name: "one"},
		},
		"restart agy fresh with handoff": {
			ID: "1", Kind: SessionRestart, Target: "site",
			Agent: ResumeAgy, Conversation: uuid, Text: "Continue with the checklist",
		},
		"restart agy resume": {
			ID: "1", Kind: SessionRestart, Target: "site",
			Agent: ResumeAgy, Resume: uuid,
		},
		"close outside agy": {
			ID: "1", Kind: SessionClose, Target: "agy-11111111",
			Agent: ResumeAgy, Conversation: uuid,
		},
		"set gemini model and effort": {
			ID: "1", Kind: SessionSet, Target: "site",
			Setting: &Setting{Model: "gemini-4-neon", Effort: "low"},
		},
		"set unified mode": {
			ID: "1", Kind: SessionSet, Target: "site",
			Setting: &Setting{Mode: "acceptEdits"},
		},
	}
	for name, r := range good {
		if err := r.Validate(); err != nil {
			t.Errorf("%s rejected: %v", name, err)
		}
	}

	bad := map[string]Request{
		"ask agy models with target":  {Ask: AskAgyModels, Target: "site"},
		"ask agy models with contour": {Ask: AskAgyModels, Contour: "work"},
		"ask agy models with account": {Ask: AskAgyModels, Account: &AccountRef{Contour: "work", Agent: ResumeAgy, Name: "one"}},
		"resume agy without contour or project": {
			ID: "1", Kind: SessionResume, Target: "site", Resume: uuid, Agent: ResumeAgy,
		},
		"resume agy with wrong account agent": {
			ID: "1", Kind: SessionResume, Target: "site", Resume: uuid, Agent: ResumeAgy, Contour: "work",
			Account: &AccountRef{Contour: "work", Agent: ResumeCodex, Name: "one"},
		},
		"open agy on claude account": {
			ID: "1", Kind: SessionOpen, Target: "site",
			Project: &Project{
				Path: "/srv/site", Session: "site",
				Launch:  []byte(`{"agent":"agy"}`),
				Account: &AccountRef{Contour: "work", Agent: "claude", Name: "one"},
			},
		},
		"close outside agy without conversation": {
			ID: "1", Kind: SessionClose, Target: "agy-11111111", Agent: ResumeAgy,
		},
		"close outside agy with caller": {
			ID: "1", Kind: SessionClose, Target: "agy-11111111",
			Agent: ResumeAgy, Conversation: uuid, Caller: uuid,
		},
		"close outside agy sleeping": {
			ID: "1", Kind: SessionClose, Target: "agy-11111111",
			Agent: ResumeAgy, Conversation: uuid, Sleeping: true,
		},
		"close outside agy with contour": {
			ID: "1", Kind: SessionClose, Target: "agy-11111111",
			Agent: ResumeAgy, Conversation: uuid, Contour: "work",
		},
		"close outside codex rejected": {
			ID: "1", Kind: SessionClose, Target: "codex-11111111",
			Agent: ResumeCodex, Conversation: uuid,
		},
	}
	for name, r := range bad {
		if err := r.Validate(); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestSessionConvertValidation(t *testing.T) {
	const uuid = "11111111-1111-4111-8111-111111111111"
	good := map[string]Request{
		"convert to codex": {
			ID: "1", Kind: SessionConvert, Target: "site", Conversation: uuid,
			Project: &Project{Path: "/srv/site", Session: "site", Launch: []byte(`{"agent":"codex"}`)},
		},
		"convert with anyway": {
			ID: "2", Kind: SessionConvert, Target: "site", Conversation: uuid, Anyway: true,
			Project: &Project{Path: "/srv/site", Session: "site", Launch: []byte(`{"agent":"agy"}`)},
		},
	}
	for name, r := range good {
		if err := r.Validate(); err != nil {
			t.Errorf("%s rejected: %v", name, err)
		}
	}
	bad := map[string]Request{
		"missing conversation": {
			ID: "1", Kind: SessionConvert, Target: "site",
			Project: &Project{Path: "/srv/site", Session: "site", Launch: []byte(`{"agent":"codex"}`)},
		},
		"missing project": {
			ID: "1", Kind: SessionConvert, Target: "site", Conversation: uuid,
		},
		"unexpected text": {
			ID: "1", Kind: SessionConvert, Target: "site", Conversation: uuid, Text: "hi",
			Project: &Project{Path: "/srv/site", Session: "site", Launch: []byte(`{"agent":"codex"}`)},
		},
	}
	for name, r := range bad {
		if err := r.Validate(); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

func TestSessionMoveValidation(t *testing.T) {
	const (
		conv   = "11111111-1111-4111-8111-111111111111"
		caller = "22222222-2222-4222-8222-222222222222"
	)
	proj := &Project{Path: "/srv/site-wt", Session: "site", Launch: []byte(`{"agent":"agy"}`)}
	good := map[string]Request{
		"self move with intent": {
			ID: "1", Kind: SessionMove, Target: "site", Conversation: conv, Text: "Continue in worktree", Project: proj,
		},
		"self move with anyway": {
			ID: "2", Kind: SessionMove, Target: "site", Conversation: conv, Text: "Continue in worktree", Anyway: true, Project: proj,
		},
		"child move without intent": {
			ID: "3", Kind: SessionMove, Target: "worker", Conversation: conv, Caller: caller, Project: proj,
		},
		"child move with intent": {
			ID: "4", Kind: SessionMove, Target: "worker", Conversation: conv, Caller: caller, Text: "Pick up worktree branch", Project: proj,
		},
		"agy resume fork": {
			ID: "5", Kind: SessionResume, Target: "site", Resume: conv, Agent: ResumeAgy, Fork: true, Project: proj,
		},
	}
	for name, r := range good {
		if err := r.Validate(); err != nil {
			t.Errorf("%s rejected: %v", name, err)
		}
	}
	bad := map[string]Request{
		"missing conversation": {
			ID: "1", Kind: SessionMove, Target: "site", Text: "Continue", Project: proj,
		},
		"missing project": {
			ID: "1", Kind: SessionMove, Target: "site", Conversation: conv, Text: "Continue",
		},
		"self move missing intent": {
			ID: "1", Kind: SessionMove, Target: "site", Conversation: conv, Project: proj,
		},
		"self move slash intent": {
			ID: "1", Kind: SessionMove, Target: "site", Conversation: conv, Text: "/clear", Project: proj,
		},
		"bad caller": {
			ID: "1", Kind: SessionMove, Target: "site", Conversation: conv, Caller: "not-a-uuid", Project: proj,
		},
		"fork on claude resume": {
			ID: "1", Kind: SessionResume, Target: "site", Resume: conv, Fork: true, Project: proj,
		},
		"fork without project": {
			ID: "1", Kind: SessionResume, Target: "site", Resume: conv, Agent: ResumeAgy, Contour: "personal", Fork: true,
		},
		"fork on move": {
			ID: "1", Kind: SessionMove, Target: "site", Conversation: conv, Text: "Continue", Fork: true, Project: proj,
		},
	}
	for name, r := range bad {
		if err := r.Validate(); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}
