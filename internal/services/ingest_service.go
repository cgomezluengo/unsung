package services

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/cgomezluengo/unsung/internal/models"
	"github.com/cgomezluengo/unsung/internal/ports"
	"github.com/google/uuid"
)

type IngestResult struct {
	Stored int                 `json:"stored"`
	Errors []ports.IngestError `json:"errors,omitempty"`
}

type IngestService struct {
	store         ports.Store
	retentionDays int
	connectors    map[models.SourceName]ports.Connector
}

func NewIngestService(store ports.Store, retentionDays int) *IngestService {
	if retentionDays <= 0 || retentionDays > models.DefaultRetentionDays {
		retentionDays = models.DefaultRetentionDays
	}
	return &IngestService{
		store:         store,
		retentionDays: retentionDays,
		connectors:    make(map[models.SourceName]ports.Connector),
	}
}

func (s *IngestService) RegisterConnector(c ports.Connector) {
	m := c.Manifest()
	s.connectors[m.Source] = c
}

func (s *IngestService) ConnectorManifests() []models.ConnectorManifest {
	out := make([]models.ConnectorManifest, 0, len(s.connectors))
	for _, c := range s.connectors {
		out = append(out, c.Manifest())
	}
	return out
}

type seedPayload struct {
	Signals []struct {
		PersonID   *uuid.UUID     `json:"person_id,omitempty"`
		Source     models.SourceName `json:"source"`
		SignalType models.SignalType `json:"signal_type"`
		ExternalID string         `json:"external_id"`
		SourceRef  string         `json:"source_ref"`
		Summary    string         `json:"summary"`
		FeatureKey string         `json:"feature_key"`
		OccurredAt time.Time      `json:"occurred_at"`
		Metadata   map[string]any `json:"metadata,omitempty"`
	} `json:"signals"`
}

func (s *IngestService) IngestSeedJSON(ctx context.Context, actor models.ActorContext, raw []byte) (IngestResult, error) {
	var payload seedPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return IngestResult{}, fmt.Errorf("%w: invalid seed JSON: %v", models.ErrInvalidInput, err)
	}
	var res IngestResult
	for _, item := range payload.Signals {
		sig := models.Signal{
			ID:         uuid.New(),
			PersonID:   item.PersonID,
			Source:     item.Source,
			SignalType: item.SignalType,
			ExternalID: item.ExternalID,
			SourceRef:  item.SourceRef,
			Summary:    strings.TrimSpace(item.Summary),
			FeatureKey: strings.TrimSpace(item.FeatureKey),
			Metadata:   item.Metadata,
			OccurredAt: item.OccurredAt.UTC(),
		}
		if err := s.saveValidatedSignal(ctx, actor, sig); err != nil {
			res.Errors = append(res.Errors, ports.IngestError{
				ExternalID: item.ExternalID,
				Reason:     err.Error(),
			})
			continue
		}
		res.Stored++
	}
	return res, nil
}

func (s *IngestService) IngestConnectorFixtures(ctx context.Context, actor models.ActorContext, source models.SourceName, raw []byte) (IngestResult, error) {
	conn, ok := s.connectors[source]
	if !ok {
		return IngestResult{}, fmt.Errorf("%w: unknown connector %s", models.ErrNotFound, source)
	}
	cfg, err := s.store.GetSourceConfig(ctx, actor, source)
	if err != nil {
		if err != models.ErrNotFound {
			return IngestResult{}, err
		}
		cfg = models.SourceConfig{
			Source:  source,
			Enabled: true,
		}
	}
	if !cfg.Enabled {
		return IngestResult{}, fmt.Errorf("%w: source %s is disabled", models.ErrForbidden, source)
	}

	resolver := func(src models.SourceName, extID string) (*models.Person, error) {
		ident, err := s.store.ResolveIdentity(ctx, actor, src, extID)
		if err != nil {
			return nil, err
		}
		if ident.Status == models.IdentityExcludedBot || ident.Status == models.IdentityExcludedShared {
			return nil, nil
		}
		if ident.Status == models.IdentityPendingReview || ident.PersonID == nil {
			return nil, models.ErrUnreviewedRoster
		}
		p, err := s.store.GetPerson(ctx, actor, *ident.PersonID)
		if err != nil {
			return nil, err
		}
		return &p, nil
	}

	out, err := conn.IngestFixtures(ctx, raw, cfg, resolver, s.retentionDays)
	if err != nil {
		return IngestResult{}, err
	}
	res := IngestResult{
		Errors: append([]ports.IngestError(nil), out.Errors...),
	}
	for _, sig := range out.Signals {
		if err := s.saveValidatedSignal(ctx, actor, sig); err != nil {
			res.Errors = append(res.Errors, ports.IngestError{
				ExternalID: sig.ExternalID,
				Reason:     err.Error(),
			})
			continue
		}
		res.Stored++
	}
	return res, nil
}

func (s *IngestService) saveValidatedSignal(ctx context.Context, actor models.ActorContext, sig models.Signal) error {
	if sig.ExternalID == "" || sig.SourceRef == "" || sig.Summary == "" {
		return fmt.Errorf("%w: signal missing external_id, source_ref, or summary", models.ErrInvalidInput)
	}
	if sig.SignalType.IsCustomerOutcomeSignal() {
		if sig.PersonID != nil {
			return fmt.Errorf("%w: customer signal cannot map to a Person", models.ErrInvalidInput)
		}
	} else if sig.PersonID != nil {
		p, err := s.store.GetPerson(ctx, actor, *sig.PersonID)
		if err != nil {
			return err
		}
		if p.NoticeDeliveredAt == nil || !strings.Contains(p.NoticeClause, models.VerbatimNoticeClause) {
			return models.ErrNoticeRequired
		}
		if p.Status == models.PersonDeparted {
			return models.ErrDepartedStaff
		}
		sig.TeamID = p.TeamID
	}

	if sig.OccurredAt.IsZero() {
		sig.OccurredAt = time.Now().UTC()
	}
	if sig.RetentionUntil.IsZero() {
		days := s.retentionDays
		if pol, err := s.store.GetRetentionPolicy(ctx, actor); err == nil && pol.RetentionDays > 0 {
			days = pol.RetentionDays
		}
		sig.RetentionUntil = sig.OccurredAt.Add(time.Duration(days) * 24 * time.Hour)
	}
	return s.store.SaveSignal(ctx, actor, sig)
}
