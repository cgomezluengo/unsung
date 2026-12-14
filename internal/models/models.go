package models

import (
	"errors"
	"time"

	"github.com/google/uuid"
)

const (
	// SyntheticWatermark is rendered persistently on every demo screen (validate-before-build.md #2 & #6).
	SyntheticWatermark = "Illustrative example — synthetic fixture data (Acme Robotics). Explicit-links-only on synthetic data; proves nothing about finding real links."

	// VerbatimNoticeClause is required by issue 14 in every per-person notice before ingestion.
	VerbatimNoticeClause = "Read-outs can inform, but may never be the sole or primary basis for, adverse employment action."

	DefaultRetentionDays    = 365
	DefaultDepartedGraceDay = 30
)

var (
	ErrNotFound            = errors.New("not found")
	ErrForbidden           = errors.New("forbidden")
	ErrPolicyRefusal       = errors.New("refused by product anti-surveillance guardrail")
	ErrUnreviewedRoster    = errors.New("roster contains unreviewed identities; confirm or correct before generating read-outs")
	ErrNoticeRequired      = errors.New("per-person notice must be delivered before ingestion")
	ErrEvidenceInvariant   = errors.New("evidence invariant violation: uncited claim or dangling signal citation")
	ErrInvalidInput        = errors.New("invalid input")
	ErrDataBoundary        = errors.New("data boundary violation: DMs and private channels are never ingestible")
	ErrDepartedStaff       = errors.New("cannot generate new read-outs for departed staff")
	ErrAuditImmutable      = errors.New("audit logs are immutable")
	ErrRetentionIncrease   = errors.New("retention window cannot be increased beyond 12 months (365 days)")
)

type ActorRole string

const (
	RoleEmployee ActorRole = "employee"
	RoleManager  ActorRole = "manager"
	RoleCHRO     ActorRole = "chro"
	RoleCEO      ActorRole = "ceo"
	RoleAdmin    ActorRole = "admin"
	RoleSystem   ActorRole = "system"
)

type ActorContext struct {
	ActorID        uuid.UUID  `json:"actor_id"`
	Role           ActorRole  `json:"role"`
	TeamID         string     `json:"team_id"`
	PersonID       uuid.UUID  `json:"person_id"`
	ImpersonatedBy *uuid.UUID `json:"impersonated_by,omitempty"`
}

func SystemActor() ActorContext {
	return ActorContext{
		ActorID: uuid.MustParse("00000000-0000-0000-0000-000000000001"),
		Role:    RoleSystem,
	}
}

type PersonStatus string

const (
	PersonActive   PersonStatus = "active"
	PersonDeparted PersonStatus = "departed"
)

type EmploymentType string

const (
	EmploymentFullTime      EmploymentType = "full_time"
	EmploymentContractor    EmploymentType = "contractor"
	EmploymentBot           EmploymentType = "bot"
	EmploymentSharedAccount EmploymentType = "shared_account"
)

type Person struct {
	ID                uuid.UUID      `json:"id"`
	DisplayName       string         `json:"display_name"`
	Email             string         `json:"email"`
	Role              ActorRole      `json:"role"`
	TeamID            string         `json:"team_id"`
	EmploymentType    EmploymentType `json:"employment_type"`
	Status            PersonStatus   `json:"status"`
	DepartedAt        *time.Time     `json:"departed_at,omitempty"`
	NoticeDeliveredAt *time.Time     `json:"notice_delivered_at,omitempty"`
	NoticeClause      string         `json:"notice_clause"`
	CreatedAt         time.Time      `json:"created_at"`
}

type SourceName string

const (
	SourceGitHub   SourceName = "github"
	SourceJira     SourceName = "jira"
	SourceSlack    SourceName = "slack"
	SourceCustomer SourceName = "customer"
)

type SignalType string

const (
	SignalPRAuthored         SignalType = "pr_authored"
	SignalPRReviewed         SignalType = "pr_reviewed"
	SignalPRCoAuthored       SignalType = "pr_coauthored"
	SignalReviewComment      SignalType = "review_comment"
	SignalJiraIssue          SignalType = "jira_issue"
	SignalJiraEpic           SignalType = "jira_epic"
	SignalSlackMessage       SignalType = "slack_message"
	SignalCustomerFeedback   SignalType = "customer_feedback"
	SignalCustomerEscalation SignalType = "customer_escalation"
	SignalCustomerBug        SignalType = "customer_bug"
	SignalPreventionCatch    SignalType = "prevention_catch"
)

