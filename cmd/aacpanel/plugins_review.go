package main

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"aacpanel/internal/plugin"
	"aacpanel/internal/store"
)

func defaultAgentPolicy(kind string, changes, danger bool) string {
	switch kind {
	case "view", "chip", "poll":
		return pluginPolicyAllow
	default:
		if danger {
			return pluginPolicyOff
		}
		if changes {
			return pluginPolicyAsk
		}
		return pluginPolicyAllow
	}
}

func manifestActionDefaultPolicy(a plugin.ActionSpec) string {
	return defaultAgentPolicy("action", a.Changes, a.Danger)
}

func allManifestTools(m *plugin.Manifest) []PluginReviewAgentTool {
	tools := []PluginReviewAgentTool{}
	if m.Chip != nil {
		tools = append(tools, PluginReviewAgentTool{
			Tool:          m.Chip.Tool,
			Kind:          "chip",
			Title:         "Contour chip",
			DefaultPolicy: pluginPolicyAllow,
		})
	}
	for _, v := range m.Views {
		title := v.Title
		if title == "" {
			title = v.ID
		}
		tools = append(tools, PluginReviewAgentTool{
			Tool:          v.Tool,
			Kind:          "view",
			Title:         title,
			DefaultPolicy: pluginPolicyAllow,
		})
	}
	if m.Poll != nil {
		tools = append(tools, PluginReviewAgentTool{
			Tool:          m.PollTool(),
			Kind:          "poll",
			Title:         "Event polling",
			DefaultPolicy: pluginPolicyAllow,
		})
	}
	for _, a := range m.Actions {
		tools = append(tools, PluginReviewAgentTool{
			Tool:          a.Tool,
			Kind:          "action",
			Title:         a.Title,
			Changes:       a.Changes,
			Danger:        a.Danger,
			DefaultPolicy: manifestActionDefaultPolicy(a),
		})
	}
	return tools
}

func effectiveToolPolicy(m *plugin.Manifest, saved map[string]string) map[string]string {
	out := map[string]string{}
	for _, t := range allManifestTools(m) {
		pol := t.DefaultPolicy
		if override, ok := saved[t.Tool]; ok && validPluginPolicy(override) {
			pol = override
		}
		out[t.Tool] = pol
	}
	return out
}

func effectivePushPrefs(m *plugin.Manifest, saved map[string]bool) map[string]bool {
	out := map[string]bool{}
	for _, e := range m.Events {
		on := e.Push
		if override, ok := saved[e.ID]; ok {
			on = override
		}
		out[e.ID] = on
	}
	return out
}

func validPluginPolicy(p string) bool {
	return p == pluginPolicyAllow || p == pluginPolicyAsk || p == pluginPolicyOff
}

func buildPluginReview(ver store.PluginVersion, curManifest *plugin.Manifest, approved *store.PluginVersion, approvedManifest *plugin.Manifest) PluginReview {
	views := curManifest.Views
	if views == nil {
		views = []plugin.ViewSpec{}
	}
	pages := curManifest.Pages
	if pages == nil {
		pages = []plugin.PageSpec{}
	}
	events := curManifest.Events
	if events == nil {
		events = []plugin.EventSpec{}
	}
	network := curManifest.Network
	if network == nil {
		network = []string{}
	}
	secrets := curManifest.Secrets
	if secrets == nil {
		secrets = []plugin.SecretSpec{}
	}
	actions := make([]PluginReviewAction, 0, len(curManifest.Actions))
	for _, a := range curManifest.Actions {
		actions = append(actions, PluginReviewAction{
			Tool:               a.Tool,
			Title:              a.Title,
			Changes:            a.Changes,
			Danger:             a.Danger,
			DefaultAgentPolicy: manifestActionDefaultPolicy(a),
		})
	}
	agentTools := allManifestTools(curManifest)

	review := PluginReview{
		Views:               views,
		Pages:               pages,
		Actions:             actions,
		Events:              events,
		Network:             network,
		NetworkFromSettings: curManifest.NetworkSettingFields(),
		Secrets:             secrets,
		AgentTools:          agentTools,
	}
	if approved != nil && approvedManifest != nil && approved.ID != ver.ID {
		summary := versionSummary(*approved)
		review.IsUpdate = true
		review.ApprovedVersion = &summary
		diff := diffPluginManifests(*approved, approvedManifest, ver, curManifest)
		review.Diff = &diff
	}
	return review
}

func emptyDiffBucket() PluginDiffBucket {
	return PluginDiffBucket{
		Added:   []PluginDiffItem{},
		Removed: []PluginDiffItem{},
		Changed: []PluginDiffItem{},
	}
}

