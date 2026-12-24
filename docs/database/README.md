# Database Documentation

This directory contains database architecture and design for the Digital Bank Platform.

## Overview

The database architecture follows a **per-service database** pattern with PostgreSQL clusters. Each microservice owns its database with no cross-service direct access.

## Architecture

### Write-First CQRS

Each service maintains:
- **Primary database**: For write operations and source of truth
- **Read replicas**: For read-only queries (after warm-up)
- **Cache layer**: For frequently accessed data (Redis)

```
    App
     │
     │ (writes)
     ▼
  Primary (PostgreSQL) ←─── Outbox (events)
     │
     │ (syncs)
     ▼
  Replica (PostgreSQL) →─── Cache (Redis)
     │                       │
     │                       │
  (reads)              Consumes events
     │                    └───► Updates read model
```

## Database Per Service

| Service | Database | Purpose |
|--------|----------|---------|
| `api-gateway` | `gateway` | Sessions, rate limits, API keys |
| `identity-service` | `identity` | Users, sessions, MFA, devices |
| `user-service` | `users` | Customer profiles, KYC data |
| `account-service` | `accounts` | Checking account metadata |
| `ledger-service` | `ledgers` | Ledger entries, customer accounts, hot accounts |
| `transaction-service` | `transactions` | Transfer records, pending items |
| `pix-service` | `pix` | Pix keys, dynamic QR codes |
| `payment-service` | `payments` | Bill payments, scheduled payments |
| `card-service` | `cards` | Card metadata, PINs, controls |
| `credit-service` | `credit` | Credit limits, invoices, installments |
| `statement-service` | `statements` | Statement projections (read model) |
| `notification-service` | `notifications` | Notification preferences, queues |

## Table Naming Convention

```
{Domain}Table

Examples:
- users_customers
- accounts_checking
- ledgers_entries
- transactions_transfers
- pix_keys
- cards_cards
```

## Table Structure Patterns

### Entity Tables (Primary)

```sql
CREATE TABLE IF NOT EXISTS users_customers (
  id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  customer_id CHAR(20) NOT NULL UNIQUE,
  name VARCHAR(255) NOT NULL,
  document_type VARCHAR(20) NOT NULL,
  document_number VARCHAR(30) NOT NULL,
  status VARCHAR(20) NOT NULL DEFAULT 'pending',
  cell_id VARCHAR(50),
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  CONSTRAINT fk_cell FOREIGN KEY (cell_id) REFERENCES cells(id)
);
```

### Journal Tables (Audit Trail)

```sql
CREATE TABLE IF NOT EXISTS users_journal (
  id BIGSERIAL PRIMARY KEY,
  table_name VARCHAR(50) NOT NULL,
  record_id CHAR(36) NOT NULL,
  column_name VARCHAR(50),
  old_value TEXT,
  new_value TEXT,
  reason VARCHAR(100),
  performed_by VARCHAR(50),
  occurred_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  cell_id VARCHAR(50)
);
CREATE INDEX idx_journal_table_record ON users_journal(table_name, record_id);
```

### Ledger Tables

Money is stored as `BIGINT` minor units, never `NUMERIC` or floats. Postings are signed: positive credits an account, negative debits it.

| Table | Purpose |
|---|---|
| `ledger_accounts` | Accounts (`CUSTOMER` with an overdraft floor, or `INTERNAL`) |
| `journal_entries` | Append-only entries, unique `idempotency_key` + request `fingerprint`, `reverses_entry_id` (unique: one reversal per entry) |
| `postings` | Signed amounts per account per entry |
| `balances` | Snapshot: `posted` (sum of postings) and `pending` (active holds), updated in the same transaction |
| `holds` | Two-phase reservations (`ACTIVE` → `CAPTURED` / `RELEASED`) |
| `outbox` | Events waiting to be published |

The database enforces the core rules as a second line of defense:

- a deferred constraint trigger rejects any entry whose postings do not sum to zero or mix currencies;
- triggers make `journal_entries` and `postings` append-only.

Full schema: [`services/ledger-service/migrations/0001_init.up.sql`](../../services/ledger-service/migrations/0001_init.up.sql).

## Partitioning Strategy

### Time-Based Partitioning (Monthly)

Large tables are partitioned by month:

```sql
CREATE TABLE IF NOT EXISTS ledgers_entries_2025_01 (
  -- Same schema as main table
  CONSTRAINT pk_ledger PRIMARY KEY (id)
) PARTITION BY RANGE (posted_at) (
  RANGE (POSTED_AT FROM '2025-01-01' TO '2025-02-01')
);
```

Monthly partitions are:
- Dropped after 2 years (retention policy)
- Archived to cold storage (S3/GCS)

### Customer-Based Partitioning (Logical Sharding)

Customers are hashed into 4,096 logical shards. Data is routed accordingly:

```sql
SELECT modulo(customer_id_hash, 4096) AS shard_id;
```

### Customer-Based Sharding (Physical)

Shards are distributed across cells:

```
Customer → Shard ID → Cell → Database
```

## Index Strategy

### Primary Keys

All tables have PRIMARY KEY constraints with auto-generated IDs:
- PostgreSQL UUIDs for main entities
- BIGSERIAL/SEQ for journal entries
- UPPERCASE table name prefix for clarity

### Secondary Indexes

Created only when:
1. Used in WHERE, JOIN, or ORDER BY clauses
2. Selectivity > 5%
3. Cover index for INCLUDE columns
4. Composite indexes for common query patterns

Example:
```sql
CREATE INDEX IF NOT EXISTS idx_accounts_customer_status
ON accounts_checks (customer_id, status);
```

## Read Replicas

### Configuration

```bash
# Database URL with replica host
DB_URL="postgresql://user:pass@host:5432/db?sslmode=require"
DB_READ_URL="postgresql://user:pass@replica-host:5432/db?sslmode=require"
```

### Routing

- **Writes**: Always routed to primary (connection pool, service config)
- **Reads**: Default to read replicas, fall back to primary during promotion

### Replication Lag

Read queries are rejected if lag exceeds threshold (default 5 seconds):

```sql
SELECT pg_stat_get_replication(lag)
```

## Connection Management

### PgBouncer

Pooling layer between services and databases:

```yaml
# services/identity-service/docker-compose.override.yml
identity-service:
  depends_on:
    - pgbouncer
  environment:
    - DATABASE_URL=postgresql://pgbouncer/db
    - DB_MAX_OPEN_CONNS=25
    - DB_MAX_IDLE_CONNS=10

pgbouncer:
  environment:
    - Databases=identity=host/db
    - PoolMode=transaction
    - DefaultPoolSize=50
    - MaxClientConn lifetime=1h
    - MaxDBClientConn=100
```

### Connection Pool Sizing

| Metric | Formula |
|--------|---------|
| `max_connections` | (CPU cores × 4) × concurrency factor |
| `max_cached_connections` | `max_connections` × 2 |
| `max_db_connections` | 1 per primary per shard |
| `default_pool_size` | `max_connections` / `num_shards` |

**Every service refuses to start with `DB_MAX_CONNS` below 2** (or not a whole number, or `0`). A pool of one deadlocks as soon as a request holds a connection (a transaction, an advisory lock) and needs a second one (a lookup, an outbox write), and it fails only under load. `packages/go-platform/postgres.Connect` reads `DB_MAX_CONNS`; unset means the driver default (the larger of 4 and the number of CPUs). The error names the variable, for example `postgres: DB_MAX_CONNS=1 is too small: use at least 2`. `ConnectMax` applies the same rule to an explicit size.

## Migration Strategy

- Each service embeds its SQL files (`services/<service>/migrations/NNNN_name.up.sql`) and applies them on startup with `packages/go-platform/postgres.Migrate`.
- Applied versions are tracked in `schema_migrations`; a Postgres advisory lock makes concurrent replicas safe.
- Migrations are forward-only. A bad change is fixed with a new migration (expand/contract for breaking changes).
- Integration tests run every migration on a fresh database (`packages/go-platform/pgtest`).

### Indexes on existing tables: `CREATE INDEX CONCURRENTLY`

A plain `CREATE INDEX` blocks every write to the table until it finishes. In a migration, an index on a table that already exists (so it may be big and busy) is therefore built with `CREATE INDEX CONCURRENTLY`. Postgres refuses `CONCURRENTLY` inside a transaction, and `Migrate` wraps each file in one, so such a migration is written like this:

```sql
-- migrate:no-transaction
CREATE INDEX CONCURRENTLY IF NOT EXISTS boxes_name ON boxes (name);
```

