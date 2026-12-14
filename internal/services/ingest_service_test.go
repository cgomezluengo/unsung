package services_test

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/cgomezluengo/unsung/internal/adapters/memory"
	"github.com/cgomezluengo/unsung/internal/models"
	"github.com/cgomezluengo/unsung/internal/services"
	"github.com/google/uuid"
)

func TestSignalModelHasNoRawPayloadField(t *testing.T) {
	sigType := reflect.TypeOf(models.Signal{})
	for i := 0; i < sigType.NumField(); i++ {
		name := sigType.Field(i).Name
		if name == "RawPayload" || name == "Raw" || name == "Payload" {
			t.Fatalf("Signal must not expose raw payload field %q (ADR-0006 data boundary)", name)
		}
	}
}

func TestIngestSeedFixturesRoundTripChronological(t *testing.T) {
	store := memory.NewStore()
	svc := services.NewIngestService(store, 365)
	ctx := context.Background()
	actor := models.SystemActor()

	anaID := uuid.MustParse("11111111-1111-1111-1111-111111111101")
	if err := store.UpsertPerson(ctx, actor, models.Person{
		ID:                anaID,
		DisplayName:       "Ana Morales",
		Role:              models.RoleEmployee,
		TeamID:            "core-platform",
		Status:            models.PersonActive,
		NoticeDeliveredAt: ptrTime(time.Date(2026, 1, 10, 9, 0, 0, 0, time.UTC)),
		NoticeClause:      models.VerbatimNoticeClause,
	}); err != nil {
		t.Fatalf("upsert person: %v", err)
	}

	raw := []byte(`{
		"signals": [
			{
				"person_id": "11111111-1111-1111-1111-111111111101",
				"source": "github",
				"signal_type": "pr_authored",
				"external_id": "gh-pr-2",
				"source_ref": "https://github.com/acme/core/pull/2",
				"summary": "Second PR",
				"feature_key": "EXP-200",
				"occurred_at": "2026-06-02T10:00:00Z"
			},
			{
				"person_id": "11111111-1111-1111-1111-111111111101",
				"source": "github",
				"signal_type": "pr_authored",
				"external_id": "gh-pr-1",
				"source_ref": "https://github.com/acme/core/pull/1",
				"summary": "First PR",
				"feature_key": "EXP-200",
				"occurred_at": "2026-06-01T10:00:00Z"
			}
		]
	}`)

	res, err := svc.IngestSeedJSON(ctx, actor, raw)
	if err != nil {
		t.Fatalf("IngestSeedJSON failed: %v", err)
	}
	if res.Stored != 2 {
		t.Fatalf("expected 2 stored signals, got %d", res.Stored)
	}

	got, err := store.ListSignalsByPerson(ctx, actor, anaID)
	if err != nil {
		t.Fatalf("ListSignalsByPerson: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("expected 2 signals, got %d", len(got))
	}
	if got[0].ExternalID != "gh-pr-1" || got[1].ExternalID != "gh-pr-2" {
		t.Fatalf("signals not sorted chronologically: %s, %s", got[0].ExternalID, got[1].ExternalID)
	}

	encoded, err := json.Marshal(got[0])
	if err != nil {
		t.Fatalf("marshal signal: %v", err)
	}
	if len(encoded) == 0 {
		t.Fatal("empty signal JSON")
	}
}

func ptrTime(t time.Time) *time.Time {
	return &t
}
