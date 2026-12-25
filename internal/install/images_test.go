package install

import (
	"slices"
	"strings"
	"testing"
)

func TestAnUpdateDropsOnlyOwnedPullsAfterMovingTheStack(t *testing.T) {
	for _, tc := range []struct {
		name, after, tags, used, refused string
		owned, removed                   bool
	}{
		{name: "owned", owned: true, after: "sha256:new", tags: "0", removed: true},
		{name: "preexisting", after: "sha256:new", tags: "0"},
		{name: "unchanged", owned: true, after: "sha256:old", tags: "0"},
		{name: "another-tag", owned: true, after: "sha256:new", tags: "1"},
		{name: "stopped-container", owned: true, after: "sha256:new", tags: "0", used: "stopped-id\n"},
		{name: "container-query-fails", owned: true, after: "sha256:new", tags: "0", used: "error"},
		{name: "remove-fails", owned: true, after: "sha256:new", tags: "0", refused: "daemon unavailable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := newRig(t)
			g.stackUp()
			const ref = "postgres:18-alpine"
			if tc.owned {
				if err := g.r.Manifest.Append(Entry{Step: "compose", Kind: string(Image), Target: ref, Meta: "pulled"}); err != nil {
					t.Fatal(err)
				}
			}
			g.says([]string{"docker", "compose", "config", "--images", "socket-proxy", "aacpanel-db"}, ref+"\n")
			image := []string{"docker", "image", "inspect", "--format", "{{.Id}}", ref}
			g.says(image, "sha256:old\n")
			g.says([]string{"docker", "compose", "pull", "socket-proxy", "aacpanel-db"}, "")
			g.m.Effects[Command("docker", "compose", "pull", "socket-proxy", "aacpanel-db")] = func(Cmd) error {
				g.says(image, tc.after+"\n")
				return nil
			}
			g.says([]string{"docker", "image", "inspect", "--format", "{{len .RepoTags}}", "sha256:old"}, tc.tags+"\n")
			containers := []string{"docker", "ps", "-aq", "--filter", "ancestor=sha256:old"}
			if tc.used == "error" {
				g.fails(containers, "daemon unavailable")
			} else {
				g.says(containers, tc.used)
			}
			remove := []string{"docker", "image", "rm", "--no-prune", "sha256:old"}
			if tc.refused != "" {
				g.fails(remove, tc.refused)
			} else {
				g.says(remove, "Deleted: sha256:old\n")
			}
			if err := Perform(g.r, []*Step{g.in.updateStep(), g.step("compose")}); err != nil {
				t.Fatalf("cleanup must not fail the update: %v", err)
			}
			at := slices.Index(g.m.Ran, Command(remove[0], remove[1:]...))
			wantAttempt := tc.removed || tc.refused != ""
			if (at >= 0) != wantAttempt {
				t.Errorf("removal attempted = %v, want %v: %q", at >= 0, wantAttempt, g.m.Ran)
			}
			if at >= 0 && at <= slices.Index(g.m.Ran, "docker compose up -d") {
				t.Errorf("the old pull is removed before compose moved the stack: %q", g.m.Ran)
			}
		})
	}
}

