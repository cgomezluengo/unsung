package slack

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
		Source:      models.SourceSlack,
		DisplayName: "Slack (Public-Channels-Only Fixtures)",
		ReadOnly:    true,
		Boundary:    "Hard data boundary: DMs and private channels (im:*, mpim:*, groups:*) are never requested and never ingestible.",
		Scopes: []models.ScopeDoc{
			{Scope: "channels:history", Description: "Read messages in admin-scoped public channels only", ReadOnly: true},
			{Scope: "channels:read", Description: "List public channel names for admin scoping", ReadOnly: true},
		},
	}
}

type fixturePayload struct {
	Messages []messageFixture `json:"messages"`
}

type messageFixture struct {
	ID          string    `json:"id"`
	Channel     string    `json:"channel"`
	ChannelType string    `json:"channel_type"`
	User        string    `json:"user"`
	FeatureKey  string    `json:"feature_key"`
	Text        string    `json:"text"`
	URL         string    `json:"url"`
	TS          time.Time `json:"ts"`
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
		return ports.IngestOutput{}, fmt.Errorf("%w: parse slack fixtures: %v", models.ErrInvalidInput, err)
	}
	if retentionDays <= 0 {
		retentionDays = models.DefaultRetentionDays
	}

	allowed := make(map[string]bool)
	for _, ch := range cfg.AllowedScopes {
		allowed[strings.ToLower(strings.TrimSpace(ch))] = true
	}

	var out ports.IngestOutput
	for _, msg := range payload.Messages {
		if msg.ChannelType != "public_channel" {
			return ports.IngestOutput{}, fmt.Errorf("%w: rejected channel_type=%q", models.ErrDataBoundary, msg.ChannelType)
		}
		if len(allowed) > 0 && !allowed[strings.ToLower(strings.TrimSpace(msg.Channel))] {
			continue
		}
		extID := "slack-" + msg.ID
		if strings.TrimSpace(msg.ID) == "" || strings.TrimSpace(msg.URL) == "" || strings.TrimSpace(msg.Text) == "" {
			out.Errors = append(out.Errors, ports.IngestError{ExternalID: extID, Reason: "malformed slack message fixture"})
			continue
		}
		person, err := resolver(models.SourceSlack, msg.User)
		if err != nil {
			out.Errors = append(out.Errors, ports.IngestError{ExternalID: extID, Reason: fmt.Sprintf("resolve slack user %q: %v", msg.User, err)})
			continue
		}
		if person == nil {
			continue
		}
		occ := msg.TS.UTC()
		out.Signals = append(out.Signals, models.Signal{
			ID:         uuid.New(),
			PersonID:   &person.ID,
			TeamID:     person.TeamID,
			Source:     models.SourceSlack,
			SignalType: models.SignalSlackMessage,
			ExternalID: extID,
			SourceRef:  msg.URL,
			Summary:    fmt.Sprintf("[%s] %s", msg.Channel, strings.TrimSpace(msg.Text)),
			FeatureKey: strings.TrimSpace(msg.FeatureKey),
			Metadata: map[string]any{
				"channel":      msg.Channel,
				"channel_type": msg.ChannelType,
			},
			OccurredAt:     occ,
			RetentionUntil: occ.Add(time.Duration(retentionDays) * 24 * time.Hour),
		})
	}
	return out, nil
}
