package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/cgomezluengo/unsung/internal/adapters/connectors/customer"
	"github.com/cgomezluengo/unsung/internal/adapters/connectors/github"
	"github.com/cgomezluengo/unsung/internal/adapters/connectors/jira"
	"github.com/cgomezluengo/unsung/internal/adapters/connectors/slack"
	httpadapter "github.com/cgomezluengo/unsung/internal/adapters/http"
	"github.com/cgomezluengo/unsung/internal/adapters/memory"
	"github.com/cgomezluengo/unsung/internal/adapters/postgres"
	"github.com/cgomezluengo/unsung/internal/models"
	"github.com/cgomezluengo/unsung/internal/ports"
	"github.com/cgomezluengo/unsung/internal/services"
	"github.com/google/uuid"
)

func main() {
	ctx := context.Background()
	port := envOrDefault("PORT", "8080")
	dbURL := os.Getenv("DATABASE_URL")
	migrationsDir := envOrDefault("MIGRATIONS_DIR", "migrations")
	fixtureMode := envOrDefault("FIXTURE_MODE", "true") == "true"
	fixtureDir := envOrDefault("FIXTURE_DIR", "fixtures/acme")

	var store ports.Store
	if dbURL != "" {
		pgStore, err := postgres.NewStore(ctx, dbURL)
		if err != nil {
			log.Fatalf("postgres init: %v", err)
		}
		defer pgStore.Close()
		if err := pgStore.ApplyMigrations(ctx, migrationsDir); err != nil {
			log.Fatalf("apply migrations: %v", err)
		}
		store = pgStore
	} else {
		store = memory.NewStore()
	}

	ingest := services.NewIngestService(store, models.DefaultRetentionDays)
	ingest.RegisterConnector(github.NewConnector())
	ingest.RegisterConnector(jira.NewConnector())
	ingest.RegisterConnector(slack.NewConnector())
	ingest.RegisterConnector(customer.NewConnector())
	if fixtureMode {
		if err := loadStartupFixtures(ctx, store, ingest, fixtureDir); err != nil {
			log.Fatalf("load startup fixtures: %v", err)
		}
	}

	srv := httpadapter.NewServer(store, ingest)
	log.Printf("unsung listening on :%s (fixture_mode=%v)", port, fixtureMode)
	if err := http.ListenAndServe(":"+port, srv); err != nil {
		log.Fatalf("http server: %v", err)
	}
}

type rosterFixture struct {
	Persons []struct {
		ID                uuid.UUID             `json:"id"`
		DisplayName       string                `json:"display_name"`
		Email             string                `json:"email"`
		Role              models.ActorRole      `json:"role"`
		TeamID            string                `json:"team_id"`
		EmploymentType    models.EmploymentType `json:"employment_type"`
		Status            models.PersonStatus   `json:"status"`
		DepartedAt        *time.Time            `json:"departed_at,omitempty"`
		NoticeDeliveredAt *time.Time            `json:"notice_delivered_at,omitempty"`
		NoticeClause      string                `json:"notice_clause"`
		Identities        []struct {
			Source       models.SourceName `json:"source"`
			ExternalID   string            `json:"external_id"`
			DisplayLabel string            `json:"display_label"`
		} `json:"identities"`
	} `json:"persons"`
	SpecialAccounts []struct {
		Source       models.SourceName `json:"source"`
		ExternalID   string            `json:"external_id"`
		DisplayLabel string            `json:"display_label"`
		Kind         string            `json:"kind"`
	} `json:"special_accounts"`
	AmbiguousIdentities []struct {
		Source             models.SourceName `json:"source"`
		ExternalID         string            `json:"external_id"`
		DisplayLabel       string            `json:"display_label"`
		CandidatePersonIDs []uuid.UUID       `json:"candidate_person_ids"`
	} `json:"ambiguous_identities"`
}

