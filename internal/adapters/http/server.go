package httpadapter

import (
	"embed"
	"encoding/json"
	"errors"
	"html/template"
	"net/http"
	"strings"
	"time"

	"github.com/cgomezluengo/unsung/internal/models"
	"github.com/cgomezluengo/unsung/internal/ports"
	"github.com/cgomezluengo/unsung/internal/services"
	"github.com/google/uuid"
)

//go:embed templates/*.html
var templateFS embed.FS

type Server struct {
	store     ports.Store
	ingest    *services.IngestService
	identity  *services.IdentityService
	impact    *services.ImpactEngine
	feedback  *services.FeedbackService
	gov       *services.GovernanceService
	emp       *services.EmployeeService
	retention *services.RetentionService
	templates *template.Template
	mux       *http.ServeMux
}

func NewServer(store ports.Store, ingest *services.IngestService) *Server {
	tmpl := template.Must(template.ParseFS(templateFS, "templates/*.html"))
	s := &Server{
		store:     store,
		ingest:    ingest,
		identity:  services.NewIdentityService(store),
		impact:    services.NewImpactEngine(store),
		feedback:  services.NewFeedbackService(store),
		gov:       services.NewGovernanceService(store),
		emp:       services.NewEmployeeService(store),
		retention: services.NewRetentionService(store),
		templates: tmpl,
		mux:       http.NewServeMux(),
	}
	s.routes()
	return s
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mux.ServeHTTP(w, r)
}

