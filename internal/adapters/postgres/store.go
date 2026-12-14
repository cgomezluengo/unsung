package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/cgomezluengo/unsung/internal/models"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Store struct {
	pool *pgxpool.Pool
}

func NewStore(ctx context.Context, databaseURL string) (*Store, error) {
	pool, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		return nil, fmt.Errorf("connect postgres: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping postgres: %w", err)
	}
	return &Store{pool: pool}, nil
}

func (s *Store) Close() {
	s.pool.Close()
}

func (s *Store) ApplyMigrations(ctx context.Context, migrationsDir string) error {
	entries, err := os.ReadDir(migrationsDir)
	if err != nil {
		return fmt.Errorf("read migrations dir: %w", err)
	}
	var files []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".sql") {
			files = append(files, e.Name())
		}
	}
	sort.Strings(files)
	for _, f := range files {
		sqlBytes, err := os.ReadFile(filepath.Join(migrationsDir, f))
		if err != nil {
			return fmt.Errorf("read migration %s: %w", f, err)
		}
		if _, err := s.pool.Exec(ctx, string(sqlBytes)); err != nil {
			return fmt.Errorf("apply migration %s: %w", f, err)
		}
	}
	return nil
}

func (s *Store) withActorTx(ctx context.Context, actor models.ActorContext, fn func(pgx.Tx) error) error {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return err
	}
	defer func() {
		if rbErr := tx.Rollback(ctx); rbErr != nil && !errors.Is(rbErr, pgx.ErrTxClosed) {
			_ = rbErr // transaction already failed or committed; cannot propagate from defer without overwriting
		}
	}()

	if _, err := tx.Exec(ctx, "SET LOCAL ROLE unsung_app"); err != nil {
		return fmt.Errorf("set local role unsung_app: %w", err)
	}
	personIDStr := ""
	if actor.PersonID != uuid.Nil {
		personIDStr = actor.PersonID.String()
	}
	if _, err := tx.Exec(ctx,
		`SELECT set_config('app.actor_role', $1, true),
		        set_config('app.actor_team_id', $2, true),
		        set_config('app.actor_person_id', $3, true)`,
		string(actor.Role), actor.TeamID, personIDStr,
	); err != nil {
		return fmt.Errorf("set actor GUCs: %w", err)
	}

	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func mapPgErr(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return models.ErrNotFound
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		if pgErr.Code == "42501" {
			return models.ErrForbidden
		}
		if strings.Contains(pgErr.Message, "audit_logs are immutable") {
			return models.ErrAuditImmutable
		}
	}
	return err
}

func (s *Store) UpsertPerson(ctx context.Context, actor models.ActorContext, person models.Person) error {
	if person.CreatedAt.IsZero() {
		person.CreatedAt = time.Now().UTC()
	}
	if person.EmploymentType == "" {
		person.EmploymentType = models.EmploymentFullTime
	}
	if person.Status == "" {
		person.Status = models.PersonActive
	}
	return mapPgErr(s.withActorTx(ctx, actor, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `
			INSERT INTO persons (id, display_name, email, role, team_id, employment_type, status, departed_at, notice_delivered_at, notice_clause, created_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
			ON CONFLICT (id) DO UPDATE SET
				display_name = EXCLUDED.display_name,
				email = EXCLUDED.email,
				role = EXCLUDED.role,
				team_id = EXCLUDED.team_id,
				employment_type = EXCLUDED.employment_type,
				status = EXCLUDED.status,
				departed_at = EXCLUDED.departed_at,
				notice_delivered_at = COALESCE(EXCLUDED.notice_delivered_at, persons.notice_delivered_at),
				notice_clause = CASE WHEN EXCLUDED.notice_clause <> '' THEN EXCLUDED.notice_clause ELSE persons.notice_clause END
		`, person.ID, person.DisplayName, person.Email, string(person.Role), person.TeamID,
			string(person.EmploymentType), string(person.Status), person.DepartedAt,
			person.NoticeDeliveredAt, person.NoticeClause, person.CreatedAt)
		return err
	}))
}

func (s *Store) GetPerson(ctx context.Context, actor models.ActorContext, id uuid.UUID) (models.Person, error) {
	var p models.Person
	err := s.withActorTx(ctx, actor, func(tx pgx.Tx) error {
		var role, empType, status string
		err := tx.QueryRow(ctx, `
			SELECT id, display_name, email, role, team_id, employment_type, status, departed_at, notice_delivered_at, notice_clause, created_at
			FROM persons WHERE id = $1
		`, id).Scan(&p.ID, &p.DisplayName, &p.Email, &role, &p.TeamID, &empType, &status, &p.DepartedAt, &p.NoticeDeliveredAt, &p.NoticeClause, &p.CreatedAt)
		if err != nil {
			return err
		}
		p.Role = models.ActorRole(role)
		p.EmploymentType = models.EmploymentType(empType)
		p.Status = models.PersonStatus(status)
		return nil
	})
	if err != nil {
		return models.Person{}, mapPgErr(err)
	}
	if actor.Role == models.RoleManager && p.TeamID != actor.TeamID {
		return models.Person{}, models.ErrForbidden
	}
	if actor.Role == models.RoleEmployee && p.ID != actor.PersonID {
		return models.Person{}, models.ErrForbidden
	}
	if actor.Role == models.RoleCEO {
		return models.Person{}, models.ErrForbidden
	}
	return p, nil
}

