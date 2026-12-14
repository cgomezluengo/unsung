package jira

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
		Source:      models.SourceJira,
		DisplayName: "Jira (Read-Only Fixtures)",
		ReadOnly:    true,
		Boundary:    "Scoped Jira projects only; poor-hygiene projects (bulk-closes / missing assignees) are demoted to context-only.",
		Scopes: []models.ScopeDoc{
			{Scope: "read:jira-work", Description: "Read issues, epics, labels, and status history in scoped projects", ReadOnly: true},
			{Scope: "read:jira-user", Description: "Resolve Jira account IDs for roster matching", ReadOnly: true},
		},
	}
}

type fixturePayload struct {
	Issues []issueFixture `json:"issues"`
}

type issueFixture struct {
	Key               string     `json:"key"`
	Project           string     `json:"project"`
	Type              string     `json:"type"`
	Title             string     `json:"title"`
	Assignee          string     `json:"assignee"`
	Labels            []string   `json:"labels"`
	KnownInternallyAt *time.Time `json:"known_internally_at,omitempty"`
	URL               string     `json:"url"`
	UpdatedAt         time.Time  `json:"updated_at"`
	BulkClosed        bool       `json:"bulk_closed"`
}

func (c *Connector) IngestFixtures(
	_ context.Context,
	raw []byte,
	cfg models.SourceConfig,
	resolver func(source models.SourceName, externalID string) (*models.Person, error),
	retentionDays int,
) (ports.IngestOutput, error) {
	var payload fixturePayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return ports.IngestOutput{}, fmt.Errorf("%w: parse jira fixtures: %v", models.ErrInvalidInput, err)
	}
	if retentionDays <= 0 {
		retentionDays = models.DefaultRetentionDays
	}

	allowed := make(map[string]bool)
	for _, s := range cfg.AllowedScopes {
		allowed[strings.ToUpper(strings.TrimSpace(s))] = true
	}
	demoted := computePoorHygieneProjects(payload.Issues)
	for _, p := range cfg.DemotedContextOnly {
		demoted[strings.ToUpper(strings.TrimSpace(p))] = true
	}

	var out ports.IngestOutput
	for _, iss := range payload.Issues {
		proj := strings.ToUpper(strings.TrimSpace(iss.Project))
		if len(allowed) > 0 && !allowed[proj] {
			continue
		}
		extID := "jira-" + iss.Key
		if strings.TrimSpace(iss.Key) == "" || strings.TrimSpace(iss.URL) == "" || strings.TrimSpace(iss.Title) == "" {
			out.Errors = append(out.Errors, ports.IngestError{ExternalID: extID, Reason: "malformed jira issue fixture"})
			continue
		}
		var personID *uuid.UUID
		teamID := ""
		if strings.TrimSpace(iss.Assignee) != "" {
			p, err := resolver(models.SourceJira, iss.Assignee)
			if err != nil {
				out.Errors = append(out.Errors, ports.IngestError{ExternalID: extID, Reason: fmt.Sprintf("resolve assignee %q: %v", iss.Assignee, err)})
				continue
			}
			if p != nil {
				personID = &p.ID
				teamID = p.TeamID
			}
		}

		sigType := models.SignalJiraIssue
		if strings.EqualFold(iss.Type, "Epic") {
			sigType = models.SignalJiraEpic
		}
		occ := iss.UpdatedAt.UTC()
		contextOnly := demoted[proj]
		meta := map[string]any{
			"project":      proj,
			"issue_type":   iss.Type,
			"labels":       iss.Labels,
			"context_only": contextOnly,
		}
		if iss.KnownInternallyAt != nil {
			meta["known_internally_at"] = iss.KnownInternallyAt.UTC().Format(time.RFC3339)
		}
		out.Signals = append(out.Signals, models.Signal{
			ID:             uuid.New(),
			PersonID:       personID,
			TeamID:         teamID,
			Source:         models.SourceJira,
			SignalType:     sigType,
			ExternalID:     extID,
			SourceRef:      iss.URL,
			Summary:        fmt.Sprintf("%s (%s): %s", iss.Key, iss.Type, iss.Title),
			FeatureKey:     iss.Key,
			Metadata:       meta,
			OccurredAt:     occ,
			RetentionUntil: occ.Add(time.Duration(retentionDays) * 24 * time.Hour),
		})

		// Issue 12 Stage 1 proxy: customer-request / escalation / p0 / p1 labels emit customer signal attached to feature_key (PersonID: nil)
		if !contextOnly && hasCustomerProxyLabel(iss.Labels) {
			out.Signals = append(out.Signals, models.Signal{
				ID:             uuid.New(),
				PersonID:       nil,
				TeamID:         "",
				Source:         models.SourceJira,
				SignalType:     models.SignalCustomerEscalation,
				ExternalID:     "jira-customer-proxy-" + iss.Key,
				SourceRef:      iss.URL,
				Summary:        fmt.Sprintf("Customer priority proxy (%s) on %s: %s", strings.Join(iss.Labels, ", "), iss.Key, iss.Title),
				FeatureKey:     iss.Key,
				Metadata:       map[string]any{"proxy_source": "jira_labels", "labels": iss.Labels},
				OccurredAt:     occ,
				RetentionUntil: occ.Add(time.Duration(retentionDays) * 24 * time.Hour),
			})
		}
	}
	return out, nil
}

func computePoorHygieneProjects(issues []issueFixture) map[string]bool {
	type stats struct {
		total      int
		bulkClosed int
		unassigned int
	}
	byProj := make(map[string]*stats)
	for _, iss := range issues {
		p := strings.ToUpper(strings.TrimSpace(iss.Project))
		st, ok := byProj[p]
		if !ok {
			st = &stats{}
			byProj[p] = st
		}
		st.total++
		if iss.BulkClosed {
			st.bulkClosed++
		}
		if strings.TrimSpace(iss.Assignee) == "" {
			st.unassigned++
		}
	}
	demoted := make(map[string]bool)
	for p, st := range byProj {
		if st.total == 0 {
			continue
		}
		if st.bulkClosed*2 >= st.total || st.unassigned*5 >= st.total*2 {
			demoted[p] = true
		}
	}
	return demoted
}

func hasCustomerProxyLabel(labels []string) bool {
	for _, l := range labels {
		switch strings.ToLower(strings.TrimSpace(l)) {
		case "customer-request", "escalation", "p0", "p1":
			return true
		}
	}
	return false
}
