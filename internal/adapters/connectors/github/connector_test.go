package github_test

import (
	"context"
	"strings"
	"testing"

	"github.com/cgomezluengo/unsung/internal/adapters/connectors/github"
	"github.com/cgomezluengo/unsung/internal/models"
	"github.com/google/uuid"
)

func TestGitHubManifestIsStrictlyReadOnly(t *testing.T) {
	c := github.NewConnector()
	m := c.Manifest()
	if !m.ReadOnly || m.Source != models.SourceGitHub {
		t.Fatalf("expected read-only github manifest, got %+v", m)
	}
	expected := []string{"pull_requests:read", "metadata:read", "contents:read"}
	if len(m.Scopes) != len(expected) {
		t.Fatalf("expected %d scopes, got %d", len(expected), len(m.Scopes))
	}
	for i, s := range m.Scopes {
		if s.Scope != expected[i] || !s.ReadOnly {
			t.Fatalf("unexpected scope %+v (want %s read_only=true)", s, expected[i])
		}
		if strings.Contains(s.Scope, "write") || strings.Contains(s.Scope, "admin") {
			t.Fatalf("write/admin scope forbidden: %s", s.Scope)
		}
	}
}

func TestGitHubConnectorNormalizesAndParsesCoAuthorsAndErrors(t *testing.T) {
	c := github.NewConnector()
	anaID := uuid.MustParse("11111111-1111-1111-1111-111111111101")
	betoID := uuid.MustParse("11111111-1111-1111-1111-111111111102")
	carlaID := uuid.MustParse("11111111-1111-1111-1111-111111111103")
	priyaID := uuid.MustParse("11111111-1111-1111-1111-111111111104")

	people := map[string]*models.Person{
		"ana-m":   {ID: anaID, DisplayName: "Ana Morales", TeamID: "core-platform"},
		"beto-s":  {ID: betoID, DisplayName: "Beto Silva", TeamID: "core-platform"},
		"carla-v": {ID: carlaID, DisplayName: "Carla Vega", TeamID: "core-platform"},
		"priya-m": {ID: priyaID, DisplayName: "Priya Mehta", TeamID: "core-platform"},
	}
	resolver := func(_ models.SourceName, extID string) (*models.Person, error) {
		p, ok := people[extID]
		if !ok {
			return nil, models.ErrNotFound
		}
		return p, nil
	}

	raw := []byte(`{
		"repository": "acme-robotics/core",
		"pull_requests": [
			{
				"number": 812,
				"title": "EXP-200: Stream CSV exports",
				"body": "Fixes timeout.\n\nCo-authored-by: Beto Silva <beto-s>",
				"author": "ana-m",
				"feature_key": "EXP-200",
				"url": "https://github.com/acme-robotics/core/pull/812",
				"created_at": "2026-06-03T11:00:00Z"
			},
			{
				"number": 999,
				"title": "",
				"author": "ana-m",
				"url": ""
			}
		],
		"reviews": [
			{
				"id": "rev-1",
				"pr_number": 812,
				"reviewer": "carla-v",
				"feature_key": "EXP-200",
				"state": "COMMENTED",
				"body": "Detailed edge case review about context cancellation and buffer leaks.",
				"url": "https://github.com/acme-robotics/core/pull/812#rev1",
				"submitted_at": "2026-06-03T16:00:00Z"
			},
			{
				"id": "rev-2",
				"pr_number": 812,
				"reviewer": "priya-m",
				"feature_key": "EXP-200",
				"state": "APPROVED",
				"body": "LGTM",
				"url": "https://github.com/acme-robotics/core/pull/812#rev2",
				"submitted_at": "2026-06-03T17:00:00Z"
			}
		],
		"review_comments": [
			{
				"id": "rc-1",
				"pr_number": 812,
				"author": "carla-v",
				"feature_key": "EXP-200",
				"body": "Extract helper for streamReader backpressure bounds.",
				"url": "https://github.com/acme-robotics/core/pull/812#rc1",
				"created_at": "2026-06-03T16:05:00Z"
			}
		]
	}`)

	out, err := c.IngestFixtures(context.Background(), raw, models.SourceConfig{Source: models.SourceGitHub, Enabled: true}, resolver, 365)
	if err != nil {
		t.Fatalf("IngestFixtures error: %v", err)
	}
	if len(out.Errors) != 1 {
		t.Fatalf("expected 1 reported partial error for malformed PR 999, got %+v", out.Errors)
	}
	if len(out.Signals) < 4 {
		t.Fatalf("expected PR + co-author + 2 reviews + 1 comment signals, got %d", len(out.Signals))
	}

	var foundPR, foundCoAuthor, foundSubstantive, foundNonSubstantive bool
	for _, sig := range out.Signals {
		if sig.ExternalID == "gh-pr-812" {
			foundPR = true
			coAuthors, ok := sig.Metadata["co_authors"].([]string)
			if !ok || len(coAuthors) != 1 || coAuthors[0] != "Beto Silva <beto-s>" {
				t.Fatalf("expected co_authors trailer preserved on PR signal, got %#v", sig.Metadata)
			}
		}
		if sig.ExternalID == "gh-pr-812-coauthor-beto-s" && sig.SignalType == models.SignalPRCoAuthored {
			foundCoAuthor = true
		}
		if sig.ExternalID == "gh-rev-rev-1" {
			if sub, _ := sig.Metadata["substantive_review"].(bool); sub {
				foundSubstantive = true
			}
		}
		if sig.ExternalID == "gh-rev-rev-2" {
			if sub, _ := sig.Metadata["substantive_review"].(bool); !sub {
				foundNonSubstantive = true
			}
		}
	}
	if !foundPR || !foundCoAuthor || !foundSubstantive || !foundNonSubstantive {
		t.Fatalf("missing expected normalized signals: pr=%v coauthor=%v sub=%v nonSub=%v", foundPR, foundCoAuthor, foundSubstantive, foundNonSubstantive)
	}
}
