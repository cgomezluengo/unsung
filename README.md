# Unsung

Unsung surfaces the impact that normally goes unseen: it links a person's work
to outcomes stakeholders and customers actually cared about, confirmed by their
manager — framed as recognition and retention, never ranking or firing.

**Anti-goals, on purpose:** no rankings, no leaderboards, no per-person export,
no automated firing decisions, no scores. Every claim in a read-out cites the
specific signal it came from — no uncited claims, ever.

## Status: pre-code, actively designed

There is no application code in this repository yet. Unsung is currently a
fully-specified design: product requirements, architecture, governance rules,
and a fixture-only build backlog, all worked out before a line of product code
gets written — deliberately (see [Why AGPL-3.0](#why-agpl-30) and
[How to self-host](#how-to-self-host) below for what that means for you today).

## Architecture, at a glance

Three independent seams:

- **Signal store** — connectors (GitHub, Slack, Jira, customer feedback) each
  emit a normalized `Signal` (who, when, type, source-reference, payload
  summary). Nothing the workplace can't already see: DMs and private channels
  are never ingestible.
- **Impact Engine** — takes a person's signals over a window and produces an
  Impact Read-out: a small set of explainable claims, each citing the signals
  behind it. Never invents a claim without a backing signal.
- **Governance layer** — per-claim manager confirmation (no bulk-confirm),
  audit log, and the guardrails that keep the product decision-support, not an
  automated decision: no rankings, no export, no scores.

A **Burnout Engine** is designed but deliberately not activated in V1 — it's
employee-sovereign by design (the organization never learns who may be at
risk, not even in aggregate) and stays out of any impact/retention view.

## Why AGPL-3.0

Unsung is licensed AGPL-3.0 so that anyone — including a CHRO's own IT/security
team — can audit exactly what the signal engine reads and how the Impact
Engine derives a claim. That's a stronger answer to "is this surveillance?"
than any contract clause. AGPL also means a SaaS competitor can't fork this,
run it as a hosted service, and keep their changes closed — they'd have to
publish back. Running it internally, unmodified or modified, stays free of
that obligation.

## How to self-host

Not yet runnable — the containerized self-host path (`docker-compose.yml`,
covering the app + Postgres) ships alongside the first buildable slice of the
roadmap. This section will be replaced with real clone-and-run instructions
once that lands.

## Live demo

Coming soon — a link will go here once a fixture-data instance is live.

## Talk to me

Want a walkthrough? Book time here: `<TODO: cal.com link>` — no cold outreach
happens from this project; this is the only ask-first channel.

## Contributing

Not accepting external PRs yet. Open an issue to discuss ideas or questions in
the meantime.

## License

[GNU Affero General Public License v3.0](LICENSE).
