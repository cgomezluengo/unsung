-- Unsung Initial Schema (PostgreSQL 16)
-- Enforces:
--   * Normalized Signal boundary (no raw_payload column)
--   * Customer signals attach to features/work, never Persons
--   * Evidence Invariant (claim_citations -> signals ON DELETE RESTRICT; cascades clean claims first)
--   * Immutable audit_logs (trigger blocks UPDATE/DELETE)
--   * Routine retention capped at 365 days rolling (litigation_holds override auto-expiry)
--   * Row-Level Security (RLS) via non-superuser role unsung_app + app.actor_* GUCs

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'unsung_app') THEN
        CREATE ROLE unsung_app NOLOGIN;
    END IF;
END $$;

CREATE TABLE IF NOT EXISTS persons (
    id UUID PRIMARY KEY,
    display_name TEXT NOT NULL,
    email TEXT NOT NULL DEFAULT '',
    role TEXT NOT NULL CHECK (role IN ('employee', 'manager', 'chro', 'ceo', 'admin')),
    team_id TEXT NOT NULL,
    employment_type TEXT NOT NULL DEFAULT 'full_time' CHECK (employment_type IN ('full_time', 'contractor', 'bot', 'shared_account')),
    status TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'departed')),
    departed_at TIMESTAMPTZ,
    notice_delivered_at TIMESTAMPTZ,
    notice_clause TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_persons_team ON persons (team_id);
CREATE INDEX IF NOT EXISTS idx_persons_status_departed ON persons (status, departed_at);

CREATE TABLE IF NOT EXISTS external_identities (
    id UUID PRIMARY KEY,
    source TEXT NOT NULL CHECK (source IN ('github', 'jira', 'slack', 'customer')),
    external_id TEXT NOT NULL,
    display_label TEXT NOT NULL,
    person_id UUID REFERENCES persons(id) ON DELETE SET NULL,
    status TEXT NOT NULL CHECK (status IN ('confirmed', 'pending_review', 'excluded_bot', 'excluded_shared', 'flagged_contractor')),
    candidate_person_ids JSONB NOT NULL DEFAULT '[]'::jsonb,
    reviewed_by TEXT NOT NULL DEFAULT '',
    reviewed_at TIMESTAMPTZ,
    UNIQUE (source, external_id)
);

CREATE INDEX IF NOT EXISTS idx_external_identities_person ON external_identities (person_id);
CREATE INDEX IF NOT EXISTS idx_external_identities_status ON external_identities (status);

