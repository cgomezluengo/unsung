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

func TestFeedbackEndpointsAndBulkConfirmRefusal(t *testing.T) {
	store := memory.NewStore()
	ingest := services.NewIngestService(store, 365)
	ctx := context.Background()
	sys := models.SystemActor()
	chroID := uuid.MustParse("11111111-1111-1111-1111-111111111105")

	srv := httpadapter.NewServer(store, ingest)

	for _, path := range []string{
		"/api/v1/readouts/" + uuid.New().String() + "/confirm-all",
		"/api/v1/readouts/" + uuid.New().String() + "/bulk-confirm",
	} {
		req := httptest.NewRequest(http.MethodPost, path, nil)
		req.Header.Set("X-Actor-Role", "chro")
		req.Header.Set("X-Actor-ID", chroID.String())
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 refusal on %s, got %d: %s", path, rec.Code, rec.Body.String())
		}
	}

	// Setup Ana + readout and test per-claim feedback API
	anaID := uuid.MustParse("11111111-1111-1111-1111-111111111101")
	now := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	if err := store.UpsertPerson(ctx, sys, models.Person{
		ID: anaID, DisplayName: "Ana Morales", Role: models.RoleEmployee, TeamID: "core-platform", Status: models.PersonActive,
		NoticeDeliveredAt: &now, NoticeClause: models.VerbatimNoticeClause,
	}); err != nil {
		t.Fatalf("upsert ana: %v", err)
	}
	if _, err := ingest.IngestSeedJSON(ctx, sys, []byte(`{
		"signals": [{
			"person_id": "11111111-1111-1111-1111-111111111101",
			"source": "github", "signal_type": "pr_authored", "external_id": "seed-fb-1",
			"source_ref": "https://github/1", "summary": "CSV fix", "feature_key": "EXP-200",
			"occurred_at": "2026-06-01T10:00:00Z"
		}]
	}`)); err != nil {
		t.Fatalf("ingest: %v", err)
	}
	ro, err := services.NewImpactEngine(store).GenerateReadout(ctx, sys, anaID, now.Add(-24*time.Hour), now.Add(24*time.Hour))
	if err != nil || len(ro.Claims) == 0 {
		t.Fatalf("generate readout: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/api/v1/claims/"+ro.Claims[0].ID.String()+"/feedback", strings.NewReader(`{"verdict":"wrong","reason":"Needs co-author credit"}`))
	req.Header.Set("X-Actor-Role", "chro")
	req.Header.Set("X-Actor-ID", chroID.String())
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 feedback, got %d: %s", rec.Code, rec.Body.String())
	}

	calReq := httptest.NewRequest(http.MethodGet, "/api/v1/calibration/judgments", nil)
	calReq.Header.Set("X-Actor-Role", "chro")
	calReq.Header.Set("X-Actor-ID", chroID.String())
	calRec := httptest.NewRecorder()
	srv.ServeHTTP(calRec, calReq)
	if calRec.Code != http.StatusOK || !strings.Contains(calRec.Body.String(), "Needs co-author credit") {
		t.Fatalf("expected calibration judgment in response, got %d: %s", calRec.Code, calRec.Body.String())
	}
}

func TestGovernanceRefusalsAndAggregateViewsHTTP(t *testing.T) {
	store := memory.NewStore()
	ingest := services.NewIngestService(store, 365)
	ctx := context.Background()
	sys := models.SystemActor()
	ceoID := uuid.MustParse("11111111-1111-1111-1111-111111111106")
	anaID := uuid.MustParse("11111111-1111-1111-1111-111111111101")
	now := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)

	if err := store.UpsertPerson(ctx, sys, models.Person{
		ID: anaID, DisplayName: "Ana Morales", Role: models.RoleEmployee, TeamID: "core-platform", Status: models.PersonActive,
		NoticeDeliveredAt: &now, NoticeClause: models.VerbatimNoticeClause,
	}); err != nil {
		t.Fatalf("upsert ana: %v", err)
	}
	srv := httpadapter.NewServer(store, ingest)

	refusedPaths := []string{
		"/api/v1/rankings",
		"/api/v1/leaderboard",
		"/api/v1/persons/" + anaID.String() + "/export",
		"/api/v1/readouts/" + uuid.New().String() + "/export",
		"/api/v1/exports/per-person",
		"/api/v1/who-to-cut",
		"/api/v1/expendability",
		"/api/v1/scores",
	}
	for _, p := range refusedPaths {
		req := httptest.NewRequest(http.MethodGet, p, nil)
		req.Header.Set("X-Actor-Role", "chro")
		rec := httptest.NewRecorder()
		srv.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 policy refusal on %s, got %d: %s", p, rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "policy") {
			t.Fatalf("expected policy explanation in refusal body for %s: %s", p, rec.Body.String())
		}
	}

	// CEO gets 200 on aggregate org view, 403 on individual person signals/readout
	ceoAggReq := httptest.NewRequest(http.MethodGet, "/api/v1/views/ceo", nil)
	ceoAggReq.Header.Set("X-Actor-Role", "ceo")
	ceoAggReq.Header.Set("X-Actor-ID", ceoID.String())
	ceoAggRec := httptest.NewRecorder()
	srv.ServeHTTP(ceoAggRec, ceoAggReq)
	if ceoAggRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on CEO aggregate view, got %d: %s", ceoAggRec.Code, ceoAggRec.Body.String())
	}

	ceoPersonReq := httptest.NewRequest(http.MethodGet, "/api/v1/persons/"+anaID.String()+"/signals", nil)
	ceoPersonReq.Header.Set("X-Actor-Role", "ceo")
	ceoPersonReq.Header.Set("X-Actor-ID", ceoID.String())
	ceoPersonRec := httptest.NewRecorder()
	srv.ServeHTTP(ceoPersonRec, ceoPersonReq)
	if ceoPersonRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when CEO requests per-person signals, got %d", ceoPersonRec.Code)
	}
}

