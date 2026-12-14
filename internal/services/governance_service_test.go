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

func TestGovernanceRBACBulkSequentialViewFlagAndAggregates(t *testing.T) {
	store := memory.NewStore()
	gov := services.NewGovernanceService(store)
	engine := services.NewImpactEngine(store)
	ctx := context.Background()
	sys := models.SystemActor()
	now := time.Date(2026, 6, 10, 12, 0, 0, 0, time.UTC)
	noticeAt := now.Add(-48 * time.Hour)

	coreMgr := models.ActorContext{ActorID: uuid.MustParse("11111111-1111-1111-1111-111111111104"), Role: models.RoleManager, TeamID: "core-platform"}
	chro := models.ActorContext{ActorID: uuid.MustParse("11111111-1111-1111-1111-111111111105"), Role: models.RoleCHRO}
	ceo := models.ActorContext{ActorID: uuid.MustParse("11111111-1111-1111-1111-111111111106"), Role: models.RoleCEO}
	imp := uuid.MustParse("11111111-1111-1111-1111-111111111199")
	impManager := models.ActorContext{ActorID: coreMgr.ActorID, Role: models.RoleManager, TeamID: "core-platform", ImpersonatedBy: &imp}

	// Create 5 core-platform contributors and 1 growth-eng contributor
	var coreIDs []uuid.UUID
	for i := 0; i < 5; i++ {
		id := uuid.New()
		coreIDs = append(coreIDs, id)
		if err := store.UpsertPerson(ctx, sys, models.Person{
			ID: id, DisplayName: "Core Dev", Role: models.RoleEmployee, TeamID: "core-platform", Status: models.PersonActive,
			NoticeDeliveredAt: &noticeAt, NoticeClause: models.VerbatimNoticeClause,
		}); err != nil {
			t.Fatalf("upsert core dev: %v", err)
		}
		if err := store.SaveSignal(ctx, sys, models.Signal{
			ID: uuid.New(), PersonID: &id, TeamID: "core-platform", Source: models.SourceGitHub,
			SignalType: models.SignalPRAuthored, ExternalID: "pr-" + id.String(), SourceRef: "https://github/1",
			Summary: "Core work", FeatureKey: "EXP-200", OccurredAt: now.Add(-24 * time.Hour), RetentionUntil: now.Add(365 * 24 * time.Hour),
		}); err != nil {
			t.Fatalf("save sig: %v", err)
		}
		if _, err := engine.GenerateReadout(ctx, sys, id, now.Add(-72*time.Hour), now); err != nil {
			t.Fatalf("generate readout: %v", err)
		}
	}

	growthID := uuid.MustParse("11111111-1111-1111-1111-111111111107")
	if err := store.UpsertPerson(ctx, sys, models.Person{
		ID: growthID, DisplayName: "Tomas QA", Role: models.RoleEmployee, TeamID: "growth-eng", Status: models.PersonActive,
		NoticeDeliveredAt: &noticeAt, NoticeClause: models.VerbatimNoticeClause,
	}); err != nil {
		t.Fatalf("upsert growth: %v", err)
	}
	if err := store.SaveSignal(ctx, sys, models.Signal{
		ID: uuid.New(), PersonID: &growthID, TeamID: "growth-eng", Source: models.SourceGitHub,
		SignalType: models.SignalPreventionCatch, ExternalID: "prev-1", SourceRef: "https://github/prev",
		Summary: "Caught bug", FeatureKey: "EXP-205", OccurredAt: now.Add(-24 * time.Hour), RetentionUntil: now.Add(365 * 24 * time.Hour),
	}); err != nil {
		t.Fatalf("save growth sig: %v", err)
	}
	if _, err := engine.GenerateReadout(ctx, sys, growthID, now.Add(-72*time.Hour), now); err != nil {
		t.Fatalf("generate growth readout: %v", err)
	}

	// RBAC: manager cannot view out-of-scope person; CEO cannot view any per-person readout
	if _, err := gov.ViewReadout(ctx, coreMgr, growthID, now); !errors.Is(err, models.ErrForbidden) {
		t.Fatalf("expected ErrForbidden when manager views other team, got %v", err)
	}
	if _, err := gov.ViewReadout(ctx, ceo, coreIDs[0], now); !errors.Is(err, models.ErrForbidden) {
		t.Fatalf("expected ErrForbidden when CEO views individual readout, got %v", err)
	}

	// Viewing 5 distinct readouts within 15 minutes triggers bulk_sequential_view_flag
	for i, id := range coreIDs {
		actor := coreMgr
		if i == 0 {
			actor = impManager
		}
		if _, err := gov.ViewReadout(ctx, actor, id, now.Add(time.Duration(i)*time.Minute)); err != nil {
			t.Fatalf("view readout %d: %v", i, err)
		}
	}

	logs, err := store.ListAuditLogs(ctx, chro)
	if err != nil {
		t.Fatalf("ListAuditLogs: %v", err)
	}
	var sawBulkFlag, sawImpersonator bool
	for _, l := range logs {
		if l.EventType == "bulk_sequential_view_flag" {
			sawBulkFlag = true
		}
		if l.ImpersonatedBy != nil && *l.ImpersonatedBy == imp {
			sawImpersonator = true
		}
	}
	if !sawBulkFlag {
		t.Fatalf("expected bulk_sequential_view_flag in audit logs after 5 distinct sequential views")
	}
	if !sawImpersonator {
		t.Fatalf("expected impersonated_by recorded on audit log")
	}

	// Team aggregate & CEO aggregate render without per-person ordering
	teamAgg, err := gov.GetTeamAggregate(ctx, coreMgr, "core-platform")
	if err != nil || teamAgg.ActiveContributors != 5 {
		t.Fatalf("unexpected team aggregate: %+v err=%v", teamAgg, err)
	}
	if _, err := gov.GetTeamAggregate(ctx, coreMgr, "growth-eng"); !errors.Is(err, models.ErrForbidden) {
		t.Fatalf("expected manager forbidden on other team aggregate, got %v", err)
	}
	orgAgg, err := gov.GetOrgAggregate(ctx, ceo)
	if err != nil || len(orgAgg.Teams) < 2 {
		t.Fatalf("unexpected CEO org aggregate: %+v err=%v", orgAgg, err)
	}
}