func (s *Store) ListPersons(ctx context.Context, actor models.ActorContext) ([]models.Person, error) {
	if actor.Role == models.RoleCEO {
		return []models.Person{}, nil
	}
	var out []models.Person
	err := s.withActorTx(ctx, actor, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT id, display_name, email, role, team_id, employment_type, status, departed_at, notice_delivered_at, notice_clause, created_at
			FROM persons
			ORDER BY display_name ASC
		`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var p models.Person
			var role, empType, status string
			if err := rows.Scan(&p.ID, &p.DisplayName, &p.Email, &role, &p.TeamID, &empType, &status, &p.DepartedAt, &p.NoticeDeliveredAt, &p.NoticeClause, &p.CreatedAt); err != nil {
				return err
			}
			p.Role = models.ActorRole(role)
			p.EmploymentType = models.EmploymentType(empType)
			p.Status = models.PersonStatus(status)
			if actor.Role == models.RoleManager && p.TeamID != actor.TeamID {
				continue
			}
			if actor.Role == models.RoleEmployee && p.ID != actor.PersonID {
				continue
			}
			out = append(out, p)
		}
		return rows.Err()
	})
	return out, mapPgErr(err)
}

func (s *Store) DeliverNotice(ctx context.Context, actor models.ActorContext, personID uuid.UUID, deliveredAt time.Time, clause string) error {
	return mapPgErr(s.withActorTx(ctx, actor, func(tx pgx.Tx) error {
		ct, err := tx.Exec(ctx, `UPDATE persons SET notice_delivered_at = $2, notice_clause = $3 WHERE id = $1`, personID, deliveredAt.UTC(), clause)
		if err != nil {
			return err
		}
		if ct.RowsAffected() == 0 {
			return models.ErrNotFound
		}
		return nil
	}))
}

func (s *Store) MarkPersonDeparted(ctx context.Context, actor models.ActorContext, personID uuid.UUID, departedAt time.Time) error {
	return mapPgErr(s.withActorTx(ctx, actor, func(tx pgx.Tx) error {
		ct, err := tx.Exec(ctx, `UPDATE persons SET status = 'departed', departed_at = $2 WHERE id = $1`, personID, departedAt.UTC())
		if err != nil {
			return err
		}
		if ct.RowsAffected() == 0 {
			return models.ErrNotFound
		}
		return nil
	}))
}

func (s *Store) DeletePersonCascade(ctx context.Context, actor models.ActorContext, personID uuid.UUID) error {
	return mapPgErr(s.withActorTx(ctx, actor, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM impact_links WHERE work_signal_id IN (SELECT id FROM signals WHERE person_id = $1) OR outcome_signal_id IN (SELECT id FROM signals WHERE person_id = $1)`, personID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM impact_claims WHERE person_id = $1 OR id IN (SELECT claim_id FROM claim_citations WHERE signal_id IN (SELECT id FROM signals WHERE person_id = $1))`, personID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM impact_readouts WHERE person_id = $1`, personID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM signals WHERE person_id = $1`, personID); err != nil {
			return err
		}
		ct, err := tx.Exec(ctx, `DELETE FROM persons WHERE id = $1`, personID)
		if err != nil {
			return err
		}
		if ct.RowsAffected() == 0 {
			return models.ErrNotFound
		}
		return nil
	}))
}

func (s *Store) UpsertExternalIdentity(ctx context.Context, actor models.ActorContext, ident models.ExternalIdentity) error {
	if ident.ID == uuid.Nil {
		ident.ID = uuid.New()
	}
	candJSON, err := json.Marshal(ident.CandidatePersonIDs)
	if err != nil {
		return err
	}
	return mapPgErr(s.withActorTx(ctx, actor, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `
			INSERT INTO external_identities (id, source, external_id, display_label, person_id, status, candidate_person_ids, reviewed_by, reviewed_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
			ON CONFLICT (source, external_id) DO UPDATE SET
				display_label = EXCLUDED.display_label,
				person_id = EXCLUDED.person_id,
				status = EXCLUDED.status,
				candidate_person_ids = EXCLUDED.candidate_person_ids,
				reviewed_by = EXCLUDED.reviewed_by,
				reviewed_at = EXCLUDED.reviewed_at
		`, ident.ID, string(ident.Source), ident.ExternalID, ident.DisplayLabel, ident.PersonID, string(ident.Status), candJSON, ident.ReviewedBy, ident.ReviewedAt)
		return err
	}))
}

func (s *Store) ResolveIdentity(ctx context.Context, actor models.ActorContext, source models.SourceName, externalID string) (models.ExternalIdentity, error) {
	var ident models.ExternalIdentity
	err := s.withActorTx(ctx, actor, func(tx pgx.Tx) error {
		var src, status string
		var candRaw []byte
		err := tx.QueryRow(ctx, `
			SELECT id, source, external_id, display_label, person_id, status, candidate_person_ids, reviewed_by, reviewed_at
			FROM external_identities WHERE source = $1 AND external_id = $2
		`, string(source), externalID).Scan(&ident.ID, &src, &ident.ExternalID, &ident.DisplayLabel, &ident.PersonID, &status, &candRaw, &ident.ReviewedBy, &ident.ReviewedAt)
		if err != nil {
			return err
		}
		ident.Source = models.SourceName(src)
		ident.Status = models.IdentityStatus(status)
		return json.Unmarshal(candRaw, &ident.CandidatePersonIDs)
	})
	return ident, mapPgErr(err)
}

func (s *Store) ListExternalIdentities(ctx context.Context, actor models.ActorContext) ([]models.ExternalIdentity, error) {
	var out []models.ExternalIdentity
	err := s.withActorTx(ctx, actor, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT id, source, external_id, display_label, person_id, status, candidate_person_ids, reviewed_by, reviewed_at
			FROM external_identities ORDER BY source, external_id
		`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var ident models.ExternalIdentity
			var src, status string
			var candRaw []byte
			if err := rows.Scan(&ident.ID, &src, &ident.ExternalID, &ident.DisplayLabel, &ident.PersonID, &status, &candRaw, &ident.ReviewedBy, &ident.ReviewedAt); err != nil {
				return err
			}
			ident.Source = models.SourceName(src)
			ident.Status = models.IdentityStatus(status)
			if err := json.Unmarshal(candRaw, &ident.CandidatePersonIDs); err != nil {
				return err
			}
			out = append(out, ident)
		}
		return rows.Err()
	})
	return out, mapPgErr(err)
}

