package store

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"aacpanel/internal/taskreg"
)

func summaryEvent(t *testing.T, body string) SummaryEvent {
	t.Helper()
	payload, err := json.Marshal(map[string]any{
		"changes": map[string]any{"body": body}, "from": "open", "to": "open", "status": "open",
	})
	if err != nil {
		t.Fatal(err)
	}
	return SummaryEvent{
		projectID: 1, Project: "registry", Number: 1, Title: "Verify the inventory", CurrentStatus: "open",
		Issues: []string{},
		Event: taskreg.Event{
			ID: 1, Kind: "changed", At: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
			Precision: "instant", Actor: "conversation", ActorName: "worker", Origin: "panel", Payload: payload,
		},
	}
}

func summaryAddedText(t *testing.T, row SummaryActivity) (string, bool) {
	t.Helper()
	if _, found := row.Changes["body"]; found {
		t.Fatal("a model record still contains the full body")
	}
	raw, found := row.Changes["appendedText"]
	var text string
	if found {
		if err := json.Unmarshal(raw, &text); err != nil {
			t.Fatal(err)
		}
	}
	return text, found
}

func TestTaskSummaryCompactsAdditionsByProjectWithoutLeakingInternals(t *testing.T) {
	parts := []string{"## Notes\n\nFirst addition.", "## Checks\n\nSecond addition.", "## Result\n\nThird addition."}
	events := []SummaryEvent{}
	body := "Existing description."
	for i, part := range parts {
		body += "\n\n" + part
		row := summaryEvent(t, body)
		row.Event.ID = int64(i + 1)
		row.Event.Kind = []string{"created", "status_changed", "closed"}[i]
		row.Issues = []string{"INV-1", "INV-2"}
		events = append(events, row)
	}
	before, _ := json.Marshal(events)
	projects, refs, err := compactSummaryProjects(events, nil, nil, 800)
	if err != nil {
		t.Fatal(err)
	}
	if len(projects) != 1 || projects[0].Project != "registry" || len(projects[0].Tasks) != 1 || len(projects[0].Tasks[0].Events) != len(parts) {
		t.Fatalf("projects did not group task events under one project: %+v", projects)
	}
	task := projects[0].Tasks[0]
	if task.Ref != "t1" || refs["t1"].Number != 1 || refs["t1"].ThroughEventID != 3 {
		t.Fatalf("opaque ref mapping: task=%+v refs=%+v", task, refs)
	}
	for i, row := range task.Events {
		if got, found := summaryAddedText(t, row); !found || got != parts[i] {
			t.Errorf("event %d: got %q, want %q", i, got, parts[i])
		}
	}
	raw, _ := json.Marshal(projects)
	if strings.Count(string(raw), `"title":`) != 1 {
		t.Fatal("the model input repeats a task header for every event")
	}
	for _, field := range []string{`"number":`, `"actor":`, `"actorName":`, `"at":`, `"id":`, `"precision":`, `"origin":`, `"url":`, `"conversation"`, `"worker"`, `"blockedBy":`, `"order":`, `"external":`} {
		if strings.Contains(string(raw), field) {
			t.Errorf("the model input leaks internal field %s: %s", field, raw)
		}
	}
	after, _ := json.Marshal(events)
	if string(after) != string(before) {
		t.Fatal("compaction changed the recorded facts")
	}
}

func TestTaskSummaryBodyFallbacksAndRuneLimits(t *testing.T) {
	for _, test := range []struct {
		name, body, want string
	}{
		{"last section", "Description.\n\n## Plan\n\nOld plan.\n\n## Result\n\nVerified.", "## Result\n\nVerified."},
		{"section at start", "## Notes\n\nVerified.", "## Notes\n\nVerified."},
		{"replacement", strings.Repeat("é", 801), strings.Repeat("é", 800) + "…"},
		{"exact limit", strings.Repeat("é", 800), strings.Repeat("é", 800)},
		{"inline heading", "Description with ## inline text.", "Description with ## inline text."},
		{"empty replacement", "", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			first := summaryEvent(t, "Unrelated previous body.")
			row := summaryEvent(t, test.body)
			row.Event.ID = 2
			projects, _, err := compactSummaryProjects([]SummaryEvent{first, row}, nil, nil, 800)
			if err != nil {
				t.Fatal(err)
			}
			if got, found := summaryAddedText(t, projects[0].Tasks[0].Events[1]); !found || got != test.want {
				t.Fatalf("got %q, want %q", got, test.want)
			}
		})
	}
}

