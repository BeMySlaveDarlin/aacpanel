package install

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// dropReplaced takes an owned image by id after compose has moved off it.
// A tag or any container makes it shared; no force and no parent pruning
// keep cleanup confined to an unused image instead of its neighbours.
func dropReplaced(r *Run, docker func(...string) []string, id string) string {
	tags, err := r.Exec(Cmd{Argv: docker("image", "inspect", "--format", "{{len .RepoTags}}", id), Limit: time.Minute})
	if err != nil || strings.TrimSpace(tags) != "0" {
		return ""
	}
	used, err := r.Exec(Cmd{Argv: docker("ps", "-aq", "--filter", "ancestor="+id), Limit: time.Minute})
	why := "a container uses it"
	if err != nil {
		why = "its containers could not be inspected"
	} else if strings.TrimSpace(used) == "" {
		_, err = r.Exec(Cmd{Argv: docker("image", "rm", "--no-prune", id), Limit: time.Minute})
		if err == nil || gone(err, "no such image") {
			return ""
		}
		why = "docker would not remove it"
	}
	left := "the image " + id + " is left, " + why + ": docker image rm --no-prune " + id
	r.Say(Note, left)
	return left
}

// oldImages recovers only builds whose Compose labels name this service.
// An unlabelled image has no ownership trail: one inspection-only summary
// avoids flooding the report or offering to remove somebody else's images.
// Labels naming another project or service rule an image out altogether.
func (rm *Removal) oldImages(r *Run) {
	if !slices.ContainsFunc(rm.of(Image), func(e Entry) bool { return metaHas(e.Meta, "local") }) {
		return
	}
	rm.imagesLeft = nil
	docker := func(args ...string) []string { return append([]string{"docker"}, args...) }
	ids, err := r.Exec(Cmd{Argv: docker("image", "ls", "-a", "--quiet", "--no-trunc", "--filter", "dangling=true"), Limit: time.Minute})
	if err != nil {
		left := "dangling images could not be listed: docker image ls -a --filter dangling=true"
		rm.imagesLeft = append(rm.imagesLeft, left)
		r.Say(Note, left)
		return
	}
	const labels = `{{index .Config.Labels "com.docker.compose.project"}}:{{index .Config.Labels "com.docker.compose.service"}}`
	unknown := 0
	for _, id := range slices.Compact(strings.Fields(ids)) {
		owner, err := r.Exec(Cmd{Argv: docker("image", "inspect", "--format", labels, id), Limit: time.Minute})
		if gone(err, "no such image") {
			continue
		}
		project, service, _ := strings.Cut(strings.TrimSpace(owner), ":")
		if err == nil && ((project != "" && project != Project) || (service != "" && service != "aacpanel")) {
			continue
		}
		if err != nil || project != Project || service != "aacpanel" {
			unknown++
			continue
		}
		if left := dropReplaced(r, docker, id); left != "" {
			rm.imagesLeft = append(rm.imagesLeft, left)
		}
	}
	if unknown > 0 {
		left := fmt.Sprintf("dangling images left: %d; the panel cannot tell who owns them: docker image ls --filter dangling=true", unknown)
		rm.imagesLeft = append(rm.imagesLeft, left)
		r.Say(Note, left)
	}
}
