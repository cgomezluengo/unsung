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

func TestFeedbackLoopPerClaimAndCalibrationJudgments(t *testing.T) {
	store := memory.NewStore()
	engine := services.NewImpactEngine(store)
	fbSvc := services.NewFeedbackService(store)
	ctx := context.Background()
	sys := models.SystemActor()
	now := time.Date(2026, 6, 10, 0, 0, 0, 0, time.UTC)

	anaID := uuid.MustParse("11111111-1111-1111-1111-111111111101")
	priyaID := uuid.MustParse("11111111-1111-1111-1111-111111111104")
	chroID := uuid.MustParse("11111111-1111-1111-1111-111111111105")
	noticeAt := time.Date(2026, 1, 10, 9, 0, 0, 0, time.UTC)

	if err := store.UpsertPerson(ctx, sys, models.Person{
		ID: anaID, DisplayName: "Ana Morales", Role: models.RoleEmployee, TeamID: "core-platform", Status: models.PersonActive,
		NoticeDeliveredAt: &noticeAt, NoticeClause: models.VerbatimNoticeClause,
	}); err != nil {
		t.Fatalf("upsert ana: %v", err)
	}
	for _, s := range []models.Signal{
		{
			ID: uuid.New(), PersonID: &anaID, TeamID: "core-platform", Source: models.SourceGitHub,
			SignalType: models.SignalPRAuthored, ExternalID: "pr-1", SourceRef: "https://github/1",
			Summary: "PR #1", FeatureKey: "EXP-200", OccurredAt: now.Add(-48 * time.Hour), RetentionUntil: now.Add(365 * 24 * time.Hour),
		},
		{
			ID: uuid.New(), PersonID: &anaID, TeamID: "core-platform", Source: models.SourceGitHub,
			SignalType: models.SignalPRAuthored, ExternalID: "pr-2", SourceRef: "https://github/2",
			Summary: "PR #2", FeatureKey: "CORE-901", OccurredAt: now.Add(-24 * time.Hour), RetentionUntil: now.Add(365 * 24 * time.Hour),
		},
		{
			ID: uuid.New(), PersonID: nil, Source: models.SourceCustomer,
			SignalType: models.SignalCustomerFeedback, ExternalID: "c-1", SourceRef: "https://cust/1",
			Summary: "Instant now", FeatureKey: "EXP-200", OccurredAt: now.Add(-12 * time.Hour), RetentionUntil: now.Add(365 * 24 * time.Hour),
		},
	} {
		if err := store.SaveSignal(ctx, sys, s); err != nil {
			t.Fatalf("save signal: %v", err)
		}
	}

	ro, err := engine.GenerateReadout(ctx, sys, anaID, now.Add(-10*24*time.Hour), now)
	if err != nil || len(ro.Claims) < 2 {
		t.Fatalf("GenerateReadout: %v, claims=%d", err, len(ro.Claims))
	}

	managerActor := models.ActorContext{ActorID: priyaID, Role: models.RoleManager, TeamID: "core-platform", ImpersonatedBy: &chroID}

	// Confirm first claim
	if err := fbSvc.RecordFeedback(ctx, managerActor, ro.Claims[0].ID, "accurate", ""); err != nil {
		t.Fatalf("confirm claim: %v", err)
	}
	// Reject without reason must fail
	if err := fbSvc.RecordFeedback(ctx, managerActor, ro.Claims[1].ID, "wrong", "   "); !errors.Is(err, models.ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput when rejecting without reason, got %v", err)
	}
	// Reject with reason persists and updates claim state
	if err := fbSvc.RecordFeedback(ctx, managerActor, ro.Claims[1].ID, "wrong", "Refactoring was paired with Carla, credit incomplete"); err != nil {
		t.Fatalf("reject claim: %v", err)
	}

	updated, err := store.GetLatestReadout(ctx, managerActor, anaID)
	if err != nil {
		t.Fatalf("GetLatestReadout: %v", err)
	}
	if updated.Claims[0].ConfirmationStatus != "accurate" || updated.Claims[1].ConfirmationStatus != "wrong" {
		t.Fatalf("unexpected confirmation statuses: %+v", updated.Claims)
	}
	if updated.Claims[1].CorrectionReason == "" {
		t.Fatalf("expected correction reason persisted on claim")
	}

	judgments, err := fbSvc.QueryJudgments(ctx, models.ActorContext{ActorID: chroID, Role: models.RoleCHRO})
	if err != nil || len(judgments) != 2 {
		t.Fatalf("expected 2 calibration judgments, got %d err=%v", len(judgments), err)
	}
	if judgments[0].ImpersonatedBy == nil || *judgments[0].ImpersonatedBy != chroID {
		t.Fatalf("expected impersonated_by recorded on judgment")
	}
}