func (s *Server) routes() {
	s.mux.HandleFunc("GET /healthz", s.handleHealth)
	s.mux.HandleFunc("GET /{$}", s.handleHome)
	s.mux.HandleFunc("GET /persons/{id}", s.handlePersonPage)
	s.mux.HandleFunc("GET /me", s.handleMePage)
	s.mux.HandleFunc("POST /me/claims/{id}/annotations", s.handleAnnotateClaimForm)
	s.mux.HandleFunc("GET /views/team", s.handleTeamViewPage)
	s.mux.HandleFunc("GET /views/ceo", s.handleCEOViewPage)
	s.mux.HandleFunc("GET /admin/audit", s.handleAuditPage)
	s.mux.HandleFunc("GET /admin/compliance", s.handleCompliancePage)
	s.mux.HandleFunc("GET /admin/identities", s.handleIdentitiesPage)
	s.mux.HandleFunc("POST /admin/identities/{id}/confirm", s.handleIdentityConfirmForm)
	s.mux.HandleFunc("GET /admin/sources", s.handleSourcesPage)
	s.mux.HandleFunc("GET /api/v1/sources", s.handleListSourcesAPI)
	s.mux.HandleFunc("PUT /api/v1/sources/{source}/scopes", s.handleUpdateSourceScopesAPI)
	s.mux.HandleFunc("POST /api/v1/sources/{source}/disconnect", s.handleDisconnectSourceAPI)
	s.mux.HandleFunc("GET /api/v1/retention", s.handleGetRetentionAPI)
	s.mux.HandleFunc("PUT /api/v1/retention", s.handleUpdateRetentionAPI)
	s.mux.HandleFunc("POST /api/v1/retention/purge", s.handlePurgeRetentionAPI)
	s.mux.HandleFunc("GET /api/v1/litigation-holds", s.handleListHoldsAPI)
	s.mux.HandleFunc("POST /api/v1/litigation-holds", s.handleCreateHoldAPI)
	s.mux.HandleFunc("POST /api/v1/litigation-holds/{id}/release", s.handleReleaseHoldAPI)
	s.mux.HandleFunc("POST /api/v1/persons/{id}/depart", s.handleDepartPersonAPI)
	s.mux.HandleFunc("DELETE /api/v1/persons/{id}", s.handleDeletePersonAPI)
	s.mux.HandleFunc("GET /api/v1/persons", s.handleListPersons)
	s.mux.HandleFunc("GET /api/v1/persons/{id}/signals", s.handlePersonSignals)
	s.mux.HandleFunc("POST /api/v1/persons/{id}/readouts/generate", s.handleGenerateReadoutAPI)
	s.mux.HandleFunc("GET /api/v1/persons/{id}/readout", s.handleGetReadoutAPI)
	s.mux.HandleFunc("GET /api/v1/impact-graph/{featureKey}", s.handleImpactGraphAPI)
	s.mux.HandleFunc("POST /api/v1/claims/{id}/feedback", s.handleClaimFeedbackAPI)
	s.mux.HandleFunc("POST /persons/{id}/claims/{claimID}/feedback", s.handleClaimFeedbackForm)
	s.mux.HandleFunc("GET /api/v1/calibration/judgments", s.handleCalibrationJudgmentsAPI)
	s.mux.HandleFunc("GET /api/v1/views/team/{teamID}", s.handleTeamViewAPI)
	s.mux.HandleFunc("GET /api/v1/views/ceo", s.handleCEOViewAPI)
	s.mux.HandleFunc("GET /api/v1/audit-logs", s.handleAuditLogsAPI)
	s.mux.HandleFunc("GET /api/v1/identities", s.handleListIdentities)
	s.mux.HandleFunc("POST /api/v1/identities/{id}/confirm", s.handleIdentityConfirmAPI)
	s.mux.HandleFunc("POST /api/v1/identities/{id}/correct", s.handleIdentityCorrectAPI)
	s.mux.HandleFunc("POST /api/v1/persons/{id}/notice", s.handleDeliverNoticeAPI)
	s.mux.HandleFunc("GET /api/v1/me/signals", s.handleMeSignalsAPI)
	s.mux.HandleFunc("GET /api/v1/me/readout", s.handleMeReadoutAPI)
	s.mux.HandleFunc("GET /api/v1/me/evidence", s.handleMeEvidenceAPI)
	s.mux.HandleFunc("GET /api/v1/me/view-log", s.handleMeViewLogAPI)
	s.mux.HandleFunc("POST /api/v1/me/claims/{id}/annotations", s.handleAnnotateClaimAPI)

	// Hard anti-surveillance guardrails enforced as explicit 403 API refusals (ADR-0005 / Issue 10 & 13)
	s.mux.HandleFunc("POST /api/v1/readouts/{id}/confirm-all", s.handleRefuseBulkConfirm)
	s.mux.HandleFunc("POST /api/v1/readouts/{id}/bulk-confirm", s.handleRefuseBulkConfirm)
	for _, path := range []string{
		"/api/v1/rankings",
		"/api/v1/leaderboard",
		"/api/v1/persons/{id}/export",
		"/api/v1/readouts/{id}/export",
		"/api/v1/exports/per-person",
		"/api/v1/who-to-cut",
		"/api/v1/expendability",
		"/api/v1/scores",
	} {
		s.mux.HandleFunc(path, s.handleAntiSurveillanceRefusal)
	}
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) actorFromRequest(r *http.Request) models.ActorContext {
	roleStr := strings.TrimSpace(r.Header.Get("X-Actor-Role"))
	if roleStr == "" {
		roleStr = r.URL.Query().Get("actor_role")
	}
	if roleStr == "" {
		roleStr = string(models.RoleCHRO)
	}
	actor := models.ActorContext{
		Role:   models.ActorRole(roleStr),
		TeamID: strings.TrimSpace(r.Header.Get("X-Actor-Team")),
	}
	if actor.TeamID == "" {
		actor.TeamID = strings.TrimSpace(r.URL.Query().Get("actor_team"))
	}
	if idStr := strings.TrimSpace(r.Header.Get("X-Actor-ID")); idStr != "" {
		if id, err := uuid.Parse(idStr); err == nil {
			actor.ActorID = id
		}
	}
	if actor.ActorID == uuid.Nil {
		if idStr := strings.TrimSpace(r.URL.Query().Get("actor_id")); idStr != "" {
			if id, err := uuid.Parse(idStr); err == nil {
				actor.ActorID = id
			}
		}
	}
	if actor.ActorID == uuid.Nil {
		// Default demo CHRO ID (Diego Ruiz) when browsing interactively without headers
		actor.ActorID = uuid.MustParse("11111111-1111-1111-1111-111111111105")
	}
	if actor.Role == models.RoleEmployee {
		if pStr := strings.TrimSpace(r.Header.Get("X-Actor-Person-ID")); pStr != "" {
			if id, err := uuid.Parse(pStr); err == nil {
				actor.PersonID = id
			}
		}
		if actor.PersonID == uuid.Nil {
			actor.PersonID = actor.ActorID
		}
	}
	if impStr := strings.TrimSpace(r.Header.Get("X-Impersonated-By")); impStr != "" {
		if id, err := uuid.Parse(impStr); err == nil {
			actor.ImpersonatedBy = &id
		}
	}
	return actor
}