func (s *Store) ConfirmIdentity(ctx context.Context, actor models.ActorContext, identityID uuid.UUID, reviewedBy string, reviewedAt time.Time) error {
	return mapPgErr(s.withActorTx(ctx, actor, func(tx pgx.Tx) error {
		var personID *uuid.UUID
		var candRaw []byte
		if err := tx.QueryRow(ctx, `SELECT person_id, candidate_person_ids FROM external_identities WHERE id = $1`, identityID).Scan(&personID, &candRaw); err != nil {
			return err
		}
		var cands []uuid.UUID
		if err := json.Unmarshal(candRaw, &cands); err != nil {
			return err
		}
		if personID == nil && len(cands) > 0 {
			personID = &cands[0]
		}
		if personID == nil {
			return fmt.Errorf("%w: no person assigned to confirm", models.ErrInvalidInput)
		}
		_, err := tx.Exec(ctx, `
			UPDATE external_identities
			SET person_id = $2, status = 'confirmed', reviewed_by = $3, reviewed_at = $4
			WHERE id = $1
		`, identityID, personID, reviewedBy, reviewedAt.UTC())
		return err
	}))
}

func (s *Store) CorrectIdentity(ctx context.Context, actor models.ActorContext, identityID uuid.UUID, personID uuid.UUID, reviewedBy string, reviewedAt time.Time) error {
	return mapPgErr(s.withActorTx(ctx, actor, func(tx pgx.Tx) error {
		ct, err := tx.Exec(ctx, `
			UPDATE external_identities
			SET person_id = $2, status = 'confirmed', reviewed_by = $3, reviewed_at = $4
			WHERE id = $1
		`, identityID, personID, reviewedBy, reviewedAt.UTC())
		if err != nil {
			return err
		}
		if ct.RowsAffected() == 0 {
			return models.ErrNotFound
		}
		return nil
	}))
}

func (s *Store) HasPendingIdentities(ctx context.Context, actor models.ActorContext) (bool, error) {
	var hasPending bool
	err := s.withActorTx(ctx, actor, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM external_identities WHERE status = 'pending_review')`).Scan(&hasPending)
	})
	return hasPending, mapPgErr(err)
}

func (s *Store) UpsertSourceConfig(ctx context.Context, actor models.ActorContext, cfg models.SourceConfig) error {
	if cfg.UpdatedAt.IsZero() {
		cfg.UpdatedAt = time.Now().UTC()
	}
	allowedRaw, err := json.Marshal(cfg.AllowedScopes)
	if err != nil {
		return err
	}
	demotedRaw, err := json.Marshal(cfg.DemotedContextOnly)
	if err != nil {
		return err
	}
	manifestRaw, err := json.Marshal(cfg.ManifestScopes)
	if err != nil {
		return err
	}
	return mapPgErr(s.withActorTx(ctx, actor, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `
			INSERT INTO source_configs (source, enabled, allowed_scopes, demoted_context_only, manifest_scopes, updated_at)
			VALUES ($1, $2, $3, $4, $5, $6)
			ON CONFLICT (source) DO UPDATE SET
				enabled = EXCLUDED.enabled,
				allowed_scopes = EXCLUDED.allowed_scopes,
				demoted_context_only = EXCLUDED.demoted_context_only,
				manifest_scopes = EXCLUDED.manifest_scopes,
				updated_at = EXCLUDED.updated_at
		`, string(cfg.Source), cfg.Enabled, allowedRaw, demotedRaw, manifestRaw, cfg.UpdatedAt)
		return err
	}))
}

func (s *Store) GetSourceConfig(ctx context.Context, actor models.ActorContext, source models.SourceName) (models.SourceConfig, error) {
	var cfg models.SourceConfig
	err := s.withActorTx(ctx, actor, func(tx pgx.Tx) error {
		var src string
		var allowedRaw, demotedRaw, manifestRaw []byte
		err := tx.QueryRow(ctx, `
			SELECT source, enabled, allowed_scopes, demoted_context_only, manifest_scopes, updated_at
			FROM source_configs WHERE source = $1
		`, string(source)).Scan(&src, &cfg.Enabled, &allowedRaw, &demotedRaw, &manifestRaw, &cfg.UpdatedAt)
		if err != nil {
			return err
		}
		cfg.Source = models.SourceName(src)
		if err := json.Unmarshal(allowedRaw, &cfg.AllowedScopes); err != nil {
			return err
		}
		if err := json.Unmarshal(demotedRaw, &cfg.DemotedContextOnly); err != nil {
			return err
		}
		return json.Unmarshal(manifestRaw, &cfg.ManifestScopes)
	})
	return cfg, mapPgErr(err)
}

func (s *Store) ListSourceConfigs(ctx context.Context, actor models.ActorContext) ([]models.SourceConfig, error) {
	var out []models.SourceConfig
	err := s.withActorTx(ctx, actor, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT source, enabled, allowed_scopes, demoted_context_only, manifest_scopes, updated_at FROM source_configs ORDER BY source`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var cfg models.SourceConfig
			var src string
			var allowedRaw, demotedRaw, manifestRaw []byte
			if err := rows.Scan(&src, &cfg.Enabled, &allowedRaw, &demotedRaw, &manifestRaw, &cfg.UpdatedAt); err != nil {
				return err
			}
			cfg.Source = models.SourceName(src)
			if err := json.Unmarshal(allowedRaw, &cfg.AllowedScopes); err != nil {
				return err
			}
			if err := json.Unmarshal(demotedRaw, &cfg.DemotedContextOnly); err != nil {
				return err
			}
			if err := json.Unmarshal(manifestRaw, &cfg.ManifestScopes); err != nil {
				return err
			}
			out = append(out, cfg)
		}
		return rows.Err()
	})
	return out, mapPgErr(err)
}

