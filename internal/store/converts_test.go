package store

import (
	"testing"
	"time"

	"aacpanel/internal/schema"
)

func TestConvertTargetPersistenceConflictsAndPruningPG(t *testing.T) {
	s := restartStore(t)
	pool, err := s.Pool()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(t.Context(), "DELETE FROM session_converts"); err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC().Truncate(time.Microsecond)
	const conv = "11111111-1111-4111-8111-111111111111"

	if err := s.BeginConvert(t.Context(), conv, "shop", schema.AgentCodex, false, now); err != nil {
		t.Fatalf("BeginConvert: %v", err)
	}
	targets, err := s.ConvertTargets(t.Context())
	if err != nil || len(targets) != 1 || targets[conv].TargetAgent != schema.AgentCodex || targets[conv].Anyway {
		t.Fatalf("ConvertTargets: %+v %v", targets, err)
	}
	cycles, err := s.RestartCycles(t.Context())
	if err != nil || len(cycles) != 1 || !cycles[0].Manual || cycles[0].Finish != PrepareRestart || cycles[0].Done {
		t.Fatalf("RestartCycles: %+v %v", cycles, err)
	}

	// Same target is idempotent and can upgrade anyway.
	if err := s.BeginConvert(t.Context(), conv, "shop", schema.AgentCodex, true, now.Add(time.Second)); err != nil {
		t.Fatalf("idempotent BeginConvert: %v", err)
	}
	targets, err = s.ConvertTargets(t.Context())
	if err != nil || !targets[conv].Anyway {
		t.Fatalf("expected anyway upgrade: %+v %v", targets, err)
	}

	// A different target while the cycle is active is refused.
	if err := s.BeginConvert(t.Context(), conv, "shop", schema.AgentAgy, false, now.Add(2*time.Second)); err == nil {
		t.Fatal("BeginConvert silently replaced active conversion target")
	}

	// A conversation already preparing for close cannot start a conversion.
	const other = "22222222-2222-4222-8222-222222222222"
	if err := s.BeginPreparation(t.Context(), other, "billing", PrepareClose, now); err != nil {
		t.Fatal(err)
	}
	if err := s.BeginConvert(t.Context(), other, "billing", schema.AgentClaude, false, now); err == nil {
		t.Fatal("BeginConvert silently replaced an active close preparation")
	}

	// ClearConvert removes the entry.
	if err := s.ClearConvert(t.Context(), conv); err != nil {
		t.Fatal(err)
	}
	if targets, err = s.ConvertTargets(t.Context()); err != nil || len(targets) != 0 {
		t.Fatalf("ClearConvert left %+v %v", targets, err)
	}

	// PruneConverts keeps live conversations and drops old non-live rows.
	const stale = "33333333-3333-4333-8333-333333333333"
	const alive = "44444444-4444-4444-8444-444444444444"
	if err := s.BeginConvert(t.Context(), stale, "old", schema.AgentAgy, false, now.Add(-2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := s.BeginConvert(t.Context(), alive, "live", schema.AgentClaude, false, now.Add(-2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := s.PruneConverts(t.Context(), []string{alive}, now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	targets, err = s.ConvertTargets(t.Context())
	if err != nil || len(targets) != 1 || targets[alive].TargetAgent != schema.AgentClaude {
		t.Fatalf("PruneConverts left %+v %v", targets, err)
	}
}