func (s *Server) handleHome(w http.ResponseWriter, r *http.Request) {
	actor := s.actorFromRequest(r)
	persons, err := s.store.ListPersons(r.Context(), actor)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	data := map[string]any{
		"Watermark": models.SyntheticWatermark,
		"Actor":     actor,
		"Persons":   persons,
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := s.templates.ExecuteTemplate(w, "home.html", data); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func (s *Server) handleListPersons(w http.ResponseWriter, r *http.Request) {
	actor := s.actorFromRequest(r)
	persons, err := s.store.ListPersons(r.Context(), actor)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"synthetic_watermark": models.SyntheticWatermark,
		"persons":             persons,
	})
}

func (s *Server) handlePersonSignals(w http.ResponseWriter, r *http.Request) {
	actor := s.actorFromRequest(r)
	personID, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid person id"})
		return
	}
	signals, err := s.store.ListSignalsByPerson(r.Context(), actor, personID)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"synthetic_watermark": models.SyntheticWatermark,
		"person_id":           personID,
		"signals":             signals,
	})
}

func (s *Server) handlePersonPage(w http.ResponseWriter, r *http.Request) {
	actor := s.actorFromRequest(r)
	personID, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		http.Error(w, "invalid person id", http.StatusBadRequest)
		return
	}
	person, err := s.store.GetPerson(r.Context(), actor, personID)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	signals, err := s.store.ListSignalsByPerson(r.Context(), actor, personID)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	var readout *models.ImpactReadout
	if ro, err := s.gov.ViewReadout(r.Context(), actor, personID, time.Now().UTC()); err == nil {
		readout = &ro
	} else if !errors.Is(err, models.ErrNotFound) && !errors.Is(err, models.ErrForbidden) {
		writeDomainError(w, err)
		return
	}
	data := map[string]any{
		"Watermark": models.SyntheticWatermark,
		"Actor":     actor,
		"Person":    person,
		"Signals":   signals,
		"Readout":   readout,
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := s.templates.ExecuteTemplate(w, "person.html", data); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func (s *Server) handleGenerateReadoutAPI(w http.ResponseWriter, r *http.Request) {
	actor := s.actorFromRequest(r)
	personID, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid person id"})
		return
	}
	now := time.Now().UTC()
	ro, err := s.impact.GenerateReadout(r.Context(), actor, personID, now.AddDate(-1, 0, 0), now)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, ro)
}

func (s *Server) handleGetReadoutAPI(w http.ResponseWriter, r *http.Request) {
	actor := s.actorFromRequest(r)
	personID, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid person id"})
		return
	}
	ro, err := s.gov.ViewReadout(r.Context(), actor, personID, time.Now().UTC())
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ro)
}

func (s *Server) handleImpactGraphAPI(w http.ResponseWriter, r *http.Request) {
	actor := s.actorFromRequest(r)
	fk := strings.TrimSpace(r.PathValue("featureKey"))
	if fk == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "featureKey required"})
		return
	}
	graph, err := s.impact.BuildImpactGraph(r.Context(), actor, fk)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, graph)
}

