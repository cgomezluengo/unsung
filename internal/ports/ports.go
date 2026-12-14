package ports

import (
	"context"
	"time"

	"github.com/cgomezluengo/unsung/internal/models"
	"github.com/google/uuid"
)

type Store interface {
	// Persons & Identities
	UpsertPerson(ctx context.Context, actor models.ActorContext, person models.Person) error
	GetPerson(ctx context.Context, actor models.ActorContext, id uuid.UUID) (models.Person, error)
	ListPersons(ctx context.Context, actor models.ActorContext) ([]models.Person, error)
	DeliverNotice(ctx context.Context, actor models.ActorContext, personID uuid.UUID, deliveredAt time.Time, clause string) error
	MarkPersonDeparted(ctx context.Context, actor models.ActorContext, personID uuid.UUID, departedAt time.Time) error
	DeletePersonCascade(ctx context.Context, actor models.ActorContext, personID uuid.UUID) error

	UpsertExternalIdentity(ctx context.Context, actor models.ActorContext, ident models.ExternalIdentity) error
	ResolveIdentity(ctx context.Context, actor models.ActorContext, source models.SourceName, externalID string) (models.ExternalIdentity, error)
	ListExternalIdentities(ctx context.Context, actor models.ActorContext) ([]models.ExternalIdentity, error)
	ConfirmIdentity(ctx context.Context, actor models.ActorContext, identityID uuid.UUID, reviewedBy string, reviewedAt time.Time) error
	CorrectIdentity(ctx context.Context, actor models.ActorContext, identityID uuid.UUID, personID uuid.UUID, reviewedBy string, reviewedAt time.Time) error
	HasPendingIdentities(ctx context.Context, actor models.ActorContext) (bool, error)

	// Source Configs
	UpsertSourceConfig(ctx context.Context, actor models.ActorContext, cfg models.SourceConfig) error
	GetSourceConfig(ctx context.Context, actor models.ActorContext, source models.SourceName) (models.SourceConfig, error)
	ListSourceConfigs(ctx context.Context, actor models.ActorContext) ([]models.SourceConfig, error)

	// Signals
	SaveSignal(ctx context.Context, actor models.ActorContext, sig models.Signal) error
	ListSignalsByPerson(ctx context.Context, actor models.ActorContext, personID uuid.UUID) ([]models.Signal, error)
	ListSignalsByFeature(ctx context.Context, actor models.ActorContext, featureKey string) ([]models.Signal, error)
	ListAllSignals(ctx context.Context, actor models.ActorContext) ([]models.Signal, error)
	DisconnectSourceCascade(ctx context.Context, actor models.ActorContext, source models.SourceName) (int, error)

	// Impact Graph & Readouts
	SaveImpactLink(ctx context.Context, actor models.ActorContext, link models.ImpactLink) error
	ListImpactLinksByFeature(ctx context.Context, actor models.ActorContext, featureKey string) ([]models.ImpactLink, error)
	SaveReadout(ctx context.Context, actor models.ActorContext, readout models.ImpactReadout) error
	GetLatestReadout(ctx context.Context, actor models.ActorContext, personID uuid.UUID) (models.ImpactReadout, error)
	GetClaim(ctx context.Context, actor models.ActorContext, claimID uuid.UUID) (models.ImpactClaim, error)
	ValidateEvidenceInvariant(ctx context.Context, actor models.ActorContext) error

	// Feedback & Annotations
	SaveClaimFeedback(ctx context.Context, actor models.ActorContext, fb models.ClaimFeedback) error
	ListClaimFeedback(ctx context.Context, actor models.ActorContext) ([]models.ClaimFeedback, error)
	SaveClaimAnnotation(ctx context.Context, actor models.ActorContext, ann models.ClaimAnnotation) error
	ListAnnotationsByClaim(ctx context.Context, actor models.ActorContext, claimID uuid.UUID) ([]models.ClaimAnnotation, error)

	// Governance & Audit
	AppendAuditLog(ctx context.Context, entry models.AuditLog) error
	ListAuditLogs(ctx context.Context, actor models.ActorContext) ([]models.AuditLog, error)
	ListSubjectViewLogs(ctx context.Context, actor models.ActorContext, subjectPersonID uuid.UUID) ([]models.AuditLog, error)

	// Retention & Litigation Hold
	GetRetentionPolicy(ctx context.Context, actor models.ActorContext) (models.RetentionPolicy, error)
	UpdateRetentionDays(ctx context.Context, actor models.ActorContext, days int, now time.Time) error
	SaveLitigationHold(ctx context.Context, actor models.ActorContext, hold models.LitigationHold) error
	ReleaseLitigationHold(ctx context.Context, actor models.ActorContext, holdID uuid.UUID, releasedBy uuid.UUID, now time.Time) error
	ListLitigationHolds(ctx context.Context, actor models.ActorContext) ([]models.LitigationHold, error)
	PurgeExpiredRoutine(ctx context.Context, actor models.ActorContext, now time.Time) (int, error)
}

type IngestError struct {
	ExternalID string `json:"external_id"`
	Reason     string `json:"reason"`
}

type IngestOutput struct {
	Signals []models.Signal
	Errors  []IngestError
}

type Connector interface {
	Manifest() models.ConnectorManifest
	IngestFixtures(ctx context.Context, raw []byte, cfg models.SourceConfig, resolver func(source models.SourceName, externalID string) (*models.Person, error), retentionDays int) (IngestOutput, error)
}