func (t SignalType) IsCustomerOutcomeSignal() bool {
	return t == SignalCustomerFeedback || t == SignalCustomerEscalation || t == SignalCustomerBug
}

// Signal is the normalized cross-seam contract (no raw payload stored).
type Signal struct {
	ID             uuid.UUID         `json:"id"`
	PersonID       *uuid.UUID        `json:"person_id,omitempty"`
	TeamID         string            `json:"team_id"`
	Source         SourceName        `json:"source"`
	SignalType     SignalType        `json:"signal_type"`
	ExternalID     string            `json:"external_id"`
	SourceRef      string            `json:"source_ref"`
	Summary        string            `json:"summary"`
	FeatureKey     string            `json:"feature_key,omitempty"`
	Metadata       map[string]any    `json:"metadata,omitempty"`
	OccurredAt     time.Time         `json:"occurred_at"`
	RetentionUntil time.Time         `json:"retention_until"`
	CreatedAt      time.Time         `json:"created_at"`
}

type IdentityStatus string

const (
	IdentityConfirmed         IdentityStatus = "confirmed"
	IdentityPendingReview     IdentityStatus = "pending_review"
	IdentityExcludedBot       IdentityStatus = "excluded_bot"
	IdentityExcludedShared    IdentityStatus = "excluded_shared"
	IdentityFlaggedContractor IdentityStatus = "flagged_contractor"
)

type ExternalIdentity struct {
	ID                 uuid.UUID      `json:"id"`
	Source             SourceName     `json:"source"`
	ExternalID         string         `json:"external_id"`
	DisplayLabel       string         `json:"display_label"`
	PersonID           *uuid.UUID     `json:"person_id,omitempty"`
	Status             IdentityStatus `json:"status"`
	CandidatePersonIDs []uuid.UUID    `json:"candidate_person_ids,omitempty"`
	ReviewedBy         string         `json:"reviewed_by,omitempty"`
	ReviewedAt         *time.Time     `json:"reviewed_at,omitempty"`
}

type SourceConfig struct {
	Source             SourceName `json:"source"`
	Enabled            bool       `json:"enabled"`
	AllowedScopes      []string   `json:"allowed_scopes"`
	DemotedContextOnly []string   `json:"demoted_context_only"`
	ManifestScopes     []ScopeDoc `json:"manifest_scopes"`
	UpdatedAt          time.Time  `json:"updated_at"`
}

type ScopeDoc struct {
	Scope       string `json:"scope"`
	Description string `json:"description"`
	ReadOnly    bool   `json:"read_only"`
}

type ConnectorManifest struct {
	Source      SourceName `json:"source"`
	DisplayName string     `json:"display_name"`
	ReadOnly    bool       `json:"read_only"`
	Scopes      []ScopeDoc `json:"scopes"`
	Boundary    string     `json:"boundary"`
}

type ImpactLink struct {
	ID                 uuid.UUID  `json:"id"`
	FeatureKey         string     `json:"feature_key"`
	WorkSignalID       uuid.UUID  `json:"work_signal_id"`
	OutcomeSignalID    *uuid.UUID `json:"outcome_signal_id,omitempty"`
	Provenance         string     `json:"provenance"`
	Confidence         string     `json:"confidence"`
	ConfirmationStatus string     `json:"confirmation_status"`
	RoleLabels         []string   `json:"role_labels"`
	CreatedAt          time.Time  `json:"created_at"`
}

type ProcessSignal struct {
	FeatureKey string `json:"feature_key"`
	Message    string `json:"message"`
	SourceRef  string `json:"source_ref"`
}

type ClaimCitation struct {
	ClaimID   uuid.UUID `json:"claim_id"`
	SignalID  uuid.UUID `json:"signal_id"`
	Excerpt   string    `json:"excerpt"`
	SourceRef string    `json:"source_ref"`
}

type ClaimAnnotation struct {
	ID        uuid.UUID `json:"id"`
	ClaimID   uuid.UUID `json:"claim_id"`
	PersonID  uuid.UUID `json:"person_id"`
	TeamID    string    `json:"team_id"`
	Body      string    `json:"body"`
	CreatedAt time.Time `json:"created_at"`
}