func (s *Store) SaveSignal(ctx context.Context, actor models.ActorContext, sig models.Signal) error {
	if sig.ID == uuid.Nil {
		sig.ID = uuid.New()
	}
	if sig.CreatedAt.IsZero() {
		sig.CreatedAt = time.Now().UTC()
	}
	metaRaw, err := json.Marshal(sig.Metadata)
	if err != nil {
		return err
	}
	if sig.Metadata == nil {
		metaRaw = []byte("{}")
	}
	return mapPgErr(s.withActorTx(ctx, actor, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `
			INSERT INTO signals (id, person_id, team_id, source, signal_type, external_id, source_ref, summary, feature_key, metadata, occurred_at, retention_until, created_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)
			ON CONFLICT (source, external_id) DO UPDATE SET
				person_id = EXCLUDED.person_id,
				team_id = EXCLUDED.team_id,
				signal_type = EXCLUDED.signal_type,
				source_ref = EXCLUDED.source_ref,
				summary = EXCLUDED.summary,
				feature_key = EXCLUDED.feature_key,
				metadata = EXCLUDED.metadata,
				occurred_at = EXCLUDED.occurred_at,
				retention_until = EXCLUDED.retention_until
		`, sig.ID, sig.PersonID, sig.TeamID, string(sig.Source), string(sig.SignalType), sig.ExternalID, sig.SourceRef, sig.Summary, sig.FeatureKey, metaRaw, sig.OccurredAt.UTC(), sig.RetentionUntil.UTC(), sig.CreatedAt)
		return err
	}))
}

func scanSignals(rows pgx.Rows) ([]models.Signal, error) {
	defer rows.Close()
	out := make([]models.Signal, 0)
	for rows.Next() {
		var sig models.Signal
		var src, sigType string
		var metaRaw []byte
		if err := rows.Scan(&sig.ID, &sig.PersonID, &sig.TeamID, &src, &sigType, &sig.ExternalID, &sig.SourceRef, &sig.Summary, &sig.FeatureKey, &metaRaw, &sig.OccurredAt, &sig.RetentionUntil, &sig.CreatedAt); err != nil {
			return nil, err
		}
		sig.Source = models.SourceName(src)
		sig.SignalType = models.SignalType(sigType)
		if len(metaRaw) > 0 {
			if err := json.Unmarshal(metaRaw, &sig.Metadata); err != nil {
				return nil, err
			}
		}
		out = append(out, sig)
	}
	return out, rows.Err()
}

func (s *Store) ListSignalsByPerson(ctx context.Context, actor models.ActorContext, personID uuid.UUID) ([]models.Signal, error) {
	if _, err := s.GetPerson(ctx, actor, personID); err != nil {
		return nil, err
	}
	var out []models.Signal
	err := s.withActorTx(ctx, actor, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT id, person_id, team_id, source, signal_type, external_id, source_ref, summary, feature_key, metadata, occurred_at, retention_until, created_at
			FROM signals WHERE person_id = $1
			ORDER BY occurred_at ASC, external_id ASC
		`, personID)
		if err != nil {
			return err
		}
		out, err = scanSignals(rows)
		return err
	})
	return out, mapPgErr(err)
}

func (s *Store) ListSignalsByFeature(ctx context.Context, actor models.ActorContext, featureKey string) ([]models.Signal, error) {
	var out []models.Signal
	err := s.withActorTx(ctx, actor, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT id, person_id, team_id, source, signal_type, external_id, source_ref, summary, feature_key, metadata, occurred_at, retention_until, created_at
			FROM signals WHERE LOWER(feature_key) = LOWER($1)
			ORDER BY occurred_at ASC, external_id ASC
		`, featureKey)
		if err != nil {
			return err
		}
		out, err = scanSignals(rows)
		return err
	})
	return out, mapPgErr(err)
}

func (s *Store) ListAllSignals(ctx context.Context, actor models.ActorContext) ([]models.Signal, error) {
	var out []models.Signal
	err := s.withActorTx(ctx, actor, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT id, person_id, team_id, source, signal_type, external_id, source_ref, summary, feature_key, metadata, occurred_at, retention_until, created_at
			FROM signals ORDER BY occurred_at ASC, external_id ASC
		`)
		if err != nil {
			return err
		}
		out, err = scanSignals(rows)
		return err
	})
	return out, mapPgErr(err)
}

func (s *Store) DisconnectSourceCascade(ctx context.Context, actor models.ActorContext, source models.SourceName) (int, error) {
	var removed int
	err := s.withActorTx(ctx, actor, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `
			DELETE FROM impact_links
			WHERE work_signal_id IN (SELECT id FROM signals WHERE source = $1)
			   OR outcome_signal_id IN (SELECT id FROM signals WHERE source = $1)
		`, string(source)); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			DELETE FROM impact_claims
			WHERE id IN (
				SELECT cc.claim_id FROM claim_citations cc
				JOIN signals s ON s.id = cc.signal_id
				WHERE s.source = $1
			)
		`, string(source)); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			DELETE FROM impact_readouts r
			WHERE NOT EXISTS (SELECT 1 FROM impact_claims c WHERE c.readout_id = r.id)
		`); err != nil {
			return err
		}
		ct, err := tx.Exec(ctx, `DELETE FROM signals WHERE source = $1`, string(source))
		if err != nil {
			return err
		}
		removed = int(ct.RowsAffected())
		if _, err := tx.Exec(ctx, `UPDATE source_configs SET enabled = FALSE, updated_at = NOW() WHERE source = $1`, string(source)); err != nil {
			return err
		}
		return nil
	})
	return removed, mapPgErr(err)
}

func (s *Store) SaveImpactLink(ctx context.Context, actor models.ActorContext, link models.ImpactLink) error {
	if link.ID == uuid.Nil {
		link.ID = uuid.New()
	}
	if link.CreatedAt.IsZero() {
		link.CreatedAt = time.Now().UTC()
	}
	rolesRaw, err := json.Marshal(link.RoleLabels)
	if err != nil {
		return err
	}
	return mapPgErr(s.withActorTx(ctx, actor, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `
			INSERT INTO impact_links (id, feature_key, work_signal_id, outcome_signal_id, provenance, confidence, confirmation_status, role_labels, created_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		`, link.ID, link.FeatureKey, link.WorkSignalID, link.OutcomeSignalID, link.Provenance, link.Confidence, link.ConfirmationStatus, rolesRaw, link.CreatedAt)
		return err
	}))
}

func (s *Store) ListImpactLinksByFeature(ctx context.Context, actor models.ActorContext, featureKey string) ([]models.ImpactLink, error) {
	var out []models.ImpactLink
	err := s.withActorTx(ctx, actor, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT id, feature_key, work_signal_id, outcome_signal_id, provenance, confidence, confirmation_status, role_labels, created_at
			FROM impact_links WHERE LOWER(feature_key) = LOWER($1) ORDER BY created_at ASC
		`, featureKey)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var l models.ImpactLink
			var rolesRaw []byte
			if err := rows.Scan(&l.ID, &l.FeatureKey, &l.WorkSignalID, &l.OutcomeSignalID, &l.Provenance, &l.Confidence, &l.ConfirmationStatus, &rolesRaw, &l.CreatedAt); err != nil {
				return err
			}
			if err := json.Unmarshal(rolesRaw, &l.RoleLabels); err != nil {
				return err
			}
			out = append(out, l)
		}
		return rows.Err()
	})
	return out, mapPgErr(err)
}