- The first line must be exactly `-- migrate:no-transaction`. `Migrate` then runs the file outside a transaction and records the version afterwards.
- The file holds **one statement** only (put a second index in the next migration). `DROP INDEX CONCURRENTLY IF EXISTS ...` follows the same form.
- Always `IF NOT EXISTS`: the run and the record are not atomic, so a crash between them just runs it again.
- If a build fails half way (duplicate rows for a unique index, a cancelled statement), Postgres leaves an `INVALID` index. On the next start `Migrate` drops that invalid index and builds it again, so the retry does not skip it.
- An index on a table created by the same migration can stay a plain `CREATE INDEX` (the table is empty and unused).

**The rule is enforced.** `TestRepositoryMigrationsFollowTheRules` (`packages/go-platform/postgres/lint_test.go`) fails if a migration after the baseline has a plain `CREATE INDEX` on an existing table, uses `CONCURRENTLY` without the marker, or puts several statements in a no-transaction file. `Migrate` also refuses the last two at run time. Migrations up to the version in `legacyMigrations` (one per service, the last one before this rule) are grandfathered; a service that is not in that map has no exception. Do not raise the baseline to silence the test.

### Retention of idempotency keys

Keys are not kept forever (ADR-0016). `savings-service` deletes the keys of `SetSchedule` (`schedule_requests`) older than `SCHEDULE_REQUESTS_RETENTION` (a Go duration, default `720h` = 30 days, minimum `24h`; a shorter value stops the service at start). It deletes keys only: a schedule lives in `boxes` and is never touched. After a key is deleted, repeating that old request is treated as a new one, which is why the window is far longer than any client retry. The job runs hourly through `postgres.RunRetention`, in batches of 1000; the metric `retention_deleted_rows_total{rule="schedule_requests"}` counts the rows.

## Backup Strategy

### Physical Backups

```bash
# Daily full backup with WAL archiving
0 0 * * * /scripts/backup-databases.sh
```

### Point-in-Time Recovery

- WAL archiving to object storage
- RPO (Recovery Point Objective): < 1 hour
- RTO (Recovery Time Objective): < 30 minutes

### Retention

| Backup Type | Retention |
|------------|-----------|
| Daily full | 7 days |
| Incremental | 7 days |
| Monthly full | 12 months |
| Quarterly full | 7 years |

## Monitoring

### Metrics

- `database_connections_usedactive` / `database_connections_usedmax` (target: < 80%)
- `pg_stat_database_tup_inserted` rate (queries/sec)
- `pg_stat_replication_replay_lag` (seconds)
- `pg_locks` count (deadlocks: 0)
- `pg_stat_statements` (slow queries, execution time)

### Alerts

| Metric | Warning | Critical |
|--------|---------|----------|
| Connection utilization | > 70% | > 90% |
| Replication lag | > 10s | > 30s |
| Lock waits | > 1/min | > 5/min |
| Deadlocks | > 0 | Any |

## Security

### Authentication

- SCRAM authentication (PostgreSQL)
- TLS for all connections (server-side certificate)

### Encryption

- All sensitive columns encrypted at rest:
  - customer_name
  - document_number
  - password
  - card_pin
- TDE (Transparent Data Encryption) for full database

### Access Control

- Role-based access control (RBAC)
- Service accounts with least privilege
- Connection pool credentials rotated quarterly

## Disaster Recovery

### Strategy

| Service | Architecture | RTO | RPO |
|--------|--------------|----|----|
| Ledger | 3-way sync + async backup | < 5 min | 0 |
| Transaction | 2-way sync + async backup | < 15 min | < 5 min |
| Identity | 2-way sync + async backup | < 30 min | < 10 min |
| Others | Primary + replica | < 60 min | < 15 min |

### Testing

Quarterly failover drills:
1. Primary instance fails
2. Measure failover time
3. Verify data consistency
4. Document any issues

## Directory Structure

| File | Description |
|------|-------------|
| [README.md](README.md) | This database documentation |
| schema.md | Database schema design patterns |
| migrations.md | Migration strategy and tools |
| backups.md | Backup and recovery procedures |
| monitoring.md | Database monitoring and alerting |
| security.md | Database security practices |
| ledger.md | Ledger database design |