func TestTaskSummaryKeepsTaskBodiesSeparateAndStripsInternalChanges(t *testing.T) {
	first := summaryEvent(t, "Shared prefix.")
	otherProject := summaryEvent(t, "Shared prefix. Replacement in another project.")
	otherProject.projectID = 2
	otherProject.projectOrder = 1
	otherProject.Project = "billing"
	otherTask := summaryEvent(t, "Shared prefix. Replacement in another task.")
	otherTask.Number = 2
	noBody := summaryEvent(t, "")
	noBody.Event.ID = 2
	noBody.Event.Payload = json.RawMessage(`{"status":"open"}`)
	last := summaryEvent(t, "")
	last.Event.ID = 3
	last.Event.Payload = json.RawMessage(`{"changes":{"body":"Shared prefix. Added.","title":{"from":"Old","to":"New"},"status":{"from":"open","to":"done"},"external":"https://example.com/INV-1","blockedBy":[2,3],"order":4.5},"from":"open","to":"done","status":"done"}`)
	projects, _, err := compactSummaryProjects([]SummaryEvent{first, otherProject, otherTask, noBody, last}, nil, nil, 800)
	if err != nil {
		t.Fatal(err)
	}
	if len(projects) != 2 || len(projects[0].Tasks) != 2 || len(projects[1].Tasks) != 1 {
		t.Fatalf("tasks were merged by name or number alone: %+v", projects)
	}
	activities := []SummaryActivity{
		projects[0].Tasks[0].Events[0],
		projects[1].Tasks[0].Events[0],
		projects[0].Tasks[1].Events[0],
		projects[0].Tasks[0].Events[1],
		projects[0].Tasks[0].Events[2],
	}
	for i, want := range []string{"Shared prefix.", "Shared prefix. Replacement in another project.", "Shared prefix. Replacement in another task.", "", "Added."} {
		got, found := summaryAddedText(t, activities[i])
		if got != want || found != (i != 3) {
			t.Errorf("event %d: got %q, present %v, want %q", i, got, found, want)
		}
	}
	raw, _ := json.Marshal(activities[4])
	if !sameJSON(t, raw, `{"kind":"changed","from":"open","to":"done","changes":{"appendedText":"Added.","title":{"from":"Old","to":"New"}}}`) {
		t.Fatalf("compaction lost changes or kept internal fields: %s", raw)
	}
}

func TestTaskSummaryKeepsImportedStatusTransitions(t *testing.T) {
	for _, test := range []struct {
		kind, payload, from, to string
	}{
		{"closed", `{"status":"cancelled"}`, "", "cancelled"},
		{"status_changed", `{"from":"done","to":"open"}`, "done", "open"},
		{"changed", `{"from":"open","to":"open","status":"open"}`, "", ""},
	} {
		t.Run(test.kind, func(t *testing.T) {
			row := summaryEvent(t, "")
			row.Event.Kind, row.Event.Payload = test.kind, json.RawMessage(test.payload)
			projects, _, err := compactSummaryProjects([]SummaryEvent{row}, nil, nil, 800)
			if err != nil {
				t.Fatal(err)
			}
			event := projects[0].Tasks[0].Events[0]
			if event.From != test.from || event.To != test.to {
				t.Fatalf("status transition: %+v", event)
			}
		})
	}
}

