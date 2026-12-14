package httpadapter

import (
	"embed"
	"encoding/json"
	"errors"
	"html/template"
	"net/http"
	"strings"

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
	templates *template.Template
	mux       *http.ServeMux
}

func NewServer(store ports.Store, ingest *services.IngestService) *Server {
	tmpl := template.Must(template.ParseFS(templateFS, "templates/*.html"))
	s := &Server{
		store:     store,
		ingest:    ingest,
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
	s.mux.HandleFunc("GET /", s.handleHome)
	s.mux.HandleFunc("GET /persons/{id}", s.handlePersonPage)
	s.mux.HandleFunc("GET /api/v1/persons", s.handleListPersons)
	s.mux.HandleFunc("GET /api/v1/persons/{id}/signals", s.handlePersonSignals)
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
	data := map[string]any{
		"Watermark": models.SyntheticWatermark,
		"Actor":     actor,
		"Person":    person,
		"Signals":   signals,
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := s.templates.ExecuteTemplate(w, "person.html", data); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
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
