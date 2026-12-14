package jira_test

import (
	"context"
	"testing"

	"github.com/cgomezluengo/unsung/internal/adapters/connectors/jira"
	"github.com/cgomezluengo/unsung/internal/models"
	"github.com/google/uuid"
)

func TestJiraConnectorScopingHygieneAndLabelsProxy(t *testing.T) {
	c := jira.NewConnector()
	if !c.Manifest().ReadOnly || c.Manifest().Source != models.SourceJira {
		t.Fatalf("expected read-only jira manifest")
	}

	anaID := uuid.MustParse("11111111-1111-1111-1111-111111111101")
	betoID := uuid.MustParse("11111111-1111-1111-1111-111111111102")
	resolver := func(_ models.SourceName, extID string) (*models.Person, error) {
		switch extID {
		case "jira-ana":
			return &models.Person{ID: anaID, TeamID: "core-platform"}, nil
		case "jira-beto":
			return &models.Person{ID: betoID, TeamID: "core-platform"}, nil
		default:
			return nil, models.ErrNotFound
		}
	}

	raw := []byte(`{
		"issues": [
			{
				"key": "EXP-200",
				"project": "CORE",
				"type": "Epic",
				"title": "Export performance overhaul",
				"assignee": "jira-ana",
				"labels": ["customer-request"],
				"url": "https://jira.acme.example/browse/EXP-200",
				"updated_at": "2026-06-03T10:00:00Z",
				"bulk_closed": false
			},
			{
				"key": "LEGACY-11",
				"project": "LEGACY",
				"type": "Task",
				"title": "Bulk archive A",
				"assignee": "jira-beto",
				"url": "https://jira.acme.example/browse/LEGACY-11",
				"updated_at": "2026-06-04T08:00:00Z",
				"bulk_closed": true
			},
			{
				"key": "LEGACY-12",
				"project": "LEGACY",
				"type": "Task",
				"title": "Bulk archive B",
				"assignee": "",
				"url": "https://jira.acme.example/browse/LEGACY-12",
				"updated_at": "2026-06-04T08:01:00Z",
				"bulk_closed": true
			},
			{
				"key": "SECRET-1",
				"project": "SECRET",
				"type": "Task",
				"title": "Excluded project",
				"assignee": "jira-ana",
				"url": "https://jira.acme.example/browse/SECRET-1",
				"updated_at": "2026-06-04T09:00:00Z",
				"bulk_closed": false
			}
		]
	}`)

	cfg := models.SourceConfig{
		Source:        models.SourceJira,
		Enabled:       true,
		AllowedScopes: []string{"CORE", "LEGACY"},
	}

	out, err := c.IngestFixtures(context.Background(), raw, cfg, resolver, 365)
	if err != nil {
		t.Fatalf("IngestFixtures: %v", err)
	}

	var foundCore, foundCustomerProxy, foundLegacyDemoted, foundSecret bool
	for _, sig := range out.Signals {
		if sig.ExternalID == "jira-EXP-200" {
			foundCore = true
		}
		if sig.ExternalID == "jira-customer-proxy-EXP-200" && sig.PersonID == nil && sig.SignalType == models.SignalCustomerEscalation {
			foundCustomerProxy = true
		}
		if sig.ExternalID == "jira-LEGACY-11" {
			if ctxOnly, _ := sig.Metadata["context_only"].(bool); ctxOnly {
				foundLegacyDemoted = true
			}
		}
		if sig.ExternalID == "jira-SECRET-1" {
			foundSecret = true
		}
	}
	if !foundCore || !foundCustomerProxy || !foundLegacyDemoted || foundSecret {
		t.Fatalf("unexpected jira ingest results: core=%v proxy=%v demoted=%v secret=%v", foundCore, foundCustomerProxy, foundLegacyDemoted, foundSecret)
	}
}