func (s *Server) handleClaimFeedbackAPI(w http.ResponseWriter, r *http.Request) {
	actor := s.actorFromRequest(r)
	claimID, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid claim id"})
		return
	}
	var req struct {
		Verdict string `json:"verdict"`
		Reason  string `json:"reason"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON body"})
		return
	}
	if err := s.feedback.RecordFeedback(r.Context(), actor, claimID, req.Verdict, req.Reason); err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": req.Verdict})
}

func (s *Server) handleClaimFeedbackForm(w http.ResponseWriter, r *http.Request) {
	actor := s.actorFromRequest(r)
	personID := r.PathValue("id")
	claimID, err := uuid.Parse(r.PathValue("claimID"))
	if err != nil {
		http.Error(w, "invalid claim id", http.StatusBadRequest)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}
	if err := s.feedback.RecordFeedback(r.Context(), actor, claimID, r.FormValue("verdict"), r.FormValue("reason")); err != nil {
		writeDomainError(w, err)
		return
	}
	http.Redirect(w, r, "/persons/"+personID, http.StatusSeeOther)
}

func (s *Server) handleCalibrationJudgmentsAPI(w http.ResponseWriter, r *http.Request) {
	actor := s.actorFromRequest(r)
	judgments, err := s.feedback.QueryJudgments(r.Context(), actor)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"judgments": judgments})
}

func (s *Server) handleRefuseBulkConfirm(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusForbidden, map[string]string{
		"error":  models.ErrPolicyRefusal.Error(),
		"policy": "Per-claim human confirmation only (Issue 10 / GDPR Art. 22 / CPRA ADMT). Bulk-confirm does not exist.",
		"code":   "BULK_CONFIRM_REFUSED",
	})
}

func (s *Server) handleAntiSurveillanceRefusal(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusForbidden, map[string]string{
		"error":  models.ErrPolicyRefusal.Error(),
		"policy": "Unsung enforces anti-surveillance guardrails as product properties (ADR-0005): no per-person rankings, no leaderboards, no per-person exports, no scores, and no who-to-cut views.",
		"path":   r.URL.Path,
		"code":   "ANTI_SURVEILLANCE_REFUSAL",
	})
}

func (s *Server) handleTeamViewAPI(w http.ResponseWriter, r *http.Request) {
	actor := s.actorFromRequest(r)
	agg, err := s.gov.GetTeamAggregate(r.Context(), actor, r.PathValue("teamID"))
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, agg)
}

func (s *Server) handleTeamViewPage(w http.ResponseWriter, r *http.Request) {
	actor := s.actorFromRequest(r)
	teamID := r.URL.Query().Get("team")
	if teamID == "" {
		teamID = "core-platform"
	}
	agg, err := s.gov.GetTeamAggregate(r.Context(), actor, teamID)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := s.templates.ExecuteTemplate(w, "team.html", map[string]any{
		"Watermark": models.SyntheticWatermark,
		"Aggregate": agg,
	}); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func (s *Server) handleCEOViewAPI(w http.ResponseWriter, r *http.Request) {
	actor := s.actorFromRequest(r)
	org, err := s.gov.GetOrgAggregate(r.Context(), actor)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, org)
}

func (s *Server) handleCEOViewPage(w http.ResponseWriter, r *http.Request) {
	actor := s.actorFromRequest(r)
	org, err := s.gov.GetOrgAggregate(r.Context(), actor)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := s.templates.ExecuteTemplate(w, "ceo.html", map[string]any{
		"Watermark": models.SyntheticWatermark,
		"Org":       org,
	}); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func (s *Server) handleAuditLogsAPI(w http.ResponseWriter, r *http.Request) {
	actor := s.actorFromRequest(r)
	logs, err := s.gov.ListAuditLogs(r.Context(), actor)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"audit_logs": logs})
}

func (s *Server) handleAuditPage(w http.ResponseWriter, r *http.Request) {
	actor := s.actorFromRequest(r)
	logs, err := s.gov.ListAuditLogs(r.Context(), actor)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := s.templates.ExecuteTemplate(w, "audit.html", map[string]any{
		"Watermark": models.SyntheticWatermark,
		"Logs":      logs,
	}); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func (s *Server) meActor(r *http.Request) models.ActorContext {
	actor := s.actorFromRequest(r)
	if actor.PersonID == uuid.Nil {
		if pidStr := r.URL.Query().Get("person_id"); pidStr != "" && (actor.Role == models.RoleCHRO || actor.Role == models.RoleAdmin) {
			if pid, err := uuid.Parse(pidStr); err == nil {
				actor.PersonID = pid
			}
		}
		if actor.PersonID == uuid.Nil {
			actor.PersonID = actor.ActorID
		}
	}
	return actor
}

func (s *Server) handleDeliverNoticeAPI(w http.ResponseWriter, r *http.Request) {
	actor := s.actorFromRequest(r)
	personID, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid person id"})
		return
	}
	if err := s.emp.DeliverNotice(r.Context(), actor, personID, time.Now().UTC()); err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "delivered", "clause": models.VerbatimNoticeClause})
}

func (s *Server) handleMePage(w http.ResponseWriter, r *http.Request) {
	actor := s.meActor(r)
	ev, err := s.emp.OwnEvidence(r.Context(), actor)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := s.templates.ExecuteTemplate(w, "me.html", map[string]any{
		"Watermark": models.SyntheticWatermark,
		"Person":    ev["person"],
		"Signals":   ev["signals"],
		"Readout":   ev["readout"],
		"ViewLog":   ev["view_log"],
	}); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func (s *Server) handleMeSignalsAPI(w http.ResponseWriter, r *http.Request) {
	actor := s.meActor(r)
	signals, err := s.store.ListSignalsByPerson(r.Context(), actor, actor.PersonID)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"signals": signals})
}

func (s *Server) handleMeReadoutAPI(w http.ResponseWriter, r *http.Request) {
	actor := s.meActor(r)
	ro, err := s.store.GetLatestReadout(r.Context(), actor, actor.PersonID)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ro)
}

func (s *Server) handleMeEvidenceAPI(w http.ResponseWriter, r *http.Request) {
	actor := s.meActor(r)
	ev, err := s.emp.OwnEvidence(r.Context(), actor)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ev)
}

func (s *Server) handleMeViewLogAPI(w http.ResponseWriter, r *http.Request) {
	actor := s.meActor(r)
	logs, err := s.emp.SubjectViewLog(r.Context(), actor)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"view_log": logs})
}

func (s *Server) handleAnnotateClaimAPI(w http.ResponseWriter, r *http.Request) {
	actor := s.meActor(r)
	claimID, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid claim id"})
		return
	}
	var req struct {
		Body string `json:"body"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid body"})
		return
	}
	if err := s.emp.AnnotateClaim(r.Context(), actor, claimID, req.Body); err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{"status": "annotated"})
}

