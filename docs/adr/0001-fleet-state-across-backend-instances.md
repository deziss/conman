# ADR 0001: Fleet state across backend instances

- Status: accepted (spike S1, v1.9.0 backend)
- Date: 2026-12-11
- Context: the containerd and Namespaces enhancement roadmap (internal planning notes), section C "Fleet state shared across backend instances".

## Context

Agents push reports to a backend instance. Until now each instance kept the
fleet in memory (`AgentHandler.agents`) and wrote a JSON snapshot per agent to
the `agent_snapshots` table asynchronously. The Namespaces read model (Phase 3)
and the controllers planned for Phase 6 (replica groups) need one answer to
"what does the fleet look like" no matter which instance serves the request, and
one agreed owner for "who is allowed to reconcile".

Two deployments exist: SQLite (one instance, the default) and PostgreSQL behind
the scaled compose file with several instances. A browser WebSocket is pinned to
one instance, and per-agent log hubs dial the agent directly.

## Decision

1. **Read model from the shared snapshot table.** `workloads.DBFleet` reads the
   latest `agent_snapshots` rows. On PostgreSQL every instance serves the same
   scopes. The result is cached for 3 seconds with an `AsOf` stamp, and per-scope
   `fresh` is derived from the last report age (2 minute window).
   On SQLite the in-memory agent state (`AgentHandler.Fleet`) is used instead,
   because the single instance is authoritative there and fresher than the
   asynchronous snapshot write.
2. **Runtime events in an indexed table, live delivery from the table.**
   `runtime_events` is written by a buffered store (flush every 1 s or 200 rows,
   bounded queue, drops counted). Live subscribers do not receive pushed payloads
   from the writer. A `Stream` reads rows above its id cursor and publishes them
   to in-process subscribers. It is woken by: the local flush (any driver), a
   PostgreSQL `LISTEN conman_runtime_events` notification (payload is the row id),
   and a 2 second poll as the fallback. Because every instance reads the same
   table, an instance that did not ingest an event still delivers it.
3. **Leases with fencing tokens for controllers.** `controller_leases` rows are
   changed only by single conditional statements (`UPDATE ... WHERE expires_at < now`,
   `UPDATE ... WHERE holder = me`, insert). A takeover increments
   `fencing_token`, and `Renew`/`Release` must present the token. The lease
   works identically on SQLite and PostgreSQL, so `pg_try_advisory_lock` was not
   needed. A single SQLite instance always holds its own lease without
   contention.
4. **Log hubs stay per instance.** They dial agents directly and serve one
   browser connection. Nothing in this ADR moves them.

## Alternatives considered

- **Per-instance in-memory state with forwarding between instances.** Rejected:
  it needs a new peer protocol and still loses state on restart.
- **Publishing event payloads in `NOTIFY`.** Rejected: Postgres limits payloads to
  8000 bytes, and a dropped notification would lose data. Notifying with an id
  and reading the row keeps the table as the source of truth.
- **`pg_try_advisory_lock` for leadership.** Deferred: it is session-bound and
  needs a pinned connection. The table lease is portable and testable on SQLite.

## Consequences

- Event delivery latency on PostgreSQL is the notify round trip, usually well
  under 100 ms. Without LISTEN it is at most 2 seconds.
- Ordering across instances is by row id as committed. Two instances committing
  out of order can make a lower id appear after a higher one. The stream does not
  reorder; events are for observation, not accounting.
- Events dropped by a full write queue are never stored. The restart count
  therefore also comes from `RestartCount` increases in reports (`source=report`),
  and the rollup takes the larger of the two counts, not their sum.
- `EVENTS_RETENTION` bounds the table (default 7 days, hourly prune).
- The snapshot path can drop a write when its queue is full, which can make the
  DB-backed view stale on PostgreSQL under load. This is an existing behaviour of
  the report writer, not changed here.

## Verification status

Covered by unit tests on SQLite: the store flush rules, the stream cursor and
filters, poll fallback, the lease contention race (two holders, 20 rounds, file
database), takeover and stale-token rejection.

**Verified on PostgreSQL in CI** (job `backend-postgres-multi`, package
`internal/multiinstance` plus `events/stream_pg_integration_test.go`): two
connection pools standing in for two instances contend for the lease, with a
5-second stress run that never sees two live holders; takeover and stale-token
fencing; replica controller leadership and a stale leader fenced mid-pass; one
instance's snapshot read by the other's read model; and runtime events
delivered across instances by LISTEN/NOTIFY alone, plus the poll fallback.

**Still not verified:** the full scaled compose stack (Kong in front of several
real server processes), clock skew between machines, and the snapshot
first-then-create race between instances in `persistSnapshot`.