func loadStartupFixtures(ctx context.Context, store ports.Store, ingest *services.IngestService, dir string) error {
	sys := models.SystemActor()
	idSvc := services.NewIdentityService(store)
	rosterBytes, err := os.ReadFile(filepath.Join(dir, "roster.json"))
	if err != nil {
		return fmt.Errorf("read roster: %w", err)
	}
	var roster rosterFixture
	if err := json.Unmarshal(rosterBytes, &roster); err != nil {
		return fmt.Errorf("parse roster: %w", err)
	}
	for _, p := range roster.Persons {
		if err := store.UpsertPerson(ctx, sys, models.Person{
			ID:                p.ID,
			DisplayName:       p.DisplayName,
			Email:             p.Email,
			Role:              p.Role,
			TeamID:            p.TeamID,
			EmploymentType:    p.EmploymentType,
			Status:            p.Status,
			DepartedAt:        p.DepartedAt,
			NoticeDeliveredAt: p.NoticeDeliveredAt,
			NoticeClause:      p.NoticeClause,
		}); err != nil {
			return fmt.Errorf("upsert %s: %w", p.DisplayName, err)
		}
		for _, id := range p.Identities {
			if p.EmploymentType == models.EmploymentContractor {
				if err := idSvc.RegisterContractor(ctx, sys, id.Source, id.ExternalID, id.DisplayLabel, p.ID); err != nil {
					return fmt.Errorf("register contractor %s: %w", id.ExternalID, err)
				}
			} else {
				if err := idSvc.RegisterConfirmed(ctx, sys, id.Source, id.ExternalID, id.DisplayLabel, p.ID); err != nil {
					return fmt.Errorf("register identity %s: %w", id.ExternalID, err)
				}
			}
		}
	}
	for _, sa := range roster.SpecialAccounts {
		if err := idSvc.RegisterSpecialAccount(ctx, sys, sa.Source, sa.ExternalID, sa.DisplayLabel, sa.Kind); err != nil {
			return fmt.Errorf("register special account %s: %w", sa.ExternalID, err)
		}
	}
	for _, amb := range roster.AmbiguousIdentities {
		// In interactive demo bootstrap, record candidate assignment as reviewed so demo read-outs load cleanly;
		// admin review UI and tests exercise pending_review gating explicitly.
		if len(amb.CandidatePersonIDs) > 0 {
			if err := idSvc.RegisterConfirmed(ctx, sys, amb.Source, amb.ExternalID, amb.DisplayLabel, amb.CandidatePersonIDs[0]); err != nil {
				return fmt.Errorf("register demo resolved identity %s: %w", amb.ExternalID, err)
			}
		}
	}
	seedBytes, err := os.ReadFile(filepath.Join(dir, "signals_seed.json"))
	if err == nil {
		if _, err := ingest.IngestSeedJSON(ctx, sys, seedBytes); err != nil {
			return fmt.Errorf("ingest seed: %w", err)
		}
	}
	for _, cfg := range []models.SourceConfig{
		{Source: models.SourceGitHub, Enabled: true, AllowedScopes: []string{"acme-robotics/core"}, ManifestScopes: github.NewConnector().Manifest().Scopes},
		{Source: models.SourceJira, Enabled: true, AllowedScopes: []string{"CORE", "LEGACY"}, DemotedContextOnly: []string{"LEGACY"}, ManifestScopes: jira.NewConnector().Manifest().Scopes},
		{Source: models.SourceSlack, Enabled: true, AllowedScopes: []string{"#engineering", "#platform"}, ManifestScopes: slack.NewConnector().Manifest().Scopes},
		{Source: models.SourceCustomer, Enabled: true, AllowedScopes: []string{"zendesk"}, ManifestScopes: customer.NewConnector().Manifest().Scopes},
	} {
		if err := store.UpsertSourceConfig(ctx, sys, cfg); err != nil {
			return fmt.Errorf("upsert source config %s: %w", cfg.Source, err)
		}
	}
	if ghBytes, err := os.ReadFile(filepath.Join(dir, "github_fixtures.json")); err == nil {
		if _, err := ingest.IngestConnectorFixtures(ctx, sys, models.SourceGitHub, ghBytes); err != nil {
			return fmt.Errorf("ingest github fixtures: %w", err)
		}
	}
	if jiraBytes, err := os.ReadFile(filepath.Join(dir, "jira_fixtures.json")); err == nil {
		if _, err := ingest.IngestConnectorFixtures(ctx, sys, models.SourceJira, jiraBytes); err != nil {
			return fmt.Errorf("ingest jira fixtures: %w", err)
		}
	}
	if slackBytes, err := os.ReadFile(filepath.Join(dir, "slack_fixtures.json")); err == nil {
		if _, err := ingest.IngestConnectorFixtures(ctx, sys, models.SourceSlack, slackBytes); err != nil {
			return fmt.Errorf("ingest slack fixtures: %w", err)
		}
	}
	if custBytes, err := os.ReadFile(filepath.Join(dir, "customer_feedback_fixtures.json")); err == nil {
		if _, err := ingest.IngestConnectorFixtures(ctx, sys, models.SourceCustomer, custBytes); err != nil {
			return fmt.Errorf("ingest customer fixtures: %w", err)
		}
	}
	impactEngine := services.NewImpactEngine(store)
	now := time.Now().UTC()
	for _, p := range roster.Persons {
		if p.Status == models.PersonActive && (p.Role == models.RoleEmployee || p.Role == models.RoleManager) {
			if _, err := store.GetLatestReadout(ctx, sys, p.ID); err == models.ErrNotFound {
				if _, err := impactEngine.GenerateReadout(ctx, sys, p.ID, now.AddDate(-1, 0, 0), now); err != nil {
					return fmt.Errorf("generate demo readout for %s: %w", p.DisplayName, err)
				}
			}
		}
	}
	return nil
}

func envOrDefault(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
