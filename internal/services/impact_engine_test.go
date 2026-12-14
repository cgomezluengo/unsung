package services_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/cgomezluengo/unsung/internal/adapters/memory"
	"github.com/cgomezluengo/unsung/internal/models"
	"github.com/cgomezluengo/unsung/internal/services"
	"github.com/google/uuid"
)

func TestImpactEngineExplicitLinksEvidenceInvariantStabilityAndAttribution(t *testing.T) {
	store := memory.NewStore()
	engine := services.NewImpactEngine(store)
	ctx := context.Background()
	sys := models.SystemActor()
	now := time.Date(2026, 6, 10, 0, 0, 0, 0, time.UTC)

	anaID := uuid.MustParse("11111111-1111-1111-1111-111111111101")
	betoID := uuid.MustParse("11111111-1111-1111-1111-111111111102")
	carlaID := uuid.MustParse("11111111-1111-1111-1111-111111111103")
	priyaID := uuid.MustParse("11111111-1111-1111-1111-111111111104")
	tomasID := uuid.MustParse("11111111-1111-1111-1111-111111111107")
	noticeAt := time.Date(2026, 1, 10, 9, 0, 0, 0, time.UTC)

	for _, p := range []models.Person{
		{ID: anaID, DisplayName: "Ana Morales", Role: models.RoleEmployee, TeamID: "core-platform", Status: models.PersonActive, NoticeDeliveredAt: &noticeAt, NoticeClause: models.VerbatimNoticeClause},
		{ID: betoID, DisplayName: "Beto Silva", Role: models.RoleEmployee, TeamID: "core-platform", Status: models.PersonActive, NoticeDeliveredAt: &noticeAt, NoticeClause: models.VerbatimNoticeClause},
		{ID: carlaID, DisplayName: "Carla Vega", Role: models.RoleEmployee, TeamID: "core-platform", Status: models.PersonActive, NoticeDeliveredAt: &noticeAt, NoticeClause: models.VerbatimNoticeClause},
		{ID: priyaID, DisplayName: "Priya Mehta", Role: models.RoleManager, TeamID: "core-platform", Status: models.PersonActive, NoticeDeliveredAt: &noticeAt, NoticeClause: models.VerbatimNoticeClause},
		{ID: tomasID, DisplayName: "Tomas QA", Role: models.RoleEmployee, TeamID: "growth-eng", Status: models.PersonActive, NoticeDeliveredAt: &noticeAt, NoticeClause: models.VerbatimNoticeClause},
	} {
		if err := store.UpsertPerson(ctx, sys, p); err != nil {
			t.Fatalf("upsert person: %v", err)
		}
	}

	sigs := []models.Signal{
		// Ana: EXP-200 linked work + CORE-901 outcome_pending work
		{
			ID: uuid.New(), PersonID: &anaID, TeamID: "core-platform", Source: models.SourceGitHub,
			SignalType: models.SignalPRAuthored, ExternalID: "pr-812", SourceRef: "https://github.com/acme/pull/812",
			Summary: "PR #812: Stream CSV exports", FeatureKey: "EXP-200",
			Metadata: map[string]any{"role_label": "fixed"}, OccurredAt: now.Add(-72 * time.Hour), RetentionUntil: now.Add(365 * 24 * time.Hour),
		},
		{
			ID: uuid.New(), PersonID: &anaID, TeamID: "core-platform", Source: models.SourceGitHub,
			SignalType: models.SignalPRAuthored, ExternalID: "pr-830", SourceRef: "https://github.com/acme/pull/830",
			Summary: "PR #830: Refactor connection pooling", FeatureKey: "CORE-901",
			Metadata: map[string]any{"role_label": "fixed"}, OccurredAt: now.Add(-48 * time.Hour), RetentionUntil: now.Add(365 * 24 * time.Hour),
		},
		// Carla: substantive review on EXP-200
		{
			ID: uuid.New(), PersonID: &carlaID, TeamID: "core-platform", Source: models.SourceGitHub,
			SignalType: models.SignalPRReviewed, ExternalID: "rev-812", SourceRef: "https://github.com/acme/pull/812#rev1",
			Summary: "Review on PR #812: caught context leak", FeatureKey: "EXP-200",
			Metadata: map[string]any{"substantive_review": true, "role_label": "reviewed"}, OccurredAt: now.Add(-70 * time.Hour), RetentionUntil: now.Add(365 * 24 * time.Hour),
		},
		// Priya: bare LGTM review (must NOT produce mentorship claim)
		{
			ID: uuid.New(), PersonID: &priyaID, TeamID: "core-platform", Source: models.SourceGitHub,
			SignalType: models.SignalPRReviewed, ExternalID: "rev-815", SourceRef: "https://github.com/acme/pull/815#rev2",
			Summary: "Review (APPROVED) on PR #815: LGTM", FeatureKey: "EXP-200",
			Metadata: map[string]any{"substantive_review": false, "role_label": "reviewed"}, OccurredAt: now.Add(-60 * time.Hour), RetentionUntil: now.Add(365 * 24 * time.Hour),
		},
		// Tomas: pre-release catch -> prevention credit
		{
			ID: uuid.New(), PersonID: &tomasID, TeamID: "growth-eng", Source: models.SourceGitHub,
			SignalType: models.SignalPreventionCatch, ExternalID: "rev-825", SourceRef: "https://github.com/acme/pull/825#rev3",
			Summary: "Pre-release catch on EXP-205: timezone offset bug", FeatureKey: "EXP-205",
			Metadata: map[string]any{"substantive_review": true, "catches_pre_release_bug": true, "role_label": "detected"}, OccurredAt: now.Add(-50 * time.Hour), RetentionUntil: now.Add(365 * 24 * time.Hour),
		},
		// Beto: EXP-210 with customer escape -> process signal, zero individual blame
		{
			ID: uuid.New(), PersonID: &betoID, TeamID: "core-platform", Source: models.SourceGitHub,
			SignalType: models.SignalPRAuthored, ExternalID: "pr-820", SourceRef: "https://github.com/acme/pull/820",
			Summary: "PR #820: Billing webhook retry handler", FeatureKey: "EXP-210",
			Metadata: map[string]any{"role_label": "fixed"}, OccurredAt: now.Add(-40 * time.Hour), RetentionUntil: now.Add(365 * 24 * time.Hour),
		},
		// Customer signals (PersonID: nil)
		{
			ID: uuid.New(), PersonID: nil, Source: models.SourceCustomer,
			SignalType: models.SignalCustomerFeedback, ExternalID: "cust-501", SourceRef: "https://support.acme.example/tickets/501",
			Summary: "Exports used to time out; now they're instant — huge for us.", FeatureKey: "EXP-200",
			OccurredAt: now.Add(-24 * time.Hour), RetentionUntil: now.Add(365 * 24 * time.Hour),
		},
		{
			ID: uuid.New(), PersonID: nil, Source: models.SourceCustomer,
			SignalType: models.SignalCustomerBug, ExternalID: "cust-502", SourceRef: "https://support.acme.example/tickets/502",
			Summary: "Customer hit duplicate billing webhook retry on timeout.", FeatureKey: "EXP-210",
			Metadata: map[string]any{"known_internally_at": "2026-06-02T09:00:00Z"}, OccurredAt: now.Add(-12 * time.Hour), RetentionUntil: now.Add(365 * 24 * time.Hour),
		},
	}
	for _, s := range sigs {
		if err := store.SaveSignal(ctx, sys, s); err != nil {
			t.Fatalf("save signal %s: %v", s.ExternalID, err)
		}
	}

	// 1. Ana's readout: linked EXP-200 claim + explicit outcome_pending CORE-901 claim, 5x stability
	var firstJSON []byte
	for run := 0; run < 5; run++ {
		ro, err := engine.GenerateReadout(ctx, sys, anaID, now.Add(-10*24*time.Hour), now)
		if err != nil {
			t.Fatalf("GenerateReadout run %d: %v", run, err)
		}
		if len(ro.Claims) < 2 {
			t.Fatalf("expected >=2 claims for Ana (shipping EXP-200 + outcome_pending CORE-901), got %d", len(ro.Claims))
		}
		var sawLinked, sawPending bool
		for _, cl := range ro.Claims {
			if len(cl.Citations) == 0 {
				t.Fatalf("evidence invariant violated: claim %q has zero citations", cl.Statement)
			}
			if cl.FeatureKey == "EXP-200" && cl.Status == "linked" {
				sawLinked = true
			}
			if cl.FeatureKey == "CORE-901" && cl.Status == "outcome_pending" {
				sawPending = true
				if strings.Contains(strings.ToLower(cl.Statement), "low impact") {
					t.Fatalf("outcome_pending must never be framed as low impact: %q", cl.Statement)
				}
			}
			for _, role := range cl.ChainRoles {
				if strings.Contains(role, "%") {
					t.Fatalf("chain credit must use role labels, never percentages: %q", role)
				}
			}
		}
		if !sawLinked || !sawPending {
			t.Fatalf("missing linked (%v) or outcome_pending (%v) claim", sawLinked, sawPending)
		}

		// Compare structural claims (ignoring generated UUIDs/timestamps) across 5 runs
		type stableClaim struct {
			Dim    string
			Feat   string
			Status string
			Stmt   string
		}
		var snapshot []stableClaim
		for _, cl := range ro.Claims {
			snapshot = append(snapshot, stableClaim{cl.Dimension, cl.FeatureKey, cl.Status, cl.Statement})
		}
		b, err := json.Marshal(snapshot)
		if err != nil {
			t.Fatalf("marshal snapshot: %v", err)
		}
		if run == 0 {
			firstJSON = b
		} else if string(b) != string(firstJSON) {
			t.Fatalf("re-run stability failed on run %d: %s vs %s", run, string(b), string(firstJSON))
		}
	}

	if err := store.ValidateEvidenceInvariant(ctx, sys); err != nil {
		t.Fatalf("ValidateEvidenceInvariant: %v", err)
	}

	// 2. Priya (only bare LGTM review) must NOT receive a review_mentorship claim
	priyaRO, err := engine.GenerateReadout(ctx, sys, priyaID, now.Add(-10*24*time.Hour), now)
	if err != nil {
		t.Fatalf("GenerateReadout Priya: %v", err)
	}
	for _, cl := range priyaRO.Claims {
		if cl.Dimension == "review_mentorship" {
			t.Fatalf("bare review count without substantive review must not produce review_mentorship claim: %+v", cl)
		}
	}

	// 3. Tomas QA receives prevention credit
	tomasRO, err := engine.GenerateReadout(ctx, sys, tomasID, now.Add(-10*24*time.Hour), now)
	if err != nil {
		t.Fatalf("GenerateReadout Tomas: %v", err)
	}
	var sawPrevention bool
	for _, cl := range tomasRO.Claims {
		if cl.Dimension == "prevention" {
			sawPrevention = true
		}
	}
	if !sawPrevention {
		t.Fatalf("expected prevention credit claim for Tomas QA")
	}

	// 4. Beto's EXP-210 customer escape renders as ProcessSignal, never individual blame
	betoRO, err := engine.GenerateReadout(ctx, sys, betoID, now.Add(-10*24*time.Hour), now)
	if err != nil {
		t.Fatalf("GenerateReadout Beto: %v", err)
	}
	if len(betoRO.ProcessSignals) == 0 || !strings.Contains(betoRO.ProcessSignals[0].Message, "Known internally on") {
		t.Fatalf("expected ProcessSignal ('Known internally on ... reached a customer on ...'), got %+v", betoRO.ProcessSignals)
	}

	// 5. Evidence invariant rejects uncited claims directly in Store
	badRO := models.ImpactReadout{
		ID: uuid.New(), PersonID: anaID, TeamID: "core-platform",
		WindowStart: now.Add(-24 * time.Hour), WindowEnd: now, SyntheticWatermark: models.SyntheticWatermark,
		Claims: []models.ImpactClaim{{
			ID: uuid.New(), PersonID: anaID, TeamID: "core-platform", Dimension: "shipping", Status: "linked",
			Statement: "Uncited claim must fail",
		}},
	}
	if err := store.SaveReadout(ctx, sys, badRO); !errors.Is(err, models.ErrEvidenceInvariant) {
		t.Fatalf("expected ErrEvidenceInvariant for uncited claim, got %v", err)
	}
}
