package customer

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

type Connector struct{}

func NewConnector() *Connector {
	return &Connector{}
}

func (c *Connector) Manifest() models.ConnectorManifest {
	return models.ConnectorManifest{
		Source:      models.SourceCustomer,
		DisplayName: "Customer Feedback (Read-Only Fixtures)",
		ReadOnly:    true,
		Boundary:    "Customer feedback, escalations, and reported bugs attach strictly to features/work — never to a Person.",
		Scopes: []models.ScopeDoc{
			{Scope: "tickets:read", Description: "Read customer support tickets and escalations linked to feature keys", ReadOnly: true},
			{Scope: "feedback:read", Description: "Read customer praise and reported bug excerpts with deep links", ReadOnly: true},
		},
	}
}

type fixturePayload struct {
	Tool    string           `json:"tool"`
	Records []recordFixture  `json:"records"`
}

type recordFixture struct {
	ID                string     `json:"id"`
	Kind              string     `json:"kind"`
	FeatureKey        string     `json:"feature_key"`
	KnownInternallyAt *time.Time `json:"known_internally_at,omitempty"`
	Quote             string     `json:"quote"`
	URL               string     `json:"url"`
	CreatedAt         time.Time  `json:"created_at"`
}

func (c *Connector) IngestFixtures(
	_ context.Context,
	raw []byte,
	_ models.SourceConfig,
	_ func(source models.SourceName, externalID string) (*models.Person, error),
	retentionDays int,
) (ports.IngestOutput, error) {
	var payload fixturePayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return ports.IngestOutput{}, fmt.Errorf("%w: parse customer fixtures: %v", models.ErrInvalidInput, err)
	}
	if retentionDays <= 0 {
		retentionDays = models.DefaultRetentionDays
	}

	var out ports.IngestOutput
	for _, rec := range payload.Records {
		extID := "customer-" + rec.ID
		if strings.TrimSpace(rec.ID) == "" || strings.TrimSpace(rec.FeatureKey) == "" || strings.TrimSpace(rec.Quote) == "" || strings.TrimSpace(rec.URL) == "" {
			out.Errors = append(out.Errors, ports.IngestError{ExternalID: extID, Reason: "malformed customer record fixture"})
			continue
		}
		sigType := models.SignalCustomerFeedback
		switch rec.Kind {
		case "customer_escalation":
			sigType = models.SignalCustomerEscalation
		case "customer_bug":
			sigType = models.SignalCustomerBug
		}
		occ := rec.CreatedAt.UTC()
		meta := map[string]any{
			"tool": payload.Tool,
		}
		if rec.KnownInternallyAt != nil {
			meta["known_internally_at"] = rec.KnownInternallyAt.UTC().Format(time.RFC3339)
		}
		out.Signals = append(out.Signals, models.Signal{
			ID:             uuid.New(),
			PersonID:       nil, // Customer signals NEVER map to a Person
			TeamID:         "",
			Source:         models.SourceCustomer,
			SignalType:     sigType,
			ExternalID:     extID,
			SourceRef:      rec.URL,
			Summary:        strings.TrimSpace(rec.Quote),
			FeatureKey:     strings.TrimSpace(rec.FeatureKey),
			Metadata:       meta,
			OccurredAt:     occ,
			RetentionUntil: occ.Add(time.Duration(retentionDays) * 24 * time.Hour),
		})
	}
	return out, nil
}
