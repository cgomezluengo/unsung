package services_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/cgomezluengo/unsung/internal/adapters/memory"
	"github.com/cgomezluengo/unsung/internal/models"
	"github.com/cgomezluengo/unsung/internal/services"
	"github.com/google/uuid"
)

func TestEmployeeNoticeGateViewLogAndClaimAnnotations(t *testing.T) {
	store := memory.NewStore()
	ingest := services.NewIngestService(store, 365)
	empSvc := services.NewEmployeeService(store)
	engine := services.NewImpactEngine(store)
	gov := services.NewGovernanceService(store)
	ctx := context.Background()
	sys := models.SystemActor()
	now := time.Date(2026, 6, 10, 12, 0, 0, 0, time.UTC)

	anaID := uuid.MustParse("11111111-1111-1111-1111-111111111101")
	priyaID := uuid.MustParse("11111111-1111-1111-1111-111111111104")
	anaActor := models.ActorContext{ActorID: anaID, PersonID: anaID, Role: models.RoleEmployee, TeamID: "core-platform"}
	priyaActor := models.ActorContext{ActorID: priyaID, Role: models.RoleManager, TeamID: "core-platform"}

	// Create Ana WITHOUT notice delivered yet -> ingestion MUST block with ErrNoticeRequired
	if err := store.UpsertPerson(ctx, sys, models.Person{
		ID: anaID, DisplayName: "Ana Morales", Role: models.RoleEmployee, TeamID: "core-platform", Status: models.PersonActive,
	}); err != nil {
		t.Fatalf("upsert ana: %v", err)
	}
	res, err := ingest.IngestSeedJSON(ctx, sys, []byte(`{
		"signals": [{
			"person_id": "11111111-1111-1111-1111-111111111101",
			"source": "github", "signal_type": "pr_authored", "external_id": "pr-blocked",
			"source_ref": "https://github/blocked", "summary": "Blocked PR", "feature_key": "EXP-200",
			"occurred_at": "2026-06-09T10:00:00Z"
		}]
	}`))
	if err != nil {
		t.Fatalf("ingest error: %v", err)
	}
	if res.Stored != 0 || len(res.Errors) != 1 || !strings.Contains(res.Errors[0].Reason, models.ErrNoticeRequired.Error()) {
		t.Fatalf("expected ingestion blocked until notice delivered, got %+v", res)
	}

	// Deliver verbatim purpose-limitation notice -> ingestion succeeds
	if err := empSvc.DeliverNotice(ctx, sys, anaID, now); err != nil {
		t.Fatalf("DeliverNotice: %v", err)
	}
	p, err := store.GetPerson(ctx, sys, anaID)
	if err != nil || !strings.Contains(p.NoticeClause, models.VerbatimNoticeClause) {
		t.Fatalf("expected verbatim notice clause persisted, got %+v err=%v", p, err)
	}
	res, err = ingest.IngestSeedJSON(ctx, sys, []byte(`{
		"signals": [{
			"person_id": "11111111-1111-1111-1111-111111111101",
			"source": "github", "signal_type": "pr_authored", "external_id": "pr-allowed",
			"source_ref": "https://github/allowed", "summary": "Allowed PR", "feature_key": "EXP-200",
			"occurred_at": "2026-06-09T10:00:00Z"
		}]
	}`))
	if err != nil || res.Stored != 1 {
		t.Fatalf("expected ingestion allowed after notice, got res=%+v err=%v", res, err)
	}

	ro, err := engine.GenerateReadout(ctx, sys, anaID, now.Add(-72*time.Hour), now)
	if err != nil || len(ro.Claims) == 0 {
		t.Fatalf("GenerateReadout: %v", err)
	}

	// Manager views Ana's readout -> recorded in subject-visible view log
	if _, err := gov.ViewReadout(ctx, priyaActor, anaID, now); err != nil {
		t.Fatalf("manager ViewReadout: %v", err)
	}
	viewLog, err := empSvc.SubjectViewLog(ctx, anaActor)
	if err != nil || len(viewLog) != 1 || viewLog[0].ActorID != priyaID {
		t.Fatalf("expected manager view in subject view log, got %+v err=%v", viewLog, err)
	}

	// Employee annotates claim (un-gated on manager agreement) -> visible to manager immediately
	if err := empSvc.AnnotateClaim(ctx, anaActor, ro.Claims[0].ID, "Context: this also unblocked customer onboarding."); err != nil {
		t.Fatalf("AnnotateClaim: %v", err)
	}
	mgrReadout, err := store.GetLatestReadout(ctx, priyaActor, anaID)
	if err != nil {
		t.Fatalf("manager GetLatestReadout: %v", err)
	}
	if len(mgrReadout.Claims[0].Annotations) != 1 || !strings.Contains(mgrReadout.Claims[0].Annotations[0].Body, "unblocked customer onboarding") {
		t.Fatalf("expected employee annotation attached on manager view, got %+v", mgrReadout.Claims[0].Annotations)
	}

	// Employee cannot read another employee's view log
	otherEmp := models.ActorContext{ActorID: uuid.New(), PersonID: uuid.New(), Role: models.RoleEmployee, TeamID: "core-platform"}
	if err := empSvc.AnnotateClaim(ctx, otherEmp, ro.Claims[0].ID, "Hijack"); !errors.Is(err, models.ErrForbidden) {
		t.Fatalf("expected ErrForbidden annotating another person's claim, got %v", err)
	}
}