func (s *Server) handleAnnotateClaimForm(w http.ResponseWriter, r *http.Request) {
	actor := s.meActor(r)
	claimID, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		http.Error(w, "invalid claim id", http.StatusBadRequest)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid form", http.StatusBadRequest)
		return
	}
	if err := s.emp.AnnotateClaim(r.Context(), actor, claimID, r.FormValue("body")); err != nil {
		writeDomainError(w, err)
		return
	}
	http.Redirect(w, r, "/me", http.StatusSeeOther)
}

func (s *Server) handleCompliancePage(w http.ResponseWriter, r *http.Request) {
	actor := s.actorFromRequest(r)
	pol, err := s.retention.GetPolicy(r.Context(), actor)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	holds, err := s.retention.ListHolds(r.Context(), actor)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := s.templates.ExecuteTemplate(w, "compliance.html", map[string]any{
		"Watermark": models.SyntheticWatermark,
		"Policy":    pol,
		"Holds":     holds,
		"Manifests": s.ingest.ConnectorManifests(),
	}); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func (s *Server) handleGetRetentionAPI(w http.ResponseWriter, r *http.Request) {
	actor := s.actorFromRequest(r)
	pol, err := s.retention.GetPolicy(r.Context(), actor)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, pol)
}

func (s *Server) handleUpdateRetentionAPI(w http.ResponseWriter, r *http.Request) {
	actor := s.actorFromRequest(r)
	var req struct {
		RetentionDays int `json:"retention_days"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	if err := s.retention.SetRetentionDays(r.Context(), actor, req.RetentionDays, time.Now().UTC()); err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"retention_days": req.RetentionDays})
}

func (s *Server) handlePurgeRetentionAPI(w http.ResponseWriter, r *http.Request) {
	actor := s.actorFromRequest(r)
	purged, err := s.retention.RunRoutinePurge(r.Context(), actor, time.Now().UTC())
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"purged_count": purged})
}

func (s *Server) handleListHoldsAPI(w http.ResponseWriter, r *http.Request) {
	actor := s.actorFromRequest(r)
	holds, err := s.retention.ListHolds(r.Context(), actor)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"litigation_holds": holds})
}

func (s *Server) handleCreateHoldAPI(w http.ResponseWriter, r *http.Request) {
	actor := s.actorFromRequest(r)
	var req struct {
		ScopeType string     `json:"scope_type"`
		PersonID  *uuid.UUID `json:"person_id,omitempty"`
		Reason    string     `json:"reason"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid JSON"})
		return
	}
	hold, err := s.retention.CreateHold(r.Context(), actor, req.ScopeType, req.PersonID, req.Reason, time.Now().UTC())
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, hold)
}

func (s *Server) handleReleaseHoldAPI(w http.ResponseWriter, r *http.Request) {
	actor := s.actorFromRequest(r)
	holdID, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid hold id"})
		return
	}
	if err := s.retention.ReleaseHold(r.Context(), actor, holdID, time.Now().UTC()); err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "released"})
}

func (s *Server) handleDisconnectSourceAPI(w http.ResponseWriter, r *http.Request) {
	actor := s.actorFromRequest(r)
	src := models.SourceName(r.PathValue("source"))
	removed, err := s.retention.DisconnectSource(r.Context(), actor, src, time.Now().UTC())
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"source": src, "removed_signals": removed})
}

func (s *Server) handleDepartPersonAPI(w http.ResponseWriter, r *http.Request) {
	actor := s.actorFromRequest(r)
	personID, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid person id"})
		return
	}
	if err := s.retention.MarkDeparted(r.Context(), actor, personID, time.Now().UTC()); err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "departed"})
}