func TestTaskSummaryBudgetShrinksExcerptsBeforeRefusing(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		count, limit int
	}{
		{1, 800}, {350, 300}, {700, 100}, {1400, 0}, {4000, -1},
	} {
		t.Run(fmt.Sprint(test.count), func(t *testing.T) {
			events := make([]SummaryEvent, test.count)
			for i := range events {
				events[i] = summaryEvent(t, strings.Repeat("x", 1000))
				events[i].Number = int64(i + 1)
				events[i].Event.ID = int64(i + 1)
			}
			source, err := buildSummarySource(events, nil, nil, len(events), 0)
			if test.limit < 0 {
				var bad ErrBadRequest
				if !errors.As(err, &bad) || err.Error() != "the period has too much activity for a summary; choose a shorter period" {
					t.Fatalf("overflow without text: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if source.Empty || len(source.Projects) != 1 || len(source.Projects[0].Tasks) != len(events) {
				t.Fatal("the budget dropped events")
			}
			for _, row := range source.Projects[0].Tasks {
				if len(row.Events) != 1 {
					t.Fatal("the budget dropped a task's events")
				}
				text, found := summaryAddedText(t, row.Events[0])
				want := ""
				if test.limit > 0 {
					want = strings.Repeat("x", test.limit) + "…"
				}
				if text != want || found != (test.limit > 0) {
					t.Fatalf("budget %d: got %d runes, present %v", test.limit, len([]rune(text)), found)
				}
			}
			raw, _ := json.Marshal(source.Projects)
			if len(raw) > summaryRecordsBudget {
				t.Fatalf("records exceed the budget: %d bytes", len(raw))
			}
		})
	}
}

func TestTaskSummaryFingerprintUsesUnchangedRawRecords(t *testing.T) {
	first := summaryEvent(t, strings.Repeat("x", 1000))
	first.Event.Payload = append([]byte(" \n"), first.Event.Payload...)
	second := summaryEvent(t, "## Notes\n\nVerified.")
	second.Number = 2
	second.Event.ID = 2
	second.Issues = []string{"INV-1", "INV-2"}
	events := []SummaryEvent{first, second}
	raw, err := json.Marshal(events)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	source, err := buildSummarySource(events, nil, nil, len(events), 0)
	if err != nil {
		t.Fatal(err)
	}
	if source.Fingerprint != hex.EncodeToString(sum[:]) || !reflect.DeepEqual(source.SessionNames, []string{"worker"}) {
		t.Fatalf("identity or session names changed: %+v", source)
	}
	events[0] = summaryEvent(t, strings.Repeat("x", 1000)+"outside the excerpt")
	changed, err := buildSummarySource(events, nil, nil, len(events), 0)
	if err != nil {
		t.Fatal(err)
	}
	if changed.Fingerprint == source.Fingerprint || !reflect.DeepEqual(changed.Projects, source.Projects) {
		t.Fatal("cache identity depends on the excerpt instead of the recorded body")
	}
	empty, err := buildSummarySource(nil, nil, nil, 0, 0)
	emptySum := sha256.Sum256([]byte(`null`))
	if err != nil || !empty.Empty || empty.Fingerprint != hex.EncodeToString(emptySum[:]) || len(empty.Projects) != 0 {
		t.Fatalf("empty period: %+v, %v", empty, err)
	}
}

func TestTaskSummaryBudgetFitsMeasuredWeek(t *testing.T) {
	t.Parallel()
	tasks := make([]taskreg.Task, 111)
	events := []SummaryEvent{}
	initial := strings.Repeat("Initial inventory details. ", 40)
	appendEvent := func(index int, kind string, edit taskreg.Edit) {
		t.Helper()
		before := tasks[index].Status
		changes := edit.Apply(&tasks[index])
		payload := map[string]any{"changes": changes, "from": before, "to": tasks[index].Status, "status": tasks[index].Status}
		rawPayload, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		row := summaryEvent(t, "")
		row.Project = "inventory"
		row.Number = int64(index + 1)
		row.CurrentStatus = tasks[index].Status
		row.Issues = []string{fmt.Sprintf("INV-%05d", index+1)}
		row.Title = "Reconcile inventory records for service " + fmt.Sprint(index+1)
		row.Event.ID = int64(10000 + len(events))
		row.Event.At = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Add(time.Duration(len(events)) * 10 * time.Minute)
		row.Event.Kind = kind
		row.Event.Payload = rawPayload
		events = append(events, row)
	}
	for i := range tasks {
		tasks[i].Status = "open"
		if i >= 82 {
			tasks[i].Markdown = initial
		}
	}
	for i := range 82 {
		appendEvent(i, "created", taskreg.Edit{Title: taskString("Reconcile inventory records"), Markdown: &initial, Replace: true})
	}
	note := strings.Repeat("é", 1600)
	for i := range 438 {
		appendEvent(i%len(tasks), "changed", taskreg.Edit{Markdown: &note})
	}
	for i := range 68 {
		appendEvent(i, "closed", taskreg.Edit{Status: taskString("done"), Markdown: taskString("Inventory verified.")})
	}
	for i := range 14 {
		appendEvent(i, "status_changed", taskreg.Edit{Status: taskString("open"), Markdown: taskString("Verification reopened.")})
	}
	source, err := buildSummarySource(events, nil, nil, len(events), 0)
	if err != nil {
		t.Fatal(err)
	}
	count, hasText := 0, false
	for _, proj := range source.Projects {
		for _, task := range proj.Tasks {
			count += len(task.Events)
			for _, event := range task.Events {
				_, found := summaryAddedText(t, event)
				hasText = hasText || found
			}
		}
	}
	if count != len(events) || len(source.TaskRefs) != len(tasks) || !hasText {
		t.Fatalf("the measured week lost tasks, events or note excerpts: tasks=%d events=%d text=%v", len(source.TaskRefs), count, hasText)
	}
}

func TestTaskSummaryPeriodsVoicedMarksAndRepeatFilteringPG(t *testing.T) {
	s, root := profileStore(t)
	profile := mustProfile(t, s, "Acme", root, 0)
	gFirst := mustGroup(t, s, profile.ID, "Core", 0)
	gSecond := mustGroup(t, s, profile.ID, "Edge", 1)
	dirA := filepath.Join(root, "alpha")
	dirB := filepath.Join(root, "beta")
	for _, d := range []string{dirA, dirB} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// Put beta first in group order so map order (beta, alpha) differs from alphabetical order.
	projBeta := mustProject(t, s, gFirst.ID, "beta", dirB, 0)
	projAlpha := mustProject(t, s, gSecond.ID, "alpha", dirA, 0)
	for _, p := range []ProfileProject{projBeta, projAlpha} {
		if _, err := s.SwitchTaskWriter(t.Context(), p.ID, p.Path, taskreg.Snapshot{}); err != nil {
			t.Fatal(err)
		}
	}
	author := taskreg.Actor{Conversation: "conv-1", Name: "work-ser1063"}
	day1 := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	day2 := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	day3 := time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC)

	titleA, bodyA := "LMS-10: Migrate payment gateway", "Initial migration spec."
	taskA, err := s.WriteTask(t.Context(), projAlpha.ID, 0, author, taskreg.Edit{Title: &titleA, Markdown: &bodyA})
	if err != nil {
		t.Fatal(err)
	}
	titleB, bodyB := "SER-20: Sync stock counts", "Started stock check."
	taskB, err := s.WriteTask(t.Context(), projBeta.ID, 0, author, taskreg.Edit{Title: &titleB, Markdown: &bodyB})
	if err != nil {
		t.Fatal(err)
	}
	titleC, bodyC := "SER-21: Cache invalidation", "Queued for later."
	taskC, err := s.WriteTask(t.Context(), projBeta.ID, 0, author, taskreg.Edit{Title: &titleC, Markdown: &bodyC})
	if err != nil {
		t.Fatal(err)
	}

	pool, err := s.Pool()
	if err != nil {
		t.Fatal(err)
	}
	// Spread events across three separate days to test custom ranges and disjoint day picks.
	if _, err := pool.Exec(t.Context(), `UPDATE task_events SET at=$1 WHERE project_id=$2 AND task_number=$3`, day1, projAlpha.ID, taskA.Number); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE task_events SET at=$1 WHERE project_id=$2 AND task_number=$3`, day2, projBeta.ID, taskB.Number); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), `UPDATE task_events SET at=$1 WHERE project_id=$2 AND task_number=$3`, day3, projBeta.ID, taskC.Number); err != nil {
		t.Fatal(err)
	}

	// Disjoint days: day 1 and day 3 must exclude day 2 (taskB) and order projects by map order (beta before alpha).
	daysQuery := TaskSummaryQuery{
		ContourID: profile.ID,
		Mode:      SummaryPeriodDays,
		Days:      []string{"2026-12-01", "2026-12-03"},
		Windows: []TimeWindow{
			{From: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), Until: time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)},
			{From: time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC), Until: time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)},
		},
	}
	daysSrc, err := s.TaskSummarySource(t.Context(), daysQuery)
	if err != nil {
		t.Fatal(err)
	}
	if len(daysSrc.Projects) != 2 || daysSrc.Projects[0].Project != "beta" || daysSrc.Projects[1].Project != "alpha" {
		t.Fatalf("map project order or disjoint days filter failed: %+v", daysSrc.Projects)
	}
	if len(daysSrc.Projects[0].Tasks) != 1 || daysSrc.Projects[0].Tasks[0].Title != titleC ||
		len(daysSrc.Projects[1].Tasks) != 1 || daysSrc.Projects[1].Tasks[0].Title != titleA {
		t.Fatalf("disjoint days included wrong tasks: %+v", daysSrc.Projects)
	}

	// Full range covering all 3 days.
	fullQuery := TaskSummaryQuery{
		ContourID: profile.ID,
		Mode:      SummaryPeriodRange,
		Windows:   []TimeWindow{{From: day1.Add(-time.Hour), Until: day3.Add(24 * time.Hour)}},
	}
	fullSrc, err := s.TaskSummarySource(t.Context(), fullQuery)
	if err != nil {
		t.Fatal(err)
	}
	if fullSrc.Stats.TotalEvents != 3 || fullSrc.Stats.UnvoicedEvents != 3 || fullSrc.Stats.UnvoicedTasks != 3 || fullSrc.Stats.AlreadyVoicedTasks != 0 {
		t.Fatalf("unexpected initial stats: %+v", fullSrc.Stats)
	}

	var refA, refB SummaryTaskRef
	for _, ref := range fullSrc.TaskRefs {
		if ref.ProjectID == projAlpha.ID && ref.Number == taskA.Number {
			refA = ref
		}
		if ref.ProjectID == projBeta.ID && ref.Number == taskB.Number {
			refB = ref
		}
	}
	atA, atB := refA.ThroughEventAt, refB.ThroughEventAt
	saved, err := s.SaveTaskSummary(t.Context(), profile.ID, fullSrc, "agy", "gemini-4-neon", "medium", "beta\n- Stock check\nalpha\n- Gateway", []TaskSummaryItemInput{
		{
			ProjectID: projBeta.ID, Project: "beta", Status: SummaryStatusInProgress, Text: "Stock counts are being reconciled under SER-20.",
			Tasks: []TaskSummaryItemTask{{ProjectID: projBeta.ID, Number: taskB.Number, ThroughEventID: refB.ThroughEventID, ThroughEventAt: &atB}},
		},
		{
			ProjectID: projAlpha.ID, Project: "alpha", Status: SummaryStatusNew, Text: "Started planning the payment gateway migration for LMS-10.",
			Tasks: []TaskSummaryItemTask{{ProjectID: projAlpha.ID, Number: taskA.Number, ThroughEventID: refA.ThroughEventID, ThroughEventAt: &atA}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(saved.Items) != 2 || saved.Agent != "agy" || saved.Model != "gemini-4-neon" || saved.Effort != "medium" {
		t.Fatalf("saved summary metadata: %+v", saved)
	}
	if len(saved.Items[0].Tasks) != 1 || saved.Items[0].Tasks[0].Title != titleB || !slices.Equal(saved.Items[0].Tasks[0].ExternalRefs, []string{"SER-20"}) {
		t.Fatalf("saved item task enrichment failed: %+v", saved.Items[0].Tasks)
	}
	if saved.Items[0].ProjectPath != projBeta.Path || saved.Items[1].ProjectPath != projAlpha.Path {
		t.Fatalf("summary item projectPath = %q / %q, want %q / %q", saved.Items[0].ProjectPath, saved.Items[1].ProjectPath, projBeta.Path, projAlpha.Path)
	}

	// Mark item 1 (taskA) as voiced.
	updatedItem, lastVoiced, err := s.SetTaskSummaryItemVoiced(t.Context(), saved.Items[1].ID, true)
	if err != nil || updatedItem.VoicedAt == nil || lastVoiced == nil {
		t.Fatalf("mark item voiced failed: item=%+v last=%v err=%v", updatedItem, lastVoiced, err)
	}

	// Reloading the period keeps the voiced summary visible across reloads without losing checkmarks.
	afterVoiceSrc, err := s.TaskSummarySource(t.Context(), fullQuery)
	if err != nil {
		t.Fatal(err)
	}
	if afterVoiceSrc.Stats.AlreadyVoicedTasks != 1 || afterVoiceSrc.Stats.UnvoicedTasks != 2 {
		t.Fatalf("voiced task was not filtered from next summary source: %+v", afterVoiceSrc.Stats)
	}
	for _, proj := range afterVoiceSrc.Projects {
		if proj.Project == "alpha" {
			t.Fatalf("untouched voiced task leaked back into next summary input: %+v", proj)
		}
	}
	reloaded, stale, err := s.LatestTaskSummary(t.Context(), profile.ID, afterVoiceSrc.Period, afterVoiceSrc.Fingerprint, afterVoiceSrc.MaxEventID)
	if err != nil || reloaded == nil || stale || reloaded.ID != saved.ID || reloaded.Items[1].VoicedAt == nil || reloaded.Items[0].VoicedAt != nil {
		t.Fatalf("reloaded voiced summary lost state: summary=%+v stale=%v err=%v", reloaded, stale, err)
	}

	// Now add a NEW event to voiced taskA appending a second section: only the new delta must appear, with PriorReported=true.
	doneStatus := "done"
	newNote := "Cutover finished and verified in staging."
	if _, err := s.WriteTask(t.Context(), projAlpha.ID, taskA.Number, author, taskreg.Edit{Status: &doneStatus, Markdown: &newNote}); err != nil {
		t.Fatal(err)
	}
	// Backdate the new event inside fullQuery window AND after lastVoiced.
	afterStandup := lastVoiced.Add(time.Minute)
	if _, err := pool.Exec(t.Context(), `UPDATE task_events SET at=$1 WHERE project_id=$2 AND task_number=$3 AND kind='closed'`, afterStandup, projAlpha.ID, taskA.Number); err != nil {
		t.Fatal(err)
	}
	fullWithNew := TaskSummaryQuery{
		ContourID: profile.ID,
		Mode:      SummaryPeriodRange,
		Windows:   []TimeWindow{{From: day1.Add(-time.Hour), Until: afterStandup.Add(time.Hour)}},
	}
	deltaSrc, err := s.TaskSummarySource(t.Context(), fullWithNew)
	if err != nil {
		t.Fatal(err)
	}
	var foundAlpha *SummaryTaskInput
	for i := range deltaSrc.Projects {
		if deltaSrc.Projects[i].Project == "alpha" {
			foundAlpha = &deltaSrc.Projects[i].Tasks[0]
		}
	}
	if foundAlpha == nil || !foundAlpha.PriorReported || len(foundAlpha.Events) != 1 || foundAlpha.Events[0].To != "done" {
		t.Fatalf("new event on voiced task did not carry delta only: %+v", foundAlpha)
	}
	added, ok := summaryAddedText(t, foundAlpha.Events[0])
	if !ok || !strings.Contains(added, newNote) || strings.Contains(added, bodyA) {
		t.Fatalf("body diff on voiced task repeated old body: %q (ok=%v)", added, ok)
	}

	// "Since last stand-up" period picks up ONLY the event after lastVoiced.
	sinceSrc, err := s.TaskSummarySource(t.Context(), TaskSummaryQuery{
		ContourID: profile.ID,
		Mode:      SummaryPeriodSinceLast,
		Now:       afterStandup.Add(time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}
	if sinceSrc.Period.LastVoicedAt == nil || !sinceSrc.Period.From.Equal(*lastVoiced) {
		t.Fatalf("since_last did not anchor at lastVoicedAt: %+v", sinceSrc.Period)
	}
	if sinceSrc.Stats.UnvoicedEvents != 1 || len(sinceSrc.Projects) != 1 || sinceSrc.Projects[0].Project != "alpha" {
		t.Fatalf("since_last did not isolate post-standup activity: %+v", sinceSrc)
	}

	// Unmarking voiced restores taskA's original event.
	unmarked, _, err := s.SetTaskSummaryItemVoiced(t.Context(), saved.Items[1].ID, false)
	if err != nil || unmarked.VoicedAt != nil {
		t.Fatalf("unmark failed: %+v %v", unmarked, err)
	}
	restoredSrc, err := s.TaskSummarySource(t.Context(), fullWithNew)
	if err != nil {
		t.Fatal(err)
	}
	if restoredSrc.Stats.AlreadyVoicedTasks != 0 || restoredSrc.Stats.UnvoicedEvents != 4 {
		t.Fatalf("unmarking voiced did not restore events: %+v", restoredSrc.Stats)
	}

	// Mark all voiced on saved summary marks every item.
	allItems, allLast, err := s.MarkTaskSummaryAllVoiced(t.Context(), saved.ID, true)
	if err != nil || allLast == nil || len(allItems) != 2 || allItems[0].VoicedAt == nil || allItems[1].VoicedAt == nil {
		t.Fatalf("mark all voiced failed: items=%+v last=%v err=%v", allItems, allLast, err)
	}
	afterAllSrc, err := s.TaskSummarySource(t.Context(), fullQuery)
	if err != nil {
		t.Fatal(err)
	}
	if afterAllSrc.Stats.AlreadyVoicedTasks != 2 || afterAllSrc.Stats.UnvoicedTasks != 1 {
		t.Fatalf("mark all voiced did not exclude both tasks: %+v", afterAllSrc.Stats)
	}
}