CREATE TABLE IF NOT EXISTS source_configs (
    source TEXT PRIMARY KEY CHECK (source IN ('github', 'jira', 'slack', 'customer')),
    enabled BOOLEAN NOT NULL DEFAULT TRUE,
    allowed_scopes JSONB NOT NULL DEFAULT '[]'::jsonb,
    demoted_context_only JSONB NOT NULL DEFAULT '[]'::jsonb,
    manifest_scopes JSONB NOT NULL DEFAULT '[]'::jsonb,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS signals (
    id UUID PRIMARY KEY,
    person_id UUID REFERENCES persons(id) ON DELETE CASCADE,
    team_id TEXT NOT NULL DEFAULT '',
    source TEXT NOT NULL CHECK (source IN ('github', 'jira', 'slack', 'customer')),
    signal_type TEXT NOT NULL CHECK (signal_type IN (
        'pr_authored', 'pr_reviewed', 'pr_coauthored', 'review_comment',
        'jira_issue', 'jira_epic', 'slack_message',
        'customer_feedback', 'customer_escalation', 'customer_bug', 'prevention_catch'
    )),
    external_id TEXT NOT NULL,
    source_ref TEXT NOT NULL,
    summary TEXT NOT NULL,
    feature_key TEXT NOT NULL DEFAULT '',
    metadata JSONB NOT NULL DEFAULT '{}'::jsonb,
    occurred_at TIMESTAMPTZ NOT NULL,
    retention_until TIMESTAMPTZ NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (source, external_id),
    CONSTRAINT chk_customer_signal_no_person CHECK (
        (signal_type IN ('customer_feedback', 'customer_escalation', 'customer_bug') AND person_id IS NULL)
        OR
        (signal_type NOT IN ('customer_feedback', 'customer_escalation', 'customer_bug'))
    )
);

CREATE INDEX IF NOT EXISTS idx_signals_person_occurred ON signals (person_id, occurred_at);
CREATE INDEX IF NOT EXISTS idx_signals_feature ON signals (feature_key);
CREATE INDEX IF NOT EXISTS idx_signals_retention ON signals (retention_until);
CREATE INDEX IF NOT EXISTS idx_signals_source ON signals (source);

CREATE TABLE IF NOT EXISTS impact_links (
    id UUID PRIMARY KEY,
    feature_key TEXT NOT NULL,
    work_signal_id UUID NOT NULL REFERENCES signals(id) ON DELETE RESTRICT,
    outcome_signal_id UUID REFERENCES signals(id) ON DELETE RESTRICT,
    provenance TEXT NOT NULL CHECK (provenance IN ('explicit')),
    confidence TEXT NOT NULL,
    confirmation_status TEXT NOT NULL DEFAULT 'proposed' CHECK (confirmation_status IN ('proposed', 'confirmed', 'rejected')),
    role_labels JSONB NOT NULL DEFAULT '[]'::jsonb,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_impact_links_feature ON impact_links (feature_key);
CREATE INDEX IF NOT EXISTS idx_impact_links_work_signal ON impact_links (work_signal_id);
CREATE INDEX IF NOT EXISTS idx_impact_links_outcome_signal ON impact_links (outcome_signal_id);

CREATE TABLE IF NOT EXISTS impact_readouts (
    id UUID PRIMARY KEY,
    person_id UUID NOT NULL REFERENCES persons(id) ON DELETE CASCADE,
    team_id TEXT NOT NULL,
    window_start TIMESTAMPTZ NOT NULL,
    window_end TIMESTAMPTZ NOT NULL,
    synthetic_watermark TEXT NOT NULL,
    process_signals JSONB NOT NULL DEFAULT '[]'::jsonb,
    generated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_impact_readouts_person_gen ON impact_readouts (person_id, generated_at DESC);
CREATE INDEX IF NOT EXISTS idx_impact_readouts_team ON impact_readouts (team_id);

CREATE TABLE IF NOT EXISTS impact_claims (
    id UUID PRIMARY KEY,
    readout_id UUID NOT NULL REFERENCES impact_readouts(id) ON DELETE CASCADE,
    person_id UUID NOT NULL REFERENCES persons(id) ON DELETE CASCADE,
    team_id TEXT NOT NULL,
    dimension TEXT NOT NULL CHECK (dimension IN ('shipping', 'review_mentorship', 'cross_team', 'delivery_flow', 'prevention')),
    feature_key TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL CHECK (status IN ('linked', 'outcome_pending')),
    statement TEXT NOT NULL,
    chain_roles JSONB NOT NULL DEFAULT '[]'::jsonb,
    confirmation_status TEXT NOT NULL DEFAULT 'pending' CHECK (confirmation_status IN ('pending', 'accurate', 'wrong')),
    correction_reason TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_impact_claims_readout ON impact_claims (readout_id);
CREATE INDEX IF NOT EXISTS idx_impact_claims_person ON impact_claims (person_id);

CREATE TABLE IF NOT EXISTS claim_citations (
    claim_id UUID NOT NULL REFERENCES impact_claims(id) ON DELETE CASCADE,
    signal_id UUID NOT NULL REFERENCES signals(id) ON DELETE RESTRICT,
    excerpt TEXT NOT NULL,
    source_ref TEXT NOT NULL,
    PRIMARY KEY (claim_id, signal_id)
);

CREATE INDEX IF NOT EXISTS idx_claim_citations_signal ON claim_citations (signal_id);

CREATE TABLE IF NOT EXISTS claim_feedback (
    id UUID PRIMARY KEY,
    claim_id UUID NOT NULL REFERENCES impact_claims(id) ON DELETE CASCADE,
    readout_id UUID NOT NULL REFERENCES impact_readouts(id) ON DELETE CASCADE,
    verdict TEXT NOT NULL CHECK (verdict IN ('accurate', 'wrong')),
    reason TEXT NOT NULL DEFAULT '',
    actor_id UUID NOT NULL,
    impersonated_by UUID,
    occurred_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT chk_wrong_requires_reason CHECK (
        verdict = 'accurate' OR (verdict = 'wrong' AND length(btrim(reason)) > 0)
    )
);

CREATE INDEX IF NOT EXISTS idx_claim_feedback_claim ON claim_feedback (claim_id, occurred_at DESC);

CREATE TABLE IF NOT EXISTS claim_annotations (
    id UUID PRIMARY KEY,
    claim_id UUID NOT NULL REFERENCES impact_claims(id) ON DELETE CASCADE,
    person_id UUID NOT NULL REFERENCES persons(id) ON DELETE CASCADE,
    team_id TEXT NOT NULL,
    body TEXT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_claim_annotations_claim ON claim_annotations (claim_id, created_at ASC);

CREATE TABLE IF NOT EXISTS audit_logs (
    id UUID PRIMARY KEY,
    event_type TEXT NOT NULL,
    actor_id UUID NOT NULL,
    actor_role TEXT NOT NULL,
    impersonated_by UUID,
    subject_person_id UUID,
    resource_type TEXT NOT NULL,
    resource_id TEXT NOT NULL,
    details JSONB NOT NULL DEFAULT '{}'::jsonb,
    occurred_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_audit_logs_actor_occurred ON audit_logs (actor_id, occurred_at DESC);
CREATE INDEX IF NOT EXISTS idx_audit_logs_subject_occurred ON audit_logs (subject_person_id, occurred_at DESC);
CREATE INDEX IF NOT EXISTS idx_audit_logs_event_occurred ON audit_logs (event_type, occurred_at DESC);

CREATE OR REPLACE FUNCTION prevent_audit_log_mutation()
RETURNS TRIGGER AS $$
BEGIN
    RAISE EXCEPTION 'audit_logs are immutable and cannot be updated or deleted';
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS audit_logs_immutable_trg ON audit_logs;
CREATE TRIGGER audit_logs_immutable_trg
    BEFORE UPDATE OR DELETE ON audit_logs
    FOR EACH ROW EXECUTE FUNCTION prevent_audit_log_mutation();

CREATE TABLE IF NOT EXISTS litigation_holds (
    id UUID PRIMARY KEY,
    scope_type TEXT NOT NULL CHECK (scope_type IN ('org', 'person')),
    person_id UUID,
    reason TEXT NOT NULL,
    active BOOLEAN NOT NULL DEFAULT TRUE,
    created_by UUID NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    released_by UUID,
    released_at TIMESTAMPTZ
);

CREATE INDEX IF NOT EXISTS idx_litigation_holds_active ON litigation_holds (active, scope_type, person_id);

CREATE TABLE IF NOT EXISTS retention_policies (
    id INT PRIMARY KEY DEFAULT 1 CHECK (id = 1),
    retention_days INT NOT NULL DEFAULT 365 CHECK (retention_days > 0 AND retention_days <= 365),
    departed_grace_days INT NOT NULL DEFAULT 30 CHECK (departed_grace_days > 0 AND departed_grace_days <= 30),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

INSERT INTO retention_policies (id, retention_days, departed_grace_days)
VALUES (1, 365, 30)
ON CONFLICT (id) DO NOTHING;

-- Grant permissions to non-superuser app role
GRANT USAGE ON SCHEMA public TO unsung_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON
    persons, external_identities, source_configs, signals, impact_links,
    impact_readouts, impact_claims, claim_citations, claim_feedback,
    claim_annotations, litigation_holds, retention_policies
TO unsung_app;
GRANT SELECT, INSERT ON audit_logs TO unsung_app;

-- Row-Level Security (RLS) enforced on per-person tables
ALTER TABLE signals ENABLE ROW LEVEL SECURITY;
ALTER TABLE signals FORCE ROW LEVEL SECURITY;

ALTER TABLE impact_readouts ENABLE ROW LEVEL SECURITY;
ALTER TABLE impact_readouts FORCE ROW LEVEL SECURITY;

ALTER TABLE impact_claims ENABLE ROW LEVEL SECURITY;
ALTER TABLE impact_claims FORCE ROW LEVEL SECURITY;

ALTER TABLE claim_annotations ENABLE ROW LEVEL SECURITY;
ALTER TABLE claim_annotations FORCE ROW LEVEL SECURITY;

-- Signals RLS:
--   * chro, admin, system: full access
--   * manager: own team_id (and customer signals attached to features)
--   * employee: own signals only
--   * ceo: aggregate views only (no per-person rows)
DROP POLICY IF EXISTS signals_actor_policy ON signals;
CREATE POLICY signals_actor_policy ON signals
    USING (
        current_setting('app.actor_role', true) IN ('chro', 'admin', 'system')
        OR (
            current_setting('app.actor_role', true) = 'manager'
            AND (team_id = current_setting('app.actor_team_id', true) OR person_id IS NULL)
        )
        OR (
            current_setting('app.actor_role', true) = 'employee'
            AND person_id::text = current_setting('app.actor_person_id', true)
        )
    )
    WITH CHECK (
        current_setting('app.actor_role', true) IN ('chro', 'admin', 'system')
    );

DROP POLICY IF EXISTS impact_readouts_actor_policy ON impact_readouts;
CREATE POLICY impact_readouts_actor_policy ON impact_readouts
    USING (
        current_setting('app.actor_role', true) IN ('chro', 'admin', 'system')
        OR (
            current_setting('app.actor_role', true) = 'manager'
            AND team_id = current_setting('app.actor_team_id', true)
        )
        OR (
            current_setting('app.actor_role', true) = 'employee'
            AND person_id::text = current_setting('app.actor_person_id', true)
        )
    )
    WITH CHECK (
        current_setting('app.actor_role', true) IN ('chro', 'admin', 'system')
    );

DROP POLICY IF EXISTS impact_claims_actor_policy ON impact_claims;
CREATE POLICY impact_claims_actor_policy ON impact_claims
    USING (
        current_setting('app.actor_role', true) IN ('chro', 'admin', 'system')
        OR (
            current_setting('app.actor_role', true) = 'manager'
            AND team_id = current_setting('app.actor_team_id', true)
        )
        OR (
            current_setting('app.actor_role', true) = 'employee'
            AND person_id::text = current_setting('app.actor_person_id', true)
        )
    )
    WITH CHECK (
        current_setting('app.actor_role', true) IN ('chro', 'admin', 'system')
        OR (
            current_setting('app.actor_role', true) = 'manager'
            AND team_id = current_setting('app.actor_team_id', true)
        )
    );

DROP POLICY IF EXISTS claim_annotations_actor_policy ON claim_annotations;
CREATE POLICY claim_annotations_actor_policy ON claim_annotations
    USING (
        current_setting('app.actor_role', true) IN ('chro', 'admin', 'system')
        OR (
            current_setting('app.actor_role', true) = 'manager'
            AND team_id = current_setting('app.actor_team_id', true)
        )
        OR (
            current_setting('app.actor_role', true) = 'employee'
            AND person_id::text = current_setting('app.actor_person_id', true)
        )
    )
    WITH CHECK (
        current_setting('app.actor_role', true) IN ('chro', 'admin', 'system')
        OR (
            current_setting('app.actor_role', true) = 'employee'
            AND person_id::text = current_setting('app.actor_person_id', true)
        )
    );