func diffByKey[T any](oldItems, newItems []T, keyFn func(T) string, summaryFn func(T) string) PluginDiffBucket {
	b := emptyDiffBucket()
	oldMap := make(map[string]T, len(oldItems))
	newMap := make(map[string]T, len(newItems))
	for _, it := range oldItems {
		oldMap[keyFn(it)] = it
	}
	for _, it := range newItems {
		newMap[keyFn(it)] = it
	}
	var keys []string
	for k := range oldMap {
		keys = append(keys, k)
	}
	for k := range newMap {
		if _, exists := oldMap[k]; !exists {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	for _, k := range keys {
		oldItem, inOld := oldMap[k]
		newItem, inNew := newMap[k]
		switch {
		case !inOld && inNew:
			b.Added = append(b.Added, PluginDiffItem{Key: k, Summary: summaryFn(newItem), After: newItem})
		case inOld && !inNew:
			b.Removed = append(b.Removed, PluginDiffItem{Key: k, Summary: summaryFn(oldItem), Before: oldItem})
		default:
			if !reflect.DeepEqual(oldItem, newItem) {
				b.Changed = append(b.Changed, PluginDiffItem{
					Key:     k,
					Summary: summaryFn(newItem),
					Before:  oldItem,
					After:   newItem,
				})
			}
		}
	}
	return b
}

func diffStringSet(oldList, newList []string) PluginListDiff {
	out := PluginListDiff{Added: []string{}, Removed: []string{}}
	oldSet := map[string]bool{}
	newSet := map[string]bool{}
	for _, s := range oldList {
		oldSet[s] = true
	}
	for _, s := range newList {
		newSet[s] = true
	}
	for s := range newSet {
		if !oldSet[s] {
			out.Added = append(out.Added, s)
		}
	}
	for s := range oldSet {
		if !newSet[s] {
			out.Removed = append(out.Removed, s)
		}
	}
	slices.Sort(out.Added)
	slices.Sort(out.Removed)
	return out
}

func diffPluginManifests(oldVer store.PluginVersion, oldM *plugin.Manifest, newVer store.PluginVersion, newM *plugin.Manifest) PluginManifestDiff {
	views := diffByKey(oldM.Views, newM.Views, func(v plugin.ViewSpec) string { return v.ID }, func(v plugin.ViewSpec) string {
		if v.Title != "" {
			return v.Title
		}
		return v.ID
	})
	pages := diffByKey(oldM.Pages, newM.Pages, func(p plugin.PageSpec) string { return p.ID }, func(p plugin.PageSpec) string { return p.Title })
	actions := diffByKey(oldM.Actions, newM.Actions, func(a plugin.ActionSpec) string { return a.Tool }, func(a plugin.ActionSpec) string {
		var flags []string
		if a.Changes {
			flags = append(flags, "changes")
		}
		if a.Danger {
			flags = append(flags, "danger")
		}
		if len(flags) == 0 {
			return a.Title
		}
		return fmt.Sprintf("%s (%s)", a.Title, strings.Join(flags, ", "))
	})
	events := diffByKey(oldM.Events, newM.Events, func(e plugin.EventSpec) string { return e.ID }, func(e plugin.EventSpec) string { return e.Title })
	secrets := diffByKey(oldM.Secrets, newM.Secrets, func(s plugin.SecretSpec) string { return s.ID }, func(s plugin.SecretSpec) string { return s.Title })
	agentTools := diffByKey(allManifestTools(oldM), allManifestTools(newM), func(t PluginReviewAgentTool) string { return t.Tool }, func(t PluginReviewAgentTool) string {
		return fmt.Sprintf("%s (%s, default %s)", t.Title, t.Kind, t.DefaultPolicy)
	})
	network := diffStringSet(oldM.Network, newM.Network)

	oldSetRaw, _ := json.Marshal(oldM.Settings)
	newSetRaw, _ := json.Marshal(newM.Settings)
	settingsChanged := string(oldSetRaw) != string(newSetRaw)
	serverChanged := !slices.Equal(oldM.Server.Command, newM.Server.Command)

	hasManifestDiff := !bucketEmpty(views) || !bucketEmpty(pages) || !bucketEmpty(actions) ||
		!bucketEmpty(events) || !bucketEmpty(secrets) || !bucketEmpty(agentTools) ||
		len(network.Added) > 0 || len(network.Removed) > 0 ||
		settingsChanged || serverChanged || oldVer.APIVersion != newVer.APIVersion

	return PluginManifestDiff{
		VersionFrom:          oldVer.Version,
		VersionTo:            newVer.Version,
		HashFrom:             oldVer.Hash,
		HashTo:               newVer.Hash,
		APIVersionFrom:       oldVer.APIVersion,
		APIVersionTo:         newVer.APIVersion,
		Views:                views,
		Pages:                pages,
		Actions:              actions,
		Events:               events,
		Secrets:              secrets,
		AgentTools:           agentTools,
		Network:              network,
		SettingsChanged:      settingsChanged,
		ServerCommandChanged: serverChanged,
		CodeChangedOnly:      !hasManifestDiff && oldVer.Hash != newVer.Hash,
	}
}

func bucketEmpty(b PluginDiffBucket) bool {
	return len(b.Added) == 0 && len(b.Removed) == 0 && len(b.Changed) == 0
}
