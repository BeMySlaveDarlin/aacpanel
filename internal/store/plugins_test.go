package store

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestPluginsLifecyclePG(t *testing.T) {
	ctx := context.Background()
	s := sharedStore(t)
	pool, err := s.Pool()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM plugins WHERE id = 'sample'; DELETE FROM profiles WHERE name IN ('acme', 'Acme!')`)
	})

	strp := func(v string) *string { return &v }
	acme, err := s.CreateProfile(ctx, ProfileEdit{Name: strp("acme"), ConfigDir: strp("/home/u/.claude-acme")})
	if err != nil {
		t.Fatal(err)
	}
	other, err := s.CreateProfile(ctx, ProfileEdit{Name: strp("Acme!"), ConfigDir: strp("/home/u/.claude-other")})
	if err != nil {
		t.Fatal(err)
	}

	hash1 := strings.Repeat("a", 64)
	hash2 := strings.Repeat("b", 64)
	manifest1 := json.RawMessage(`{"apiVersion":1,"id":"sample","name":"Sample","version":"0.1.0","server":{"command":["bin/server"]}}`)
	manifest2 := json.RawMessage(`{"apiVersion":1,"id":"sample","name":"Sample Plus","version":"0.2.0","server":{"command":["bin/server"]}}`)
	icons := json.RawMessage(`{"":"<svg/>"}`)

	v1, err := s.InstallPluginVersion(ctx, PluginInstallParams{
		PluginID: "sample", Name: "Sample", SourcePath: "/srv/plugins/sample",
		Hash: hash1, Version: "0.1.0", APIVersion: 1, Manifest: manifest1, Icons: icons,
	})
	if err != nil {
		t.Fatal(err)
	}
	if v1.Status != PluginVersionPending {
		t.Fatalf("status = %q, want pending", v1.Status)
	}

	// Creating an instance before approval must fail.
	if _, err := s.CreatePluginInstance(ctx, "sample", acme.ID, nil, true); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected conflict creating instance without approved version, got %v", err)
	}

	approved1, updated, err := s.ApprovePluginVersion(ctx, v1.ID, "owner")
	if err != nil {
		t.Fatal(err)
	}
	if approved1.Status != PluginVersionApproved || approved1.DecidedBy != "owner" || approved1.DecidedAt == nil {
		t.Fatalf("unexpected approved version: %+v", approved1)
	}
	if len(updated) != 0 {
		t.Fatalf("expected no updated instances, got %v", updated)
	}

	// Re-installing the already approved hash returns conflict.
	if _, err := s.InstallPluginVersion(ctx, PluginInstallParams{
		PluginID: "sample", Name: "Sample", SourcePath: "/srv/plugins/sample",
		Hash: hash1, Version: "0.1.0", APIVersion: 1, Manifest: manifest1, Icons: icons,
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected conflict on already approved hash, got %v", err)
	}

	inst1, err := s.CreatePluginInstance(ctx, "sample", acme.ID, json.RawMessage(`{"limit":5}`), true)
	if err != nil {
		t.Fatal(err)
	}
	if inst1.ID != "sample_acme" || inst1.VersionID != v1.ID || inst1.ContourName != "acme" {
		t.Fatalf("unexpected inst1: %+v", inst1)
	}

	// Colliding slug disambiguates with profile id.
	inst2, err := s.CreatePluginInstance(ctx, "sample", other.ID, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	if inst2.ID == inst1.ID || !strings.HasPrefix(inst2.ID, "sample_acme_") {
		t.Fatalf("expected disambiguated instance id, got %q", inst2.ID)
	}

	// Duplicate plugin on the same contour is rejected.
	if _, err := s.CreatePluginInstance(ctx, "sample", acme.ID, nil, true); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected conflict on duplicate instance, got %v", err)
	}

	// Pending update leaves the running version untouched; reject also leaves it untouched.
	v2, err := s.InstallPluginVersion(ctx, PluginInstallParams{
		PluginID: "sample", Name: "Sample Plus", SourcePath: "/srv/plugins/sample",
		Hash: hash2, Version: "0.2.0", APIVersion: 1, Manifest: manifest2, Icons: icons,
	})
	if err != nil {
		t.Fatal(err)
	}
	cur, err := s.PluginInstanceByID(ctx, inst1.ID)
	if err != nil || cur.VersionID != v1.ID {
		t.Fatalf("pending update changed running instance: %+v, err=%v", cur, err)
	}
	rej, err := s.RejectPluginVersion(ctx, v2.ID, "owner")
	if err != nil || rej.Status != PluginVersionRejected {
		t.Fatalf("reject failed: %+v, err=%v", rej, err)
	}

	// Re-installing the rejected hash puts it back to pending.
	v2Again, err := s.InstallPluginVersion(ctx, PluginInstallParams{
		PluginID: "sample", Name: "Sample Plus", SourcePath: "/srv/plugins/sample",
		Hash: hash2, Version: "0.2.0", APIVersion: 1, Manifest: manifest2, Icons: icons,
	})
	if err != nil || v2Again.ID != v2.ID || v2Again.Status != PluginVersionPending {
		t.Fatalf("re-install rejected hash failed: %+v, err=%v", v2Again, err)
	}

	// Approving v2 moves both instances to v2 and updates plugin name.
	_, updated, err = s.ApprovePluginVersion(ctx, v2.ID, "owner")
	if err != nil {
		t.Fatal(err)
	}
	if len(updated) != 2 {
		t.Fatalf("expected 2 updated instances, got %v", updated)
	}
	pl, err := s.PluginByID(ctx, "sample")
	if err != nil || pl.Name != "Sample Plus" || pl.ApprovedVersionID == nil || *pl.ApprovedVersionID != v2.ID {
		t.Fatalf("plugin row not updated: %+v, err=%v", pl, err)
	}

	// Patch instance fields selectively.
	exposeFalse := false
	patched, err := s.UpdatePluginInstance(ctx, inst1.ID, PluginInstancePatch{
		ExposeToAgents: &exposeFalse,
		ToolPolicy:     json.RawMessage(`{"ack_item":"ask"}`),
		PushPrefs:      json.RawMessage(`{"ev":false}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	var gotSettings map[string]int
	if err := json.Unmarshal(patched.Settings, &gotSettings); err != nil {
		t.Fatal(err)
	}
	if patched.ExposeToAgents || gotSettings["limit"] != 5 {
		t.Fatalf("selective patch clobbered fields: expose=%v settings=%s", patched.ExposeToAgents, patched.Settings)
	}

	// Deleting plugin with live instances must fail.
	if err := s.DeletePlugin(ctx, "sample"); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected conflict deleting plugin with instances, got %v", err)
	}

	// Deleting profile cascades its instance.
	if err := s.DeleteProfile(ctx, other.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PluginInstanceByID(ctx, inst2.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected cascaded instance delete, got %v", err)
	}

	if err := s.DeletePluginInstance(ctx, inst1.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.DeletePlugin(ctx, "sample"); err != nil {
		t.Fatal(err)
	}
}
