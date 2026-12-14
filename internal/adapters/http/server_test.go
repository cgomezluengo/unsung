package httpadapter_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	httpadapter "github.com/cgomezluengo/unsung/internal/adapters/http"
	"github.com/cgomezluengo/unsung/internal/adapters/memory"
	"github.com/cgomezluengo/unsung/internal/models"
	"github.com/cgomezluengo/unsung/internal/services"
	"github.com/google/uuid"
)

func TestPersonSignalsRoundTripAPIAndHTMLView(t *testing.T) {
	store := memory.NewStore()
	ingest := services.NewIngestService(store, 365)
	ctx := context.Background()
	sys := models.SystemActor()

	anaID := uuid.MustParse("11111111-1111-1111-1111-111111111101")
	chroID := uuid.MustParse("11111111-1111-1111-1111-111111111105")
	now := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)

	if err := store.UpsertPerson(ctx, sys, models.Person{
		ID:                anaID,
		DisplayName:       "Ana Morales",
		Role:              models.RoleEmployee,
		TeamID:            "core-platform",
		Status:            models.PersonActive,
		NoticeDeliveredAt: &now,
		NoticeClause:      models.VerbatimNoticeClause,
	}); err != nil {
		t.Fatalf("upsert ana: %v", err)
	}
	if err := store.UpsertPerson(ctx, sys, models.Person{
		ID:          chroID,
		DisplayName: "Diego Ruiz",
		Role:        models.RoleCHRO,
		TeamID:      "people-ops",
		Status:      models.PersonActive,
	}); err != nil {
		t.Fatalf("upsert chro: %v", err)
	}

	_, err := ingest.IngestSeedJSON(ctx, sys, []byte(`{
		"signals": [{
			"person_id": "11111111-1111-1111-1111-111111111101",
			"source": "github",
			"signal_type": "pr_authored",
			"external_id": "seed-1",
			"source_ref": "https://github.com/acme/core/pull/1",
			"summary": "Streamlined CSV export pipeline",
			"feature_key": "EXP-200",
			"occurred_at": "2026-06-01T10:00:00Z"
		}]
	}`))
	if err != nil {
		t.Fatalf("ingest: %v", err)
	}

	srv := httpadapter.NewServer(store, ingest)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/persons/"+anaID.String()+"/signals", nil)
	req.Header.Set("X-Actor-Role", "chro")
	req.Header.Set("X-Actor-ID", chroID.String())
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	var payload struct {
		Signals []models.Signal `json:"signals"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode JSON: %v", err)
	}
	if len(payload.Signals) != 1 || payload.Signals[0].Summary != "Streamlined CSV export pipeline" {
		t.Fatalf("unexpected signals payload: %+v", payload.Signals)
	}

	htmlReq := httptest.NewRequest(http.MethodGet, "/persons/"+anaID.String(), nil)
	htmlReq.Header.Set("X-Actor-Role", "chro")
	htmlReq.Header.Set("X-Actor-ID", chroID.String())
	htmlRec := httptest.NewRecorder()
	srv.ServeHTTP(htmlRec, htmlReq)

	if htmlRec.Code != http.StatusOK {
		t.Fatalf("expected 200 HTML, got %d: %s", htmlRec.Code, htmlRec.Body.String())
	}
	body := htmlRec.Body.String()
	if !strings.Contains(body, "Ana Morales") || !strings.Contains(body, "Streamlined CSV export pipeline") {
		t.Fatalf("HTML missing person or signal summary")
	}
	if !strings.Contains(body, models.SyntheticWatermark) {
		t.Fatalf("HTML missing persistent synthetic-data watermark")
	}
}