func TestUninstallRecoversOnlyIdentifiedUnusedPanelImages(t *testing.T) {
	for _, tc := range []struct {
		name, owner, tags, used, refused string
		removed, left, unknown           bool
	}{
		{name: "panel", owner: "aacpanel:aacpanel", tags: "0", removed: true},
		{name: "unlabelled", owner: ":", tags: "0", unknown: true},
		{name: "another-project", owner: "elsewhere:aacpanel", tags: "0"},
		{name: "another-service", owner: "aacpanel:database", tags: "0"},
		{name: "project-without-service", owner: "aacpanel:", tags: "0", unknown: true},
		{name: "service-without-project", owner: ":aacpanel", tags: "0", unknown: true},
		{name: "foreign-project-without-service", owner: "elsewhere:", tags: "0"},
		{name: "foreign-service-without-project", owner: ":database", tags: "0"},
		{name: "inspection-fails", owner: "error", tags: "0", unknown: true},
		{name: "tag-added", owner: "aacpanel:aacpanel", tags: "1"},
		{name: "running-container", owner: "aacpanel:aacpanel", tags: "0", used: "running-id\n", left: true},
		{name: "stopped-container", owner: "aacpanel:aacpanel", tags: "0", used: "stopped-id\n", left: true},
		{name: "remove-race", owner: "aacpanel:aacpanel", tags: "0", refused: "conflict: used by stopped container", left: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := newRig(t)
			rm := NewRemoval(g.m, g.in.f(), []Entry{{Step: "compose", Kind: string(Image), Target: "aacpanel-aacpanel", Meta: "local"}}, "")
			g.says([]string{"docker", "image", "rm", "aacpanel-aacpanel"}, "")
			g.says([]string{"docker", "image", "ls", "-a", "--quiet", "--no-trunc", "--filter", "dangling=true"}, "sha256:old\n")
			labels := []string{"docker", "image", "inspect", "--format", `{{index .Config.Labels "com.docker.compose.project"}}:{{index .Config.Labels "com.docker.compose.service"}}`, "sha256:old"}
			if tc.owner == "error" {
				g.fails(labels, "daemon unavailable")
			} else {
				g.says(labels, tc.owner+"\n")
			}
			g.says([]string{"docker", "image", "inspect", "--format", "{{len .RepoTags}}", "sha256:old"}, tc.tags+"\n")
			g.says([]string{"docker", "ps", "-aq", "--filter", "ancestor=sha256:old"}, tc.used)
			remove := []string{"docker", "image", "rm", "--no-prune", "sha256:old"}
			if tc.refused != "" {
				g.fails(remove, tc.refused)
			} else {
				g.says(remove, "Deleted: sha256:old\n")
			}
			if err := rm.docker(g.r); err != nil {
				t.Fatalf("leftover cleanup must not fail uninstall: %v", err)
			}
			tried := slices.Contains(g.m.Ran, Command(remove[0], remove[1:]...))
			if tried != (tc.removed || tc.refused != "") {
				t.Errorf("removal attempted = %v: %q", tried, g.m.Ran)
			}
			left := strings.Join(rm.Left(), "\n")
			if strings.Contains(left, "docker image rm --no-prune sha256:old") != tc.left {
				t.Errorf("the uninstall report has the wrong leftovers: %s", left)
			}
			if strings.Contains(left, "dangling images left: 1;") != tc.unknown ||
				strings.Contains(left, "docker image ls --filter dangling=true") != tc.unknown {
				t.Errorf("the uninstall report has the wrong unknown image summary: %s", left)
			}
		})
	}
}

func TestUninstallSummarizesUnidentifiedImages(t *testing.T) {
	g := newRig(t)
	rm := NewRemoval(g.m, g.in.f(), []Entry{{Step: "compose", Kind: string(Image), Target: "aacpanel-aacpanel", Meta: "local"}}, "")
	g.says([]string{"docker", "image", "ls", "-a", "--quiet", "--no-trunc", "--filter", "dangling=true"},
		"sha256:unlabelled\nsha256:unreadable\nsha256:foreign\n")
	labels := `{{index .Config.Labels "com.docker.compose.project"}}:{{index .Config.Labels "com.docker.compose.service"}}`
	g.says([]string{"docker", "image", "inspect", "--format", labels, "sha256:unlabelled"}, ":\n")
	g.fails([]string{"docker", "image", "inspect", "--format", labels, "sha256:unreadable"}, "daemon unavailable")
	g.says([]string{"docker", "image", "inspect", "--format", labels, "sha256:foreign"}, "elsewhere:aacpanel\n")
	var notes []string
	g.r.Sink = func(e Event) {
		if e.Type == Said {
			notes = append(notes, e.Text)
		}
	}
	rm.oldImages(g.r)
	want := []string{"dangling images left: 2; the panel cannot tell who owns them: docker image ls --filter dangling=true"}
	if !slices.Equal(rm.imagesLeft, want) || !slices.Equal(notes, want) {
		t.Errorf("leftovers %q and notes %q, want %q", rm.imagesLeft, notes, want)
	}
	for _, command := range g.m.Ran {
		if strings.HasPrefix(command, "docker image rm ") {
			t.Errorf("an unidentified or foreign image was offered for removal: %s", command)
		}
	}
}
