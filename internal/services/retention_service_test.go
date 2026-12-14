package services_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/cgomezluengo/unsung/internal/adapters/memory"
	"github.com/cgomezluengo/unsung/internal/models"
	"github.com/cgomezluengo/unsung/internal/services"
	"github.com/google/uuid"
)

func TestRetentionPolicyCascadesHoldsAndDepartedStaff(t *testing.T) {
	store := memory.NewStore()
	retSvc := services.NewRetentionService(store)
	engine := services.NewImpactEngine(store)
	gov := services.NewGovernanceService(store)
	ctx := context.Background()
	sys := models.SystemActor()
	chro := models.ActorContext{ActorID: uuid.MustParse("11111111-1111-1111-1111-111111111105"), Role: models.RoleCHRO}
	now := time.Date(2026, 6, 15, 0, 0, 0, 0, time.UTC)
	noticeAt := now.Add(-400 * 24 * time.Hour)

	// 1. Default retention is 365 days; configurable down, never up
	pol, err := retSvc.GetPolicy(ctx, chro)
	if err != nil || pol.RetentionDays != 365 {
		t.Fatalf("expected 365d default retention, got %+v err=%v", pol, err)
	}
	if err := retSvc.SetRetentionDays(ctx, chro, 180, now); err != nil {
		t.Fatalf("lowering retention to 180d failed: %v", err)
	}
	if err := retSvc.SetRetentionDays(ctx, chro, 200, now); !errors.Is(err, models.ErrRetentionIncrease) {
		t.Fatalf("expected ErrRetentionIncrease raising 180->200, got %v", err)
	}

	// Setup Ana (active) + Sam (departed >30d)
	anaID := uuid.MustParse("11111111-1111-1111-1111-111111111101")
	samID := uuid.MustParse("11111111-1111-1111-1111-111111111108")
	if err := store.UpsertPerson(ctx, sys, models.Person{
		ID: anaID, DisplayName: "Ana Morales", Role: models.RoleEmployee, TeamID: "core-platform", Status: models.PersonActive,
		NoticeDeliveredAt: &noticeAt, NoticeClause: models.VerbatimNoticeClause,
	}); err != nil {
		t.Fatalf("upsert ana: %v", err)
	}
	if err := store.UpsertPerson(ctx, sys, models.Person{
		ID: samID, DisplayName: "Sam Departed", Role: models.RoleEmployee, TeamID: "core-platform", Status: models.PersonActive,
		NoticeDeliveredAt: &noticeAt, NoticeClause: models.VerbatimNoticeClause,
	}); err != nil {
		t.Fatalf("upsert sam: %v", err)
	}

	// Save an expired signal and a fresh signal for Ana, plus a signal for Sam
	expiredSig := models.Signal{
		ID: uuid.New(), PersonID: &anaID, TeamID: "core-platform", Source: models.SourceGitHub,
		SignalType: models.SignalPRAuthored, ExternalID: "pr-expired", SourceRef: "https://github/exp",
		Summary: "Old PR", FeatureKey: "OLD-1", OccurredAt: now.Add(-370 * 24 * time.Hour), RetentionUntil: now.Add(-5 * 24 * time.Hour),
	}
	freshSlackSig := models.Signal{
		ID: uuid.New(), PersonID: &anaID, TeamID: "core-platform", Source: models.SourceSlack,
		SignalType: models.SignalSlackMessage, ExternalID: "slk-fresh", SourceRef: "https://slack/fresh",
		Summary: "Fresh Slack", FeatureKey: "EXP-200", OccurredAt: now.Add(-2 * 24 * time.Hour), RetentionUntil: now.Add(180 * 24 * time.Hour),
	}
	samSig := models.Signal{
		ID: uuid.New(), PersonID: &samID, TeamID: "core-platform", Source: models.SourceGitHub,
		SignalType: models.SignalPRAuthored, ExternalID: "pr-sam", SourceRef: "https://github/sam",
		Summary: "Sam PR", FeatureKey: "EXP-300", OccurredAt: now.Add(-45 * 24 * time.Hour), RetentionUntil: now.Add(180 * 24 * time.Hour),
	}
	for _, s := range []models.Signal{expiredSig, freshSlackSig, samSig} {
		if err := store.SaveSignal(ctx, sys, s); err != nil {
			t.Fatalf("save sig: %v", err)
		}
	}

	if _, err := engine.GenerateReadout(ctx, sys, anaID, now.Add(-400*24*time.Hour), now); err != nil {
		t.Fatalf("generate Ana readout: %v", err)
	}
	if _, err := engine.GenerateReadout(ctx, sys, samID, now.Add(-400*24*time.Hour), now); err != nil {
		t.Fatalf("generate Sam readout: %v", err)
	}
	if _, err := gov.ViewReadout(ctx, chro, samID, now); err != nil {
		t.Fatalf("view Sam readout: %v", err)
	}

	// Mark Sam departed 45 days ago -> cannot generate new readouts
	if err := retSvc.MarkDeparted(ctx, chro, samID, now.Add(-45*24*time.Hour)); err != nil {
		t.Fatalf("MarkDeparted: %v", err)
	}
	if _, err := engine.GenerateReadout(ctx, sys, samID, now.Add(-400*24*time.Hour), now); !errors.Is(err, models.ErrDepartedStaff) {
		t.Fatalf("expected ErrDepartedStaff generating readout for departed person, got %v", err)
	}

	// 2. Active litigation hold suspends routine purge (and writes audit log)
	hold, err := retSvc.CreateHold(ctx, chro, "org", nil, "Pending employment discovery hold", now)
	if err != nil {
		t.Fatalf("CreateHold: %v", err)
	}
	purged, err := retSvc.RunRoutinePurge(ctx, chro, now)
	if err != nil || purged != 0 {
		t.Fatalf("expected 0 purged while org hold active, got %d err=%v", purged, err)
	}

	// Release hold -> routine purge deletes expired signal AND Sam's departed readout (>30d)
	if err := retSvc.ReleaseHold(ctx, chro, hold.ID, now); err != nil {
		t.Fatalf("ReleaseHold: %v", err)
	}
	purged, err = retSvc.RunRoutinePurge(ctx, chro, now)
	if err != nil || purged == 0 {
		t.Fatalf("expected >0 purged after hold release, got %d err=%v", purged, err)
	}
	if err := store.ValidateEvidenceInvariant(ctx, sys); err != nil {
		t.Fatalf("evidence invariant broken after routine purge: %v", err)
	}
	if _, err := store.GetLatestReadout(ctx, chro, samID); !errors.Is(err, models.ErrNotFound) {
		t.Fatalf("expected departed person's readout removed after 30d grace, got %v", err)
	}

	// 3. Disconnecting Slack deletes Slack signals + dependent claims while keeping Evidence Invariant intact
	if _, err := retSvc.DisconnectSource(ctx, chro, models.SourceSlack, now); err != nil {
		t.Fatalf("DisconnectSource: %v", err)
	}
	if err := store.ValidateEvidenceInvariant(ctx, sys); err != nil {
		t.Fatalf("evidence invariant broken after source disconnect: %v", err)
	}

	// 4. Deleting Sam removes person PII while immutable audit_logs persist de-identified
	if err := retSvc.DeletePerson(ctx, chro, samID, now); err != nil {
		t.Fatalf("DeletePerson: %v", err)
	}
	logs, err := store.ListAuditLogs(ctx, chro)
	if err != nil {
		t.Fatalf("ListAuditLogs: %v", err)
	}
	var sawSamAudit, sawHoldAudit bool
	for _, l := range logs {
		if l.SubjectPersonID != nil && *l.SubjectPersonID == samID && l.EventType == "readout_viewed" {
			sawSamAudit = true
		}
		if l.EventType == "litigation_hold_created" {
			sawHoldAudit = true
		}
	}
	if !sawSamAudit || !sawHoldAudit {
		t.Fatalf("expected immutable de-identified audit logs for deleted person (%v) and hold (%v)", sawSamAudit, sawHoldAudit)
	}
}