type ImpactClaim struct {
	ID                 uuid.UUID         `json:"id"`
	ReadoutID          uuid.UUID         `json:"readout_id"`
	PersonID           uuid.UUID         `json:"person_id"`
	TeamID             string            `json:"team_id"`
	Dimension          string            `json:"dimension"`
	FeatureKey         string            `json:"feature_key,omitempty"`
	Status             string            `json:"status"`
	Statement          string            `json:"statement"`
	ChainRoles         []string          `json:"chain_roles,omitempty"`
	ConfirmationStatus string            `json:"confirmation_status"`
	CorrectionReason   string            `json:"correction_reason,omitempty"`
	Citations          []ClaimCitation   `json:"citations"`
	Annotations        []ClaimAnnotation `json:"annotations,omitempty"`
	CreatedAt          time.Time         `json:"created_at"`
}

type ImpactReadout struct {
	ID                 uuid.UUID       `json:"id"`
	PersonID           uuid.UUID       `json:"person_id"`
	TeamID             string          `json:"team_id"`
	WindowStart        time.Time       `json:"window_start"`
	WindowEnd          time.Time       `json:"window_end"`
	SyntheticWatermark string          `json:"synthetic_watermark"`
	ProcessSignals     []ProcessSignal `json:"process_signals,omitempty"`
	Claims             []ImpactClaim   `json:"claims"`
	GeneratedAt        time.Time       `json:"generated_at"`
}

type ClaimFeedback struct {
	ID             uuid.UUID  `json:"id"`
	ClaimID        uuid.UUID  `json:"claim_id"`
	ReadoutID      uuid.UUID  `json:"readout_id"`
	Verdict        string     `json:"verdict"`
	Reason         string     `json:"reason,omitempty"`
	ActorID        uuid.UUID  `json:"actor_id"`
	ImpersonatedBy *uuid.UUID `json:"impersonated_by,omitempty"`
	OccurredAt     time.Time  `json:"occurred_at"`
}

type AuditLog struct {
	ID              uuid.UUID      `json:"id"`
	EventType       string         `json:"event_type"`
	ActorID         uuid.UUID      `json:"actor_id"`
	ActorRole       ActorRole      `json:"actor_role"`
	ImpersonatedBy  *uuid.UUID     `json:"impersonated_by,omitempty"`
	SubjectPersonID *uuid.UUID     `json:"subject_person_id,omitempty"`
	ResourceType    string         `json:"resource_type"`
	ResourceID      string         `json:"resource_id"`
	Details         map[string]any `json:"details,omitempty"`
	OccurredAt      time.Time      `json:"occurred_at"`
}

type LitigationHold struct {
	ID         uuid.UUID  `json:"id"`
	ScopeType  string     `json:"scope_type"`
	PersonID   *uuid.UUID `json:"person_id,omitempty"`
	Reason     string     `json:"reason"`
	Active     bool       `json:"active"`
	CreatedBy  uuid.UUID  `json:"created_by"`
	CreatedAt  time.Time  `json:"created_at"`
	ReleasedBy *uuid.UUID `json:"released_by,omitempty"`
	ReleasedAt *time.Time `json:"released_at,omitempty"`
}

type RetentionPolicy struct {
	RetentionDays     int       `json:"retention_days"`
	DepartedGraceDays int       `json:"departed_grace_days"`
	UpdatedAt         time.Time `json:"updated_at"`
}

type TeamAggregate struct {
	TeamID              string         `json:"team_id"`
	ActiveContributors  int            `json:"active_contributors"`
	LinkedFeatures      []string       `json:"linked_features"`
	OutcomePendingCount int            `json:"outcome_pending_count"`
	DimensionCounts     map[string]int `json:"dimension_counts"`
	ProcessSignals      []ProcessSignal `json:"process_signals,omitempty"`
	SyntheticWatermark  string         `json:"synthetic_watermark"`
}

type OrgAggregate struct {
	TotalContributors   int             `json:"total_contributors"`
	Teams               []TeamAggregate `json:"teams"`
	LinkedFeatureCount  int             `json:"linked_feature_count"`
	OutcomePendingCount int             `json:"outcome_pending_count"`
	SyntheticWatermark  string          `json:"synthetic_watermark"`
}