func (s *Server) handleDeletePersonAPI(w http.ResponseWriter, r *http.Request) {
	actor := s.actorFromRequest(r)
	personID, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid person id"})
		return
	}
	if err := s.retention.DeletePerson(r.Context(), actor, personID, time.Now().UTC()); err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *Server) handleIdentitiesPage(w http.ResponseWriter, r *http.Request) {
	actor := s.actorFromRequest(r)
	idents, err := s.identity.List(r.Context(), actor)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	data := map[string]any{
		"Watermark":  models.SyntheticWatermark,
		"Actor":      actor,
		"Identities": idents,
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := s.templates.ExecuteTemplate(w, "identities.html", data); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func (s *Server) handleListIdentities(w http.ResponseWriter, r *http.Request) {
	actor := s.actorFromRequest(r)
	idents, err := s.identity.List(r.Context(), actor)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"identities": idents})
}

func (s *Server) handleIdentityConfirmForm(w http.ResponseWriter, r *http.Request) {
	actor := s.actorFromRequest(r)
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		http.Error(w, "invalid identity id", http.StatusBadRequest)
		return
	}
	if err := s.identity.Confirm(r.Context(), actor, id, time.Now().UTC()); err != nil {
		writeDomainError(w, err)
		return
	}
	http.Redirect(w, r, "/admin/identities", http.StatusSeeOther)
}

func (s *Server) handleIdentityConfirmAPI(w http.ResponseWriter, r *http.Request) {
	actor := s.actorFromRequest(r)
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid identity id"})
		return
	}
	if err := s.identity.Confirm(r.Context(), actor, id, time.Now().UTC()); err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "confirmed"})
}

func (s *Server) handleIdentityCorrectAPI(w http.ResponseWriter, r *http.Request) {
	actor := s.actorFromRequest(r)
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid identity id"})
		return
	}
	var req struct {
		PersonID uuid.UUID `json:"person_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.PersonID == uuid.Nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "person_id required"})
		return
	}
	if err := s.identity.Correct(r.Context(), actor, id, req.PersonID, time.Now().UTC()); err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "confirmed"})
}

func (s *Server) handleSourcesPage(w http.ResponseWriter, r *http.Request) {
	actor := s.actorFromRequest(r)
	configs, err := s.store.ListSourceConfigs(r.Context(), actor)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	data := map[string]any{
		"Watermark": models.SyntheticWatermark,
		"Actor":     actor,
		"Manifests": s.ingest.ConnectorManifests(),
		"Configs":   configs,
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := s.templates.ExecuteTemplate(w, "sources.html", data); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func (s *Server) handleListSourcesAPI(w http.ResponseWriter, r *http.Request) {
	actor := s.actorFromRequest(r)
	configs, err := s.store.ListSourceConfigs(r.Context(), actor)
	if err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"manifests": s.ingest.ConnectorManifests(),
		"configs":   configs,
	})
}

func (s *Server) handleUpdateSourceScopesAPI(w http.ResponseWriter, r *http.Request) {
	actor := s.actorFromRequest(r)
	if actor.Role != models.RoleCHRO && actor.Role != models.RoleAdmin {
		writeDomainError(w, models.ErrForbidden)
		return
	}
	src := models.SourceName(r.PathValue("source"))
	var req struct {
		Enabled       bool     `json:"enabled"`
		AllowedScopes []string `json:"allowed_scopes"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid payload"})
		return
	}
	cfg := models.SourceConfig{
		Source:        src,
		Enabled:       req.Enabled,
		AllowedScopes: req.AllowedScopes,
		UpdatedAt:     time.Now().UTC(),
	}
	if err := s.store.UpsertSourceConfig(r.Context(), actor, cfg); err != nil {
		writeDomainError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, cfg)
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	if err := enc.Encode(payload); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func writeDomainError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, models.ErrNotFound):
		writeJSON(w, http.StatusNotFound, map[string]string{"error": err.Error()})
	case errors.Is(err, models.ErrForbidden), errors.Is(err, models.ErrPolicyRefusal):
		writeJSON(w, http.StatusForbidden, map[string]string{"error": err.Error()})
	case errors.Is(err, models.ErrInvalidInput), errors.Is(err, models.ErrUnreviewedRoster),
		errors.Is(err, models.ErrNoticeRequired), errors.Is(err, models.ErrDepartedStaff),
		errors.Is(err, models.ErrRetentionIncrease), errors.Is(err, models.ErrDataBoundary):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
	default:
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
	}
}