func (s *Store) SaveReadout(ctx context.Context, actor models.ActorContext, readout models.ImpactReadout) error {
	if readout.ID == uuid.Nil {
		readout.ID = uuid.New()
	}
	if readout.GeneratedAt.IsZero() {
		readout.GeneratedAt = time.Now().UTC()
	}
	for _, cl := range readout.Claims {
		if len(cl.Citations) == 0 {
			return fmt.Errorf("%w: claim %q has zero citations", models.ErrEvidenceInvariant, cl.Statement)
		}
	}
	procRaw, err := json.Marshal(readout.ProcessSignals)
	if err != nil {
		return err
	}
	return mapPgErr(s.withActorTx(ctx, actor, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `
			INSERT INTO impact_readouts (id, person_id, team_id, window_start, window_end, synthetic_watermark, process_signals, generated_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		`, readout.ID, readout.PersonID, readout.TeamID, readout.WindowStart.UTC(), readout.WindowEnd.UTC(), readout.SyntheticWatermark, procRaw, readout.GeneratedAt); err != nil {
			return err
		}
		for _, cl := range readout.Claims {
			if cl.ID == uuid.Nil {
				cl.ID = uuid.New()
			}
			if cl.CreatedAt.IsZero() {
				cl.CreatedAt = time.Now().UTC()
			}
			if cl.ConfirmationStatus == "" {
				cl.ConfirmationStatus = "pending"
			}
			rolesRaw, err := json.Marshal(cl.ChainRoles)
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `
				INSERT INTO impact_claims (id, readout_id, person_id, team_id, dimension, feature_key, status, statement, chain_roles, confirmation_status, correction_reason, created_at)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
			`, cl.ID, readout.ID, readout.PersonID, readout.TeamID, cl.Dimension, cl.FeatureKey, cl.Status, cl.Statement, rolesRaw, cl.ConfirmationStatus, cl.CorrectionReason, cl.CreatedAt); err != nil {
				return err
			}
			for _, cit := range cl.Citations {
				if _, err := tx.Exec(ctx, `
					INSERT INTO claim_citations (claim_id, signal_id, excerpt, source_ref)
					VALUES ($1, $2, $3, $4)
				`, cl.ID, cit.SignalID, cit.Excerpt, cit.SourceRef); err != nil {
					return err
				}
			}
		}
		return nil
	}))
}

func (s *Store) GetLatestReadout(ctx context.Context, actor models.ActorContext, personID uuid.UUID) (models.ImpactReadout, error) {
	if _, err := s.GetPerson(ctx, actor, personID); err != nil {
		return models.ImpactReadout{}, err
	}
	var ro models.ImpactReadout
	err := s.withActorTx(ctx, actor, func(tx pgx.Tx) error {
		var procRaw []byte
		if err := tx.QueryRow(ctx, `
			SELECT id, person_id, team_id, window_start, window_end, synthetic_watermark, process_signals, generated_at
			FROM impact_readouts WHERE person_id = $1 ORDER BY generated_at DESC LIMIT 1
		`, personID).Scan(&ro.ID, &ro.PersonID, &ro.TeamID, &ro.WindowStart, &ro.WindowEnd, &ro.SyntheticWatermark, &procRaw, &ro.GeneratedAt); err != nil {
			return err
		}
		if err := json.Unmarshal(procRaw, &ro.ProcessSignals); err != nil {
			return err
		}
		claims, err := loadClaimsForReadout(ctx, tx, ro.ID)
		if err != nil {
			return err
		}
		ro.Claims = claims
		return nil
	})
	return ro, mapPgErr(err)
}

