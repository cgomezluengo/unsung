package postgres_test

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/cgomezluengo/unsung/internal/adapters/postgres"
	"github.com/cgomezluengo/unsung/internal/models"
	"github.com/cgomezluengo/unsung/internal/services"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestPostgresIntegrationRLSImmutabilityAndCascades(t *testing.T) {
	dbURL := os.Getenv("TEST_DATABASE_URL")
	if dbURL == "" {
		t.Skip("TEST_DATABASE_URL not set; skipping Postgres integration test")
	}

	ctx := context.Background()
	store, err := postgres.NewStore(ctx, dbURL)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	defer store.Close()

	if err := store.ApplyMigrations(ctx, "../../../migrations"); err != nil {
		t.Fatalf("ApplyMigrations: %v", err)
	}

	sys := models.SystemActor()
	chro := models.ActorContext{ActorID: uuid.New(), Role: models.RoleCHRO}
	coreMgr := models.ActorContext{ActorID: uuid.New(), Role: models.RoleManager, TeamID: "core-platform"}
	ceo := models.ActorContext{ActorID: uuid.New(), Role: models.RoleCEO}
	now := time.Now().UTC()
	noticeAt := now.Add(-48 * time.Hour)

	anaID := uuid.New()
	tomasID := uuid.New()

	if err := store.UpsertPerson(ctx, sys, models.Person{
		ID: anaID, DisplayName: "Ana PG", Role: models.RoleEmployee, TeamID: "core-platform", Status: models.PersonActive,
		NoticeDeliveredAt: &noticeAt, NoticeClause: models.VerbatimNoticeClause,
	}); err != nil {
		t.Fatalf("upsert ana: %v", err)
	}
	if err := store.UpsertPerson(ctx, sys, models.Person{
		ID: tomasID, DisplayName: "Tomas PG", Role: models.RoleEmployee, TeamID: "growth-eng", Status: models.PersonActive,
		NoticeDeliveredAt: &noticeAt, NoticeClause: models.VerbatimNoticeClause,
	}); err != nil {
		t.Fatalf("upsert tomas: %v", err)
	}

	anaSig := models.Signal{
		ID: uuid.New(), PersonID: &anaID, TeamID: "core-platform", Source: models.SourceGitHub,
		SignalType: models.SignalPRAuthored, ExternalID: "pg-ana-" + uuid.NewString(), SourceRef: "https://github/pg/1",
		Summary: "PG Signal Ana", FeatureKey: "EXP-200", OccurredAt: now.Add(-2 * time.Hour), RetentionUntil: now.Add(365 * 24 * time.Hour),
	}
	tomasSig := models.Signal{
		ID: uuid.New(), PersonID: &tomasID, TeamID: "growth-eng", Source: models.SourceSlack,
		SignalType: models.SignalSlackMessage, ExternalID: "pg-tomas-" + uuid.NewString(), SourceRef: "https://slack/pg/1",
		Summary: "PG Signal Tomas", FeatureKey: "EXP-205", OccurredAt: now.Add(-2 * time.Hour), RetentionUntil: now.Add(365 * 24 * time.Hour),
	}
	if err := store.SaveSignal(ctx, sys, anaSig); err != nil {
		t.Fatalf("save ana signal: %v", err)
	}
	if err := store.SaveSignal(ctx, sys, tomasSig); err != nil {
		t.Fatalf("save tomas signal: %v", err)
	}

	engine := services.NewImpactEngine(store)
	if _, err := engine.GenerateReadout(ctx, sys, anaID, now.Add(-24*time.Hour), now); err != nil {
		t.Fatalf("generate ana readout: %v", err)
	}
	if _, err := engine.GenerateReadout(ctx, sys, tomasID, now.Add(-24*time.Hour), now); err != nil {
		t.Fatalf("generate tomas readout: %v", err)
	}

	// 1. Verify RLS isolation at Postgres DB level via ListAllSignals
	mgrSignals, err := store.ListAllSignals(ctx, coreMgr)
	if err != nil {
		t.Fatalf("ListAllSignals manager: %v", err)
	}
	for _, s := range mgrSignals {
		if s.PersonID != nil && *s.PersonID == tomasID {
			t.Fatalf("RLS failed: core-platform manager saw growth-eng signal")
		}
	}
	ceoSignals, err := store.ListAllSignals(ctx, ceo)
	if err != nil {
		t.Fatalf("ListAllSignals ceo: %v", err)
	}
	for _, s := range ceoSignals {
		if s.PersonID != nil {
			t.Fatalf("RLS failed: CEO saw per-person signal %s", s.ID)
		}
	}

	// 2. Verify audit_logs immutability trigger in Postgres
	if err := store.AppendAuditLog(ctx, models.AuditLog{
		ID:              uuid.New(),
		EventType:       "readout_viewed",
		ActorID:         coreMgr.ActorID,
		ActorRole:       coreMgr.Role,
		SubjectPersonID: &tomasID,
		ResourceType:    "impact_readout",
		ResourceID:      "pg-test",
		OccurredAt:      now,
	}); err != nil {
		t.Fatalf("AppendAuditLog: %v", err)
	}

	rawPool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatalf("raw pool: %v", err)
	}
	defer rawPool.Close()

	if _, err := rawPool.Exec(ctx, `DELETE FROM audit_logs WHERE resource_id = 'pg-test'`); err == nil {
		t.Fatalf("expected Postgres immutability trigger to reject DELETE on audit_logs")
	}
	if _, err := rawPool.Exec(ctx, `UPDATE audit_logs SET event_type = 'tampered' WHERE resource_id = 'pg-test'`); err == nil {
		t.Fatalf("expected Postgres immutability trigger to reject UPDATE on audit_logs")
	}

	// 3. Verify source disconnect and person deletion cascades keep Evidence Invariant intact
	if _, err := store.DisconnectSourceCascade(ctx, chro, models.SourceSlack); err != nil {
		t.Fatalf("DisconnectSourceCascade: %v", err)
	}
	if err := store.ValidateEvidenceInvariant(ctx, sys); err != nil {
		t.Fatalf("ValidateEvidenceInvariant after disconnect: %v", err)
	}

	if err := store.DeletePersonCascade(ctx, chro, tomasID); err != nil {
		t.Fatalf("DeletePersonCascade: %v", err)
	}
	if err := store.ValidateEvidenceInvariant(ctx, sys); err != nil {
		t.Fatalf("ValidateEvidenceInvariant after delete person: %v", err)
	}
	if _, err := store.GetPerson(ctx, chro, tomasID); !errors.Is(err, models.ErrNotFound) {
		t.Fatalf("expected deleted person gone, got %v", err)
	}

	// Audit log remains immutable and intact with de-identified UUID
	logs, err := store.ListAuditLogs(ctx, chro)
	if err != nil || len(logs) == 0 {
		t.Fatalf("expected audit logs intact after person deletion, got %d err=%v", len(logs), err)
	}
}