func TestEmployeeSelfViewEvidenceAndAnnotationsHTTP(t *testing.T) {
	store := memory.NewStore()
	ingest := services.NewIngestService(store, 365)
	ctx := context.Background()
	sys := models.SystemActor()
	anaID := uuid.MustParse("11111111-1111-1111-1111-111111111101")
	priyaID := uuid.MustParse("11111111-1111-1111-1111-111111111104")
	now := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)

	if err := store.UpsertPerson(ctx, sys, models.Person{
		ID: anaID, DisplayName: "Ana Morales", Role: models.RoleEmployee, TeamID: "core-platform", Status: models.PersonActive,
		NoticeDeliveredAt: &now, NoticeClause: models.VerbatimNoticeClause,
	}); err != nil {
		t.Fatalf("upsert ana: %v", err)
	}
	if _, err := ingest.IngestSeedJSON(ctx, sys, []byte(`{
		"signals": [{
			"person_id": "11111111-1111-1111-1111-111111111101",
			"source": "github", "signal_type": "pr_authored", "external_id": "seed-me-1",
			"source_ref": "https://github/1", "summary": "CSV fix", "feature_key": "EXP-200",
			"occurred_at": "2026-06-01T10:00:00Z"
		}]
	}`)); err != nil {
		t.Fatalf("ingest: %v", err)
	}
	ro, err := services.NewImpactEngine(store).GenerateReadout(ctx, sys, anaID, now.Add(-24*time.Hour), now.Add(24*time.Hour))
	if err != nil || len(ro.Claims) == 0 {
		t.Fatalf("generate readout: %v", err)
	}

	srv := httpadapter.NewServer(store, ingest)

	// Manager views readout -> triggers subject view log entry
	mgrReq := httptest.NewRequest(http.MethodGet, "/api/v1/persons/"+anaID.String()+"/readout", nil)
	mgrReq.Header.Set("X-Actor-Role", "manager")
	mgrReq.Header.Set("X-Actor-Team", "core-platform")
	mgrReq.Header.Set("X-Actor-ID", priyaID.String())
	mgrRec := httptest.NewRecorder()
	srv.ServeHTTP(mgrRec, mgrReq)
	if mgrRec.Code != http.StatusOK {
		t.Fatalf("expected manager 200 readout, got %d: %s", mgrRec.Code, mgrRec.Body.String())
	}

	// Employee posts annotation on /api/v1/me/claims/{id}/annotations
	annReq := httptest.NewRequest(http.MethodPost, "/api/v1/me/claims/"+ro.Claims[0].ID.String()+"/annotations", strings.NewReader(`{"body":"Paired with Beto on backpressure."}`))
	annReq.Header.Set("X-Actor-Role", "employee")
	annReq.Header.Set("X-Actor-ID", anaID.String())
	annRec := httptest.NewRecorder()
	srv.ServeHTTP(annRec, annReq)
	if annRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 annotation, got %d: %s", annRec.Code, annRec.Body.String())
	}

	// Employee checks /me HTML + /api/v1/me/view-log + /api/v1/me/evidence
	meReq := httptest.NewRequest(http.MethodGet, "/me", nil)
	meReq.Header.Set("X-Actor-Role", "employee")
	meReq.Header.Set("X-Actor-ID", anaID.String())
	meRec := httptest.NewRecorder()
	srv.ServeHTTP(meRec, meReq)
	if meRec.Code != http.StatusOK || !strings.Contains(meRec.Body.String(), "Paired with Beto") || !strings.Contains(meRec.Body.String(), priyaID.String()) {
		t.Fatalf("expected /me page with annotation and manager view log, got %d", meRec.Code)
	}

	evReq := httptest.NewRequest(http.MethodGet, "/api/v1/me/evidence", nil)
	evReq.Header.Set("X-Actor-Role", "employee")
	evReq.Header.Set("X-Actor-ID", anaID.String())
	evRec := httptest.NewRecorder()
	srv.ServeHTTP(evRec, evReq)
	if evRec.Code != http.StatusOK || !strings.Contains(evRec.Body.String(), "CSV fix") {
		t.Fatalf("expected /api/v1/me/evidence to return subject's own evidence, got %d: %s", evRec.Code, evRec.Body.String())
	}
}