func loadClaimsForReadout(ctx context.Context, tx pgx.Tx, readoutID uuid.UUID) ([]models.ImpactClaim, error) {
	rows, err := tx.Query(ctx, `
		SELECT id, readout_id, person_id, team_id, dimension, feature_key, status, statement, chain_roles, confirmation_status, correction_reason, created_at
		FROM impact_claims WHERE readout_id = $1 ORDER BY created_at ASC
	`, readoutID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var claims []models.ImpactClaim
	for rows.Next() {
		var cl models.ImpactClaim
		var rolesRaw []byte
		if err := rows.Scan(&cl.ID, &cl.ReadoutID, &cl.PersonID, &cl.TeamID, &cl.Dimension, &cl.FeatureKey, &cl.Status, &cl.Statement, &rolesRaw, &cl.ConfirmationStatus, &cl.CorrectionReason, &cl.CreatedAt); err != nil {
			return nil, err
		}
		if len(rolesRaw) > 0 {
			if err := json.Unmarshal(rolesRaw, &cl.ChainRoles); err != nil {
				return nil, err
			}
		}
		claims = append(claims, cl)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range claims {
		cits, err := loadCitationsForClaim(ctx, tx, claims[i].ID)
		if err != nil {
			return nil, err
		}
		claims[i].Citations = cits
		anns, err := loadAnnotationsForClaim(ctx, tx, claims[i].ID)
		if err != nil {
			return nil, err
		}
		claims[i].Annotations = anns
	}
	return claims, nil
}

func loadCitationsForClaim(ctx context.Context, tx pgx.Tx, claimID uuid.UUID) ([]models.ClaimCitation, error) {
	rows, err := tx.Query(ctx, `SELECT claim_id, signal_id, excerpt, source_ref FROM claim_citations WHERE claim_id = $1`, claimID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []models.ClaimCitation
	for rows.Next() {
		var cit models.ClaimCitation
		if err := rows.Scan(&cit.ClaimID, &cit.SignalID, &cit.Excerpt, &cit.SourceRef); err != nil {
			return nil, err
		}
		out = append(out, cit)
	}
	return out, rows.Err()
}

func loadAnnotationsForClaim(ctx context.Context, tx pgx.Tx, claimID uuid.UUID) ([]models.ClaimAnnotation, error) {
	rows, err := tx.Query(ctx, `SELECT id, claim_id, person_id, team_id, body, created_at FROM claim_annotations WHERE claim_id = $1 ORDER BY created_at ASC`, claimID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []models.ClaimAnnotation
	for rows.Next() {
		var ann models.ClaimAnnotation
		if err := rows.Scan(&ann.ID, &ann.ClaimID, &ann.PersonID, &ann.TeamID, &ann.Body, &ann.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, ann)
	}
	return out, rows.Err()
}

func (s *Store) GetClaim(ctx context.Context, actor models.ActorContext, claimID uuid.UUID) (models.ImpactClaim, error) {
	var cl models.ImpactClaim
	err := s.withActorTx(ctx, actor, func(tx pgx.Tx) error {
		var rolesRaw []byte
		if err := tx.QueryRow(ctx, `
			SELECT id, readout_id, person_id, team_id, dimension, feature_key, status, statement, chain_roles, confirmation_status, correction_reason, created_at
			FROM impact_claims WHERE id = $1
		`, claimID).Scan(&cl.ID, &cl.ReadoutID, &cl.PersonID, &cl.TeamID, &cl.Dimension, &cl.FeatureKey, &cl.Status, &cl.Statement, &rolesRaw, &cl.ConfirmationStatus, &cl.CorrectionReason, &cl.CreatedAt); err != nil {
			return err
		}
		if len(rolesRaw) > 0 {
			if err := json.Unmarshal(rolesRaw, &cl.ChainRoles); err != nil {
				return err
			}
		}
		var err error
		cl.Citations, err = loadCitationsForClaim(ctx, tx, cl.ID)
		if err != nil {
			return err
		}
		cl.Annotations, err = loadAnnotationsForClaim(ctx, tx, cl.ID)
		return err
	})
	return cl, mapPgErr(err)
}

func (s *Store) ValidateEvidenceInvariant(ctx context.Context, actor models.ActorContext) error {
	return mapPgErr(s.withActorTx(ctx, actor, func(tx pgx.Tx) error {
		var uncitedCount int
		if err := tx.QueryRow(ctx, `
			SELECT COUNT(*) FROM impact_claims c
			WHERE NOT EXISTS (SELECT 1 FROM claim_citations cc WHERE cc.claim_id = c.id)
		`).Scan(&uncitedCount); err != nil {
			return err
		}
		if uncitedCount > 0 {
			return fmt.Errorf("%w: %d claims without citations", models.ErrEvidenceInvariant, uncitedCount)
		}
		var danglingCount int
		if err := tx.QueryRow(ctx, `
			SELECT COUNT(*) FROM claim_citations cc
			LEFT JOIN signals s ON s.id = cc.signal_id
			WHERE s.id IS NULL
		`).Scan(&danglingCount); err != nil {
			return err
		}
		if danglingCount > 0 {
			return fmt.Errorf("%w: %d dangling citations", models.ErrEvidenceInvariant, danglingCount)
		}
		return nil
	}))
}

func (s *Store) SaveClaimFeedback(ctx context.Context, actor models.ActorContext, fb models.ClaimFeedback) error {
	if fb.ID == uuid.Nil {
		fb.ID = uuid.New()
	}
	if fb.OccurredAt.IsZero() {
		fb.OccurredAt = time.Now().UTC()
	}
	return mapPgErr(s.withActorTx(ctx, actor, func(tx pgx.Tx) error {
		var readoutID uuid.UUID
		if err := tx.QueryRow(ctx, `SELECT readout_id FROM impact_claims WHERE id = $1`, fb.ClaimID).Scan(&readoutID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			UPDATE impact_claims SET confirmation_status = $2, correction_reason = $3 WHERE id = $1
		`, fb.ClaimID, fb.Verdict, fb.Reason); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `
			INSERT INTO claim_feedback (id, claim_id, readout_id, verdict, reason, actor_id, impersonated_by, occurred_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		`, fb.ID, fb.ClaimID, readoutID, fb.Verdict, fb.Reason, fb.ActorID, fb.ImpersonatedBy, fb.OccurredAt)
		return err
	}))
}

func (s *Store) ListClaimFeedback(ctx context.Context, actor models.ActorContext) ([]models.ClaimFeedback, error) {
	var out []models.ClaimFeedback
	err := s.withActorTx(ctx, actor, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT id, claim_id, readout_id, verdict, reason, actor_id, impersonated_by, occurred_at
			FROM claim_feedback ORDER BY occurred_at DESC
		`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var fb models.ClaimFeedback
			if err := rows.Scan(&fb.ID, &fb.ClaimID, &fb.ReadoutID, &fb.Verdict, &fb.Reason, &fb.ActorID, &fb.ImpersonatedBy, &fb.OccurredAt); err != nil {
				return err
			}
			out = append(out, fb)
		}
		return rows.Err()
	})
	return out, mapPgErr(err)
}

func (s *Store) SaveClaimAnnotation(ctx context.Context, actor models.ActorContext, ann models.ClaimAnnotation) error {
	if ann.ID == uuid.Nil {
		ann.ID = uuid.New()
	}
	if ann.CreatedAt.IsZero() {
		ann.CreatedAt = time.Now().UTC()
	}
	return mapPgErr(s.withActorTx(ctx, actor, func(tx pgx.Tx) error {
		var personID uuid.UUID
		var teamID string
		if err := tx.QueryRow(ctx, `SELECT person_id, team_id FROM impact_claims WHERE id = $1`, ann.ClaimID).Scan(&personID, &teamID); err != nil {
			return err
		}
		if actor.Role == models.RoleEmployee && personID != actor.PersonID {
			return models.ErrForbidden
		}
		_, err := tx.Exec(ctx, `
			INSERT INTO claim_annotations (id, claim_id, person_id, team_id, body, created_at)
			VALUES ($1, $2, $3, $4, $5, $6)
		`, ann.ID, ann.ClaimID, personID, teamID, ann.Body, ann.CreatedAt)
		return err
	}))
}

func (s *Store) ListAnnotationsByClaim(ctx context.Context, actor models.ActorContext, claimID uuid.UUID) ([]models.ClaimAnnotation, error) {
	var out []models.ClaimAnnotation
	err := s.withActorTx(ctx, actor, func(tx pgx.Tx) error {
		var err error
		out, err = loadAnnotationsForClaim(ctx, tx, claimID)
		return err
	})
	return out, mapPgErr(err)
}

func (s *Store) AppendAuditLog(ctx context.Context, entry models.AuditLog) error {
	if entry.ID == uuid.Nil {
		entry.ID = uuid.New()
	}
	if entry.OccurredAt.IsZero() {
		entry.OccurredAt = time.Now().UTC()
	}
	detRaw, err := json.Marshal(entry.Details)
	if err != nil {
		return err
	}
	if entry.Details == nil {
		detRaw = []byte("{}")
	}
	return mapPgErr(s.withActorTx(ctx, models.SystemActor(), func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `
			INSERT INTO audit_logs (id, event_type, actor_id, actor_role, impersonated_by, subject_person_id, resource_type, resource_id, details, occurred_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		`, entry.ID, entry.EventType, entry.ActorID, string(entry.ActorRole), entry.ImpersonatedBy, entry.SubjectPersonID, entry.ResourceType, entry.ResourceID, detRaw, entry.OccurredAt)
		return err
	}))
}

func scanAuditLogs(rows pgx.Rows) ([]models.AuditLog, error) {
	defer rows.Close()
	var out []models.AuditLog
	for rows.Next() {
		var entry models.AuditLog
		var role string
		var detRaw []byte
		if err := rows.Scan(&entry.ID, &entry.EventType, &entry.ActorID, &role, &entry.ImpersonatedBy, &entry.SubjectPersonID, &entry.ResourceType, &entry.ResourceID, &detRaw, &entry.OccurredAt); err != nil {
			return nil, err
		}
		entry.ActorRole = models.ActorRole(role)
		if len(detRaw) > 0 {
			if err := json.Unmarshal(detRaw, &entry.Details); err != nil {
				return nil, err
			}
		}
		out = append(out, entry)
	}
	return out, rows.Err()
}

func (s *Store) ListAuditLogs(ctx context.Context, actor models.ActorContext) ([]models.AuditLog, error) {
	if actor.Role != models.RoleCHRO && actor.Role != models.RoleAdmin && actor.Role != models.RoleSystem {
		return nil, models.ErrForbidden
	}
	var out []models.AuditLog
	err := s.withActorTx(ctx, actor, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT id, event_type, actor_id, actor_role, impersonated_by, subject_person_id, resource_type, resource_id, details, occurred_at
			FROM audit_logs ORDER BY occurred_at DESC
		`)
		if err != nil {
			return err
		}
		out, err = scanAuditLogs(rows)
		return err
	})
	return out, mapPgErr(err)
}

func (s *Store) ListSubjectViewLogs(ctx context.Context, actor models.ActorContext, subjectPersonID uuid.UUID) ([]models.AuditLog, error) {
	if actor.Role == models.RoleEmployee && actor.PersonID != subjectPersonID {
		return nil, models.ErrForbidden
	}
	var out []models.AuditLog
	err := s.withActorTx(ctx, actor, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT id, event_type, actor_id, actor_role, impersonated_by, subject_person_id, resource_type, resource_id, details, occurred_at
			FROM audit_logs
			WHERE subject_person_id = $1 AND event_type = 'readout_viewed'
			ORDER BY occurred_at DESC
		`, subjectPersonID)
		if err != nil {
			return err
		}
		out, err = scanAuditLogs(rows)
		return err
	})
	return out, mapPgErr(err)
}

func (s *Store) GetRetentionPolicy(ctx context.Context, actor models.ActorContext) (models.RetentionPolicy, error) {
	var pol models.RetentionPolicy
	err := s.withActorTx(ctx, actor, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT retention_days, departed_grace_days, updated_at FROM retention_policies WHERE id = 1`).
			Scan(&pol.RetentionDays, &pol.DepartedGraceDays, &pol.UpdatedAt)
	})
	return pol, mapPgErr(err)
}

func (s *Store) UpdateRetentionDays(ctx context.Context, actor models.ActorContext, days int, now time.Time) error {
	if days <= 0 || days > models.DefaultRetentionDays {
		return models.ErrRetentionIncrease
	}
	return mapPgErr(s.withActorTx(ctx, actor, func(tx pgx.Tx) error {
		var current int
		if err := tx.QueryRow(ctx, `SELECT retention_days FROM retention_policies WHERE id = 1`).Scan(&current); err != nil {
			return err
		}
		if days > current {
			return models.ErrRetentionIncrease
		}
		_, err := tx.Exec(ctx, `UPDATE retention_policies SET retention_days = $1, updated_at = $2 WHERE id = 1`, days, now.UTC())
		return err
	}))
}

func (s *Store) SaveLitigationHold(ctx context.Context, actor models.ActorContext, hold models.LitigationHold) error {
	if hold.ID == uuid.Nil {
		hold.ID = uuid.New()
	}
	if hold.CreatedAt.IsZero() {
		hold.CreatedAt = time.Now().UTC()
	}
	return mapPgErr(s.withActorTx(ctx, actor, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `
			INSERT INTO litigation_holds (id, scope_type, person_id, reason, active, created_by, created_at)
			VALUES ($1, $2, $3, $4, TRUE, $5, $6)
		`, hold.ID, hold.ScopeType, hold.PersonID, hold.Reason, hold.CreatedBy, hold.CreatedAt)
		return err
	}))
}

func (s *Store) ReleaseLitigationHold(ctx context.Context, actor models.ActorContext, holdID uuid.UUID, releasedBy uuid.UUID, now time.Time) error {
	return mapPgErr(s.withActorTx(ctx, actor, func(tx pgx.Tx) error {
		ct, err := tx.Exec(ctx, `UPDATE litigation_holds SET active = FALSE, released_by = $2, released_at = $3 WHERE id = $1`, holdID, releasedBy, now.UTC())
		if err != nil {
			return err
		}
		if ct.RowsAffected() == 0 {
			return models.ErrNotFound
		}
		return nil
	}))
}

func (s *Store) ListLitigationHolds(ctx context.Context, actor models.ActorContext) ([]models.LitigationHold, error) {
	var out []models.LitigationHold
	err := s.withActorTx(ctx, actor, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `
			SELECT id, scope_type, person_id, reason, active, created_by, created_at, released_by, released_at
			FROM litigation_holds ORDER BY created_at DESC
		`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var h models.LitigationHold
			if err := rows.Scan(&h.ID, &h.ScopeType, &h.PersonID, &h.Reason, &h.Active, &h.CreatedBy, &h.CreatedAt, &h.ReleasedBy, &h.ReleasedAt); err != nil {
				return err
			}
			out = append(out, h)
		}
		return rows.Err()
	})
	return out, mapPgErr(err)
}

func (s *Store) PurgeExpiredRoutine(ctx context.Context, actor models.ActorContext, now time.Time) (int, error) {
	var purged int
	nowUTC := now.UTC()
	err := s.withActorTx(ctx, actor, func(tx pgx.Tx) error {
		var orgHold bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM litigation_holds WHERE active = TRUE AND scope_type = 'org')`).Scan(&orgHold); err != nil {
			return err
		}
		if orgHold {
			return nil
		}
		if _, err := tx.Exec(ctx, `
			DELETE FROM impact_links
			WHERE work_signal_id IN (
				SELECT s.id FROM signals s
				WHERE s.retention_until <= $1
				  AND NOT EXISTS (SELECT 1 FROM litigation_holds h WHERE h.active = TRUE AND h.scope_type = 'person' AND h.person_id = s.person_id)
			)
			OR outcome_signal_id IN (
				SELECT s.id FROM signals s
				WHERE s.retention_until <= $1
				  AND NOT EXISTS (SELECT 1 FROM litigation_holds h WHERE h.active = TRUE AND h.scope_type = 'person' AND h.person_id = s.person_id)
			)
		`, nowUTC); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
			DELETE FROM impact_claims
			WHERE id IN (
				SELECT cc.claim_id FROM claim_citations cc
				JOIN signals s ON s.id = cc.signal_id
				WHERE s.retention_until <= $1
				  AND NOT EXISTS (SELECT 1 FROM litigation_holds h WHERE h.active = TRUE AND h.scope_type = 'person' AND h.person_id = s.person_id)
			)
		`, nowUTC); err != nil {
			return err
		}
		ctSig, err := tx.Exec(ctx, `
			DELETE FROM signals s
			WHERE s.retention_until <= $1
			  AND NOT EXISTS (SELECT 1 FROM litigation_holds h WHERE h.active = TRUE AND h.scope_type = 'person' AND h.person_id = s.person_id)
		`, nowUTC)
		if err != nil {
			return err
		}
		purged += int(ctSig.RowsAffected())

		var graceDays int
		if err := tx.QueryRow(ctx, `SELECT departed_grace_days FROM retention_policies WHERE id = 1`).Scan(&graceDays); err != nil {
			return err
		}
		cutoff := nowUTC.Add(-time.Duration(graceDays) * 24 * time.Hour)
		ctRo, err := tx.Exec(ctx, `
			DELETE FROM impact_readouts r
			USING persons p
			WHERE r.person_id = p.id
			  AND p.status = 'departed'
			  AND p.departed_at <= $1
			  AND NOT EXISTS (SELECT 1 FROM litigation_holds h WHERE h.active = TRUE AND h.scope_type = 'person' AND h.person_id = p.id)
		`, cutoff)
		if err != nil {
			return err
		}
		purged += int(ctRo.RowsAffected())
		return nil
	})
	return purged, mapPgErr(err)
}
