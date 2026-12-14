package slack_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/cgomezluengo/unsung/internal/adapters/connectors/slack"
	"github.com/cgomezluengo/unsung/internal/models"
	"github.com/google/uuid"
)

func TestSlackManifestStructurallyForbidsDMsAndPrivateChannels(t *testing.T) {
	c := slack.NewConnector()
	m := c.Manifest()
	if !m.ReadOnly || m.Source != models.SourceSlack {
		t.Fatalf("expected read-only slack manifest")
	}
	forbidden := []string{"im:history", "mpim:history", "groups:history", "im:read", "mpim:read", "groups:read"}
	for _, s := range m.Scopes {
		for _, f := range forbidden {
			if strings.Contains(s.Scope, f) {
				t.Fatalf("forbidden DM/private scope present in manifest: %s", s.Scope)
			}
		}
		if !s.ReadOnly {
			t.Fatalf("scope must be read-only: %+v", s)
		}
	}
	if len(m.Scopes) != 2 || m.Scopes[0].Scope != "channels:history" || m.Scopes[1].Scope != "channels:read" {
		t.Fatalf("expected strictly public-only channels scopes, got %+v", m.Scopes)
	}
}

func TestSlackConnectorRejectsDMsAndPrivateChannelsAndRespectsChannelScoping(t *testing.T) {
	c := slack.NewConnector()
	anaID := uuid.MustParse("11111111-1111-1111-1111-111111111101")
	resolver := func(_ models.SourceName, extID string) (*models.Person, error) {
		if extID == "U_ANA" {
			return &models.Person{ID: anaID, TeamID: "core-platform"}, nil
		}
		return nil, models.ErrNotFound
	}
	cfg := models.SourceConfig{
		Source:        models.SourceSlack,
		Enabled:       true,
		AllowedScopes: []string{"#engineering"},
	}

	// Hard rejection on DM / private channel
	dmRaw := []byte(`{"messages":[{"id":"dm1","channel":"DM","channel_type":"im","user":"U_ANA","text":"private dm","url":"https://slack/1","ts":"2026-06-03T09:00:00Z"}]}`)
	if _, err := c.IngestFixtures(context.Background(), dmRaw, cfg, resolver, 365); !errors.Is(err, models.ErrDataBoundary) {
		t.Fatalf("expected ErrDataBoundary for DM, got %v", err)
	}

	privRaw := []byte(`{"messages":[{"id":"p1","channel":"#exec-private","channel_type":"private_channel","user":"U_ANA","text":"private","url":"https://slack/2","ts":"2026-06-03T09:00:00Z"}]}`)
	if _, err := c.IngestFixtures(context.Background(), privRaw, cfg, resolver, 365); !errors.Is(err, models.ErrDataBoundary) {
		t.Fatalf("expected ErrDataBoundary for private_channel, got %v", err)
	}

	// Public channel scoping excludes out-of-scope #random
	pubRaw := []byte(`{"messages":[
		{"id":"m1","channel":"#engineering","channel_type":"public_channel","user":"U_ANA","feature_key":"EXP-200","text":"Shipped stream fix","url":"https://slack/3","ts":"2026-06-03T09:00:00Z"},
		{"id":"m2","channel":"#random","channel_type":"public_channel","user":"U_ANA","text":"Coffee?","url":"https://slack/4","ts":"2026-06-03T10:00:00Z"}
	]}`)
	out, err := c.IngestFixtures(context.Background(), pubRaw, cfg, resolver, 365)
	if err != nil {
		t.Fatalf("IngestFixtures public: %v", err)
	}
	if len(out.Signals) != 1 || out.Signals[0].ExternalID != "slack-m1" {
		t.Fatalf("expected only #engineering signal, got %+v", out.Signals)
	}
}
