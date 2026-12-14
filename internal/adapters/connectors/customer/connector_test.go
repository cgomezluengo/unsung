package customer_test

import (
	"context"
	"testing"

	"github.com/cgomezluengo/unsung/internal/adapters/connectors/customer"
	"github.com/cgomezluengo/unsung/internal/models"
)

func TestCustomerSignalsAttachToFeaturesNeverPersons(t *testing.T) {
	c := customer.NewConnector()
	m := c.Manifest()
	if !m.ReadOnly || m.Source != models.SourceCustomer {
		t.Fatalf("expected read-only customer manifest")
	}

	raw := []byte(`{
		"tool": "zendesk",
		"records": [
			{
				"id": "cust-501",
				"kind": "customer_feedback",
				"feature_key": "EXP-200",
				"quote": "Exports used to time out; now they're instant — huge for us.",
				"url": "https://support.acme.example/tickets/501",
				"created_at": "2026-06-06T12:00:00Z"
			},
			{
				"id": "cust-502",
				"kind": "customer_bug",
				"feature_key": "EXP-210",
				"known_internally_at": "2026-06-02T09:00:00Z",
				"quote": "Customer hit duplicate billing webhook retry.",
				"url": "https://support.acme.example/tickets/502",
				"created_at": "2026-06-07T15:00:00Z"
			}
		]
	}`)

	out, err := c.IngestFixtures(context.Background(), raw, models.SourceConfig{Source: models.SourceCustomer, Enabled: true}, nil, 365)
	if err != nil {
		t.Fatalf("IngestFixtures: %v", err)
	}
	if len(out.Signals) != 2 {
		t.Fatalf("expected 2 customer signals, got %d", len(out.Signals))
	}
	for _, sig := range out.Signals {
		if sig.PersonID != nil {
			t.Fatalf("customer signal %s must NEVER attach to a Person", sig.ExternalID)
		}
		if sig.FeatureKey == "" {
			t.Fatalf("customer signal %s must carry FeatureKey", sig.ExternalID)
		}
	}
}
