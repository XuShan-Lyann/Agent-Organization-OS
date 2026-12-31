// Copyright 2025 The OpenAgent Authors. All Rights Reserved.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//      http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

package commandcenter

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

type Store struct {
	db  *sql.DB
	now func() time.Time
	// actorVerifier re-reads the host account behind a personal access token.
	// It is installed by the host integration; a nil verifier is allowed only
	// for isolated package tests and internal fixtures.
	actorVerifier ActorVerifier
	// secrets resolves opaque credential references for the SSH connector. It
	// is supplied by the host and is never persisted in the database.
	secrets SecretResolver
	// containerRuntime optionally configures a host-verified OCI CLI
	// (docker/podman) for IsolationContainer local adapters.
	containerRuntime *ContainerRuntimeConfig
	// lifetimeDir stores per-execution OS lifetime lock files for durable
	// non-container local executions so orphaned runs can be confirmed safely.
	lifetimeDir string
	// Serialize recovery passes and advance the local lock scan only on commit.
	recoveryMu    sync.Mutex
	recoveryAfter autoRecoveryCandidate
	// mu guards in-process executions only. Event readers have a separate
	// bounded, process-local admission/wakeup registry.
	mu        sync.Mutex
	running   map[string]*runningExecution
	verifying map[string]chan struct{}
	// adapterRunning counts in-flight executions per adapter. It is reserved
	// only after the durable running row commits and released once the outcome
	// is processed, so a failed commit never consumes a slot and a replayed
	// receipt never needs one.
	adapterRunning map[string]int
	adapterWaiters map[string]int
	adapterMetrics map[string]*adapterMetric
	queueChanged   map[string]chan struct{}
	subRunning     map[string]int
	subWaiters     map[string]int
	subChanged     map[string]chan struct{}
	eventStreams   eventStreamRegistry
	// retentionMu guards the daily audit-retention throttle. Retention runs in
	// the MCP call path at most once per interval; the database transaction is
	// not held while deciding whether to run.
	retentionMu   sync.Mutex
	lastRetention time.Time
	// done closes when the store shuts down so long-lived readers, including
	// project event streams, stop before the database is closed.
	done      chan struct{}
	closeOnce sync.Once
}

// Open opens a dedicated control-plane database. One connection serializes
// writes within this process, while version checks protect business mutations.
// The caller must choose a trusted database path, never one supplied by Agents.
func Open(path string) (*Store, error) {
	return OpenWithSecrets(path, nil)
}

// OpenWithSecrets additionally supplies the host's credential resolver for the
// SSH connector. Without a resolver, SSH adapters can be registered but their
// health check and execution fail closed.
func OpenWithSecrets(path string, secrets SecretResolver) (*Store, error) {
	if strings.TrimSpace(path) == "" {
		return nil, ErrInvalid
	}
	db, err := openSQLiteDB(path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	// Migrations rebuild tables to widen CHECK constraints. SQLite refuses to
	// drop a parent table while foreign keys are enforced, so enforcement is
	// disabled only for the migration transaction and verified before commit.
	for _, query := range []string{"PRAGMA foreign_keys = OFF", "PRAGMA busy_timeout = 5000"} {
		if _, err := db.Exec(query); err != nil {
			db.Close()
			return nil, err
		}
	}
	if err := migrate(db); err != nil {
		db.Close()
		return nil, err
	}
	if _, err := db.Exec("PRAGMA foreign_keys = ON"); err != nil {
		db.Close()
		return nil, err
	}
	lifetimeDir := resolveSQLiteLifetimeDir(path)
	return &Store{db: db, now: time.Now, secrets: secrets, lifetimeDir: lifetimeDir, running: make(map[string]*runningExecution), adapterRunning: make(map[string]int), adapterWaiters: make(map[string]int), adapterMetrics: make(map[string]*adapterMetric), queueChanged: make(map[string]chan struct{}), subRunning: make(map[string]int), subWaiters: make(map[string]int), subChanged: make(map[string]chan struct{}), done: make(chan struct{})}, nil
}

// resolveSQLiteLifetimeDir resolves the directory holding per-execution OS
// lifetime lock files for plain paths and disk-backed SQLite file: URIs.
// Pure in-memory databases return "".
func resolveSQLiteLifetimeDir(dsn string) string {
	trimmed := strings.TrimSpace(dsn)
	if trimmed == "" || trimmed == ":memory:" {
		return ""
	}
	if strings.HasPrefix(trimmed, "file:") {
		rest := strings.TrimPrefix(trimmed, "file:")
		queryPart := ""
		if idx := strings.IndexAny(rest, "?#"); idx >= 0 {
			queryPart = rest[idx+1:]
			if h := strings.IndexByte(queryPart, '#'); h >= 0 {
				queryPart = queryPart[:h]
			}
			rest = rest[:idx]
		}
		if queryPart != "" {
			if q, err := url.ParseQuery(queryPart); err == nil {
				if strings.EqualFold(q.Get("mode"), "memory") {
					return ""
				}
			} else if strings.Contains(strings.ToLower(queryPart), "mode=memory") {
				return ""
			}
		}
		if rest == "" || rest == ":memory:" {
			return ""
		}
		filePath := rest
		if strings.HasPrefix(rest, "//") {
			u, err := url.Parse(trimmed)
			if err != nil {
				return ""
			}
			if u.Host != "" && !strings.EqualFold(u.Host, "localhost") {
				return ""
			}
			filePath = u.Path
		} else if unescaped, err := url.PathUnescape(rest); err == nil {
			filePath = unescaped
		}
		if runtime.GOOS == "windows" && len(filePath) >= 3 && filePath[0] == '/' && filePath[2] == ':' {
			filePath = filePath[1:]
		}
		cleaned := filepath.Clean(filepath.FromSlash(filePath))
		if cleaned == "" || cleaned == "." {
			return ""
		}
		return filepath.Join(filepath.Dir(cleaned), "cc-lifetime-locks")
	}
	return filepath.Join(filepath.Dir(trimmed), "cc-lifetime-locks")
}

func migrate(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// This is a dedicated database, not OpenAgent's application database.
	// Refuse an unrelated file instead of changing its schema version.
	var unrelated int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name NOT GLOB 'sqlite_*' AND name NOT GLOB 'cc_*'`).Scan(&unrelated); err != nil {
		return err
	}
	if unrelated != 0 {
		return fmt.Errorf("command center requires a dedicated database")
	}
	var version int
	if err := tx.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version < 0 || version > currentSchemaVersion {
		return fmt.Errorf("unsupported command center schema version: %d", version)
	}
	// Foreign keys are disabled by Open for this migration transaction. The
	// foreign_key_check at the end is the guard against copying an inconsistent
	// graph while constraints are off.
	for index, migration := range []string{schema, governanceSchema, accountingSchema, subscriptionSchema, controlSchema, artifactContentSchema, runtimeSchema, messageSchema, accessTokenSchema, messageReadSchema, notificationSchema, messageGovernanceSchema, webhookSchema, deliverySchema} {
		if version >= index+1 {
			continue
		}
		for _, query := range strings.Split(migration, ";") {
			if strings.TrimSpace(query) == "" {
				continue
			}
			if _, err := tx.Exec(query); err != nil {
				return err
			}
		}
	}
	if version < 14 {
		// SQLite does not support ALTER TABLE ... ADD COLUMN IF NOT EXISTS.
		// Check first so reopening a database whose user_version was rolled
		// back for a migration test does not fail on an existing column.
		for _, column := range []struct{ name, ddl string }{
			{"host_provider", "ALTER TABLE cc_access_token ADD COLUMN host_provider TEXT NOT NULL DEFAULT ''"},
			{"host_subject", "ALTER TABLE cc_access_token ADD COLUMN host_subject TEXT NOT NULL DEFAULT ''"},
			{"host_name", "ALTER TABLE cc_access_token ADD COLUMN host_name TEXT NOT NULL DEFAULT ''"},
		} {
			exists, err := tableHasColumn(tx, "cc_access_token", column.name)
			if err != nil {
				return err
			}
			if exists {
				continue
			}
			if _, err := tx.Exec(column.ddl); err != nil {
				return err
			}
		}
		if _, err := tx.Exec("CREATE INDEX IF NOT EXISTS cc_mcp_call_workspace ON cc_mcp_call(tenant_id,workspace_id,sequence)"); err != nil {
			return err
		}
	}
	if version < 15 {
		exists, err := tableHasColumn(tx, "cc_access_token", "grace_until")
		if err != nil {
			return err
		}
		if !exists {
			if _, err := tx.Exec("ALTER TABLE cc_access_token ADD COLUMN grace_until INTEGER NOT NULL DEFAULT 0"); err != nil {
				return err
			}
		}
	}
	// Indexes that reference grace_until run only after the column exists, both
	// on a fresh database and on a database reopened from an older version.
	for _, query := range strings.Split(tokenRotationSchema, ";") {
		if strings.TrimSpace(query) == "" {
			continue
		}
		if _, err := tx.Exec(query); err != nil {
			return err
		}
	}
	if version < 3 {
		if err := backfillAccounting(tx); err != nil {
			return err
		}
	}
	if version < 17 {
		if err := widenAdapterKinds(tx); err != nil {
			return err
		}
	}
	// Version 18 adds lifecycle admission state to workspaces and projects.
	// Fresh databases already have the columns from schema/governanceSchema, so
	// this block is additive and guarded.
	if version < 18 {
		for _, table := range []string{"cc_workspace", "cc_project"} {
			for _, column := range []struct{ name, ddl string }{
				{"state", "ALTER TABLE " + table + " ADD COLUMN state TEXT NOT NULL DEFAULT 'active' CHECK(state IN ('active','paused','archived'))"},
				{"version", "ALTER TABLE " + table + " ADD COLUMN version INTEGER NOT NULL DEFAULT 1 CHECK(version > 0)"},
			} {
				exists, err := tableHasColumn(tx, table, column.name)
				if err != nil {
					return err
				}
				if exists {
					continue
				}
				if _, err := tx.Exec(column.ddl); err != nil {
					return err
				}
			}
		}
	}
	// Version 19 binds each webhook to the host account that created it, so a
	// disabled or deleted account also invalidates its webhooks. Older rows are
	// backfilled from the creator's newest access-token provenance; rows without
	// any recoverable provenance stay empty and fail closed once a host verifier
	// is configured.
	if version < 19 {
		webhookTable, err := tableExists(tx, "cc_webhook")
		if err != nil {
			return err
		}
		if webhookTable {
			for _, column := range []struct{ name, ddl string }{
				{"creator_host_provider", "ALTER TABLE cc_webhook ADD COLUMN creator_host_provider TEXT NOT NULL DEFAULT ''"},
				{"creator_host_subject", "ALTER TABLE cc_webhook ADD COLUMN creator_host_subject TEXT NOT NULL DEFAULT ''"},
				{"creator_host_name", "ALTER TABLE cc_webhook ADD COLUMN creator_host_name TEXT NOT NULL DEFAULT ''"},
			} {
				exists, err := tableHasColumn(tx, "cc_webhook", column.name)
				if err != nil {
					return err
				}
				if exists {
					continue
				}
				if _, err := tx.Exec(column.ddl); err != nil {
					return err
				}
			}
			tokenTable, err := tableExists(tx, "cc_access_token")
			if err != nil {
				return err
			}
			if tokenTable {
				if _, err := tx.Exec(`UPDATE cc_webhook SET
					creator_host_provider = COALESCE((SELECT t.host_provider FROM cc_access_token t WHERE t.tenant_id=cc_webhook.tenant_id AND t.workspace_id=cc_webhook.workspace_id AND t.actor_id=cc_webhook.created_by AND t.host_provider<>'' AND t.host_subject<>'' AND t.host_name<>'' ORDER BY t.created_at DESC,t.id DESC LIMIT 1), ''),
					creator_host_subject = COALESCE((SELECT t.host_subject FROM cc_access_token t WHERE t.tenant_id=cc_webhook.tenant_id AND t.workspace_id=cc_webhook.workspace_id AND t.actor_id=cc_webhook.created_by AND t.host_provider<>'' AND t.host_subject<>'' AND t.host_name<>'' ORDER BY t.created_at DESC,t.id DESC LIMIT 1), ''),
					creator_host_name = COALESCE((SELECT t.host_name FROM cc_access_token t WHERE t.tenant_id=cc_webhook.tenant_id AND t.workspace_id=cc_webhook.workspace_id AND t.actor_id=cc_webhook.created_by AND t.host_provider<>'' AND t.host_subject<>'' AND t.host_name<>'' ORDER BY t.created_at DESC,t.id DESC LIMIT 1), '')
					WHERE creator_host_provider='' OR creator_host_subject='' OR creator_host_name=''`); err != nil {
					return err
				}
			}
		}
	}
	// Version 20 widens the lifecycle CHECK to include cancelled. Cancelled is a
	// terminal state distinct from archived: it records an aborted project or
	// workspace while preserving all rows as readable audit history.
	if version < 20 {
		if err := widenLifecycleStates(tx); err != nil {
			return err
		}
	}
	// Version 21 creates the cold MCP audit archive. It is additive: existing
	// active rows stay put until the retention worker moves those older than the
	// hot window, so the migration itself never deletes audit evidence.
	if version < 21 {
		for _, query := range strings.Split(auditRetentionSchema, ";") {
			if strings.TrimSpace(query) == "" {
				continue
			}
			if _, err := tx.Exec(query); err != nil {
				return err
			}
		}
	}
	// Version 22 adds immutable task verifier specs and verification run
	// records. Existing tasks without a verifier row remain human-review gated.
	if version < 22 {
		for _, query := range strings.Split(verifierSchema, ";") {
			if strings.TrimSpace(query) == "" {
				continue
			}
			if _, err := tx.Exec(query); err != nil {
				return err
			}
		}
	}
	// Version 23 adds attempt tracking, bounded idempotent retries, and explicit
	// reassignment target columns to cc_task. Partial test fixtures may omit
	// cc_task, and downgraded migration tests may retain existing columns.
	if version < 23 {
		taskTable, err := tableExists(tx, "cc_task")
		if err != nil {
			return err
		}
		if taskTable {
			for _, column := range retryColumns {
				exists, err := tableHasColumn(tx, "cc_task", column.name)
				if err != nil {
					return err
				}
				if exists {
					continue
				}
				if _, err := tx.Exec(column.ddl); err != nil {
					return err
				}
			}
		}
	}
	if version < 24 {
		if err := widenAdapterAndExecutionV24(tx); err != nil {
			return err
		}
		for _, query := range strings.Split(subscriptionQuotaSchema, ";") {
			if strings.TrimSpace(query) == "" {
				continue
			}
			if _, err := tx.Exec(query); err != nil {
				return err
			}
		}
	}
	if version < 25 {
		for _, spec := range []struct {
			table   string
			columns []struct{ name, ddl string }
		}{
			{"cc_task", v25TaskColumns},
			{"cc_subscription_quota", v25QuotaColumns},
		} {
			present, err := tableExists(tx, spec.table)
			if err != nil {
				return err
			}
			if !present {
				continue
			}
			for _, column := range spec.columns {
				exists, err := tableHasColumn(tx, spec.table, column.name)
				if err != nil {
					return err
				}
				if exists {
					continue
				}
				if _, err := tx.Exec(column.ddl); err != nil {
					return err
				}
			}
		}
	}
	if version < 26 {
		for _, query := range strings.Split(agentRuntimeSchema, ";") {
			if strings.TrimSpace(query) == "" {
				continue
			}
			if _, err := tx.Exec(query); err != nil {
				return err
			}
		}
	}
	if version < 27 {
		present, err := tableExists(tx, "cc_dependency")
		if err != nil {
			return err
		}
		if present {
			for _, column := range v27DependencyColumns {
				exists, err := tableHasColumn(tx, "cc_dependency", column.name)
				if err != nil {
					return err
				}
				if exists {
					continue
				}
				if _, err := tx.Exec(column.ddl); err != nil {
					return err
				}
			}
		}
	}
	if version < 28 {
		if err := reconcileBlockedTasksInTx(context.Background(), tx); err != nil {
			return err
		}
	}
	if version < 29 {
		present, err := tableExists(tx, "cc_task")
		if err != nil {
			return err
		}
		if present {
			for _, column := range v29TaskRoundColumns {
				exists, err := tableHasColumn(tx, "cc_task", column.name)
				if err != nil {
					return err
				}
				if exists {
					continue
				}
				if _, err := tx.Exec(column.ddl); err != nil {
					return err
				}
			}
		}
	}
	if version < 30 {
		for _, query := range strings.Split(agentRoleSchema, ";") {
			if strings.TrimSpace(query) == "" {
				continue
			}
			if _, err := tx.Exec(query); err != nil {
				return err
			}
		}
	}
	if version < 31 {
		for _, query := range strings.Split(subscriptionAdmissionSchema, ";") {
			if strings.TrimSpace(query) == "" {
				continue
			}
			if _, err := tx.Exec(query); err != nil {
				return err
			}
		}
	}
	if version < 32 {
		for _, query := range strings.Split(sharedQuotaAndPolicySchema, ";") {
			if strings.TrimSpace(query) == "" {
				continue
			}
			if _, err := tx.Exec(query); err != nil {
				return err
			}
		}
	}
	if version < 33 {
		for _, query := range strings.Split(orgProposalSchema, ";") {
			if strings.TrimSpace(query) == "" {
				continue
			}
			if _, err := tx.Exec(query); err != nil {
				return err
			}
		}
	}
	if version < 34 {
		hasAgentIdent, err := tableExists(tx, "cc_agent_identity")
		if err != nil {
			return err
		}
		if hasAgentIdent {
			for _, query := range strings.Split(teamMatrixSchema, ";") {
				if strings.TrimSpace(query) == "" {
					continue
				}
				if _, err := tx.Exec(query); err != nil {
					return err
				}
			}
		}
	}
	if version < 35 {
		for _, query := range strings.Split(harnessHandoffSchema, ";") {
			if strings.TrimSpace(query) == "" {
				continue
			}
			if _, err := tx.Exec(query); err != nil {
				return err
			}
		}
	}
	if version < 36 {
		if err := migrateExecutionTermination(tx); err != nil {
			return err
		}
	}
	if version < 37 {
		if err := migrateExecutionTerminationV37(tx); err != nil {
			return err
		}
	}
	if version < 38 {
		if err := migrateExecutionTerminationV38(tx); err != nil {
			return err
		}
	}
	if version < 39 {
		if err := migrateArchivedBudgetV39(tx); err != nil {
			return err
		}
	}
	if version < 40 {
		if err := migrateObjectionV40(tx); err != nil {
			return err
		}
	}
	if version < 41 {
		if err := migrateTaskContextV41(tx); err != nil {
			return err
		}
	}
	if version < 42 {
		if err := migrateKnowledgeV42(tx); err != nil {
			return err
		}
	}
	if version < 43 {
		if err := migrateKnowledgeReceiptsV43(tx); err != nil {
			return err
		}
	}
	if version < 44 {
		if err := migrateKnowledgePrivacyV44(tx); err != nil {
			return err
		}
	}
	var violations int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM pragma_foreign_key_check`).Scan(&violations); err != nil {
		return err
	}
	if violations != 0 {
		return fmt.Errorf("foreign key check failed after migration: %d violation(s)", violations)
	}
	if _, err := tx.Exec(fmt.Sprintf("PRAGMA user_version = %d", currentSchemaVersion)); err != nil {
		return err
	}
	return tx.Commit()
}

// widenAdapterKinds rebuilds cc_adapter so the storage-level kind constraint
// accepts the outbound HTTPS connector. SQLite cannot alter a CHECK constraint,
// so the table is copied into a replacement with the same columns and keys.
func widenAdapterKinds(tx *sql.Tx) error {
	statements := []string{
		`CREATE TABLE cc_adapter_v17 (
  tenant_id TEXT NOT NULL, workspace_id TEXT NOT NULL, id TEXT NOT NULL,
  kind TEXT NOT NULL CHECK(kind IN ('local','ssh','remote')),
  version TEXT NOT NULL, capabilities TEXT NOT NULL, config TEXT NOT NULL,
  credential_ref TEXT NOT NULL,
  enabled INTEGER NOT NULL CHECK(enabled IN (0,1)),
  health TEXT NOT NULL CHECK(health IN ('unknown','healthy','unhealthy')),
  health_detail TEXT NOT NULL DEFAULT '', health_checked_at INTEGER NOT NULL DEFAULT 0,
  created_by TEXT NOT NULL, created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL,
  PRIMARY KEY(tenant_id,workspace_id,id),
  FOREIGN KEY(tenant_id,workspace_id) REFERENCES cc_workspace(tenant_id,id)
)`,
		`INSERT INTO cc_adapter_v17(tenant_id,workspace_id,id,kind,version,capabilities,config,credential_ref,enabled,health,health_detail,health_checked_at,created_by,created_at,updated_at)
 SELECT tenant_id,workspace_id,id,kind,version,capabilities,config,credential_ref,enabled,health,health_detail,health_checked_at,created_by,created_at,updated_at FROM cc_adapter`,
		`DROP TABLE cc_adapter`,
		`ALTER TABLE cc_adapter_v17 RENAME TO cc_adapter`,
	}
	for _, statement := range statements {
		if _, err := tx.Exec(statement); err != nil {
			return fmt.Errorf("widen adapter kinds: %w", err)
		}
	}
	return nil
}

// widenAdapterAndExecutionV24 rebuilds cc_adapter and cc_execution so CLI
// auth/quota states, recovery windows, subscription bindings, and redacted CLI
// usage telemetry can be persisted without loosening storage CHECK constraints.
func widenAdapterAndExecutionV24(tx *sql.Tx) error {
	adapterExists, err := tableExists(tx, "cc_adapter")
	if err != nil {
		return err
	}
	if adapterExists {
		hasSub, err := tableHasColumn(tx, "cc_adapter", "subscription_id")
		if err != nil {
			return err
		}
		if !hasSub {
			statements := []string{
				`DROP TABLE IF EXISTS cc_adapter_v24`,
				`CREATE TABLE cc_adapter_v24 (
  tenant_id TEXT NOT NULL, workspace_id TEXT NOT NULL, id TEXT NOT NULL,
  kind TEXT NOT NULL CHECK(kind IN ('local','ssh','remote')),
  version TEXT NOT NULL, capabilities TEXT NOT NULL, config TEXT NOT NULL,
  credential_ref TEXT NOT NULL,
  subscription_id TEXT NOT NULL DEFAULT '',
  enabled INTEGER NOT NULL CHECK(enabled IN (0,1)),
  health TEXT NOT NULL CHECK(health IN ('unknown','healthy','unhealthy','auth_required','quota_exhausted')),
  health_detail TEXT NOT NULL DEFAULT '',
  health_error_class TEXT NOT NULL DEFAULT '',
  health_retry_after INTEGER NOT NULL DEFAULT 0,
  health_checked_at INTEGER NOT NULL DEFAULT 0,
  created_by TEXT NOT NULL, created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL,
  PRIMARY KEY(tenant_id,workspace_id,id),
  FOREIGN KEY(tenant_id,workspace_id) REFERENCES cc_workspace(tenant_id,id)
)`,
				`INSERT INTO cc_adapter_v24(tenant_id,workspace_id,id,kind,version,capabilities,config,credential_ref,enabled,health,health_detail,health_checked_at,created_by,created_at,updated_at)
 SELECT tenant_id,workspace_id,id,kind,version,capabilities,config,credential_ref,enabled,health,health_detail,health_checked_at,created_by,created_at,updated_at FROM cc_adapter`,
				`DROP TABLE cc_adapter`,
				`ALTER TABLE cc_adapter_v24 RENAME TO cc_adapter`,
			}
			for _, statement := range statements {
				if _, err := tx.Exec(statement); err != nil {
					return fmt.Errorf("widen adapter v24: %w", err)
				}
			}
		}
	}
	execExists, err := tableExists(tx, "cc_execution")
	if err != nil {
		return err
	}
	if execExists {
		hasClass, err := tableHasColumn(tx, "cc_execution", "error_class")
		if err != nil {
			return err
		}
		if !hasClass {
			statements := []string{
				`DROP TABLE IF EXISTS cc_execution_v24`,
				`CREATE TABLE cc_execution_v24 (
  tenant_id TEXT NOT NULL, workspace_id TEXT NOT NULL, project_id TEXT NOT NULL,
  task_id TEXT NOT NULL, adapter_id TEXT NOT NULL, id TEXT NOT NULL,
  state TEXT NOT NULL CHECK(state IN ('running','succeeded','failed','cancelled','timed_out','quota_exhausted','auth_required')),
  exit_code INTEGER NOT NULL, output TEXT NOT NULL,
  output_truncated INTEGER NOT NULL CHECK(output_truncated IN (0,1)),
  duration_ms INTEGER NOT NULL CHECK(duration_ms >= 0),
  error TEXT NOT NULL DEFAULT '',
  error_class TEXT NOT NULL DEFAULT '',
  retry_after INTEGER NOT NULL DEFAULT 0,
  usage_json TEXT NOT NULL DEFAULT '',
  requested_by TEXT NOT NULL, created_at INTEGER NOT NULL,
  started_at INTEGER NOT NULL, finished_at INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY(tenant_id,project_id,task_id,id),
  FOREIGN KEY(tenant_id,project_id,task_id) REFERENCES cc_task(tenant_id,project_id,id),
  FOREIGN KEY(tenant_id,workspace_id,adapter_id) REFERENCES cc_adapter(tenant_id,workspace_id,id)
)`,
				`INSERT INTO cc_execution_v24(tenant_id,workspace_id,project_id,task_id,adapter_id,id,state,exit_code,output,output_truncated,duration_ms,error,requested_by,created_at,started_at,finished_at)
 SELECT tenant_id,workspace_id,project_id,task_id,adapter_id,id,state,exit_code,output,output_truncated,duration_ms,error,requested_by,created_at,started_at,finished_at FROM cc_execution`,
				`DROP TABLE cc_execution`,
				`ALTER TABLE cc_execution_v24 RENAME TO cc_execution`,
				`CREATE UNIQUE INDEX cc_execution_active ON cc_execution(tenant_id,project_id,task_id) WHERE state='running'`,
				`CREATE INDEX cc_execution_scope ON cc_execution(tenant_id,project_id,task_id,created_at)`,
			}
			for _, statement := range statements {
				if _, err := tx.Exec(statement); err != nil {
					return fmt.Errorf("widen execution v24: %w", err)
				}
			}
		}
	}
	return nil
}

// widenLifecycleStates rebuilds the two lifecycle containers so their CHECK
// accepts cancelled. SQLite cannot alter a CHECK in place; the tables are
// copied under the same primary keys while Open has disabled foreign-key
// enforcement, then the final foreign_key_check verifies the graph.
func widenLifecycleStates(tx *sql.Tx) error {
	workspaceExists, err := tableExists(tx, "cc_workspace")
	if err != nil {
		return err
	}
	if workspaceExists {
		statements := []string{
			`DROP TABLE IF EXISTS cc_workspace_v20`,
			`CREATE TABLE cc_workspace_v20 (
  tenant_id TEXT NOT NULL, id TEXT NOT NULL, name TEXT NOT NULL,
  state TEXT NOT NULL DEFAULT 'active' CHECK(state IN ('active','paused','archived','cancelled')),
  version INTEGER NOT NULL DEFAULT 1 CHECK(version > 0),
  created_at INTEGER NOT NULL,
  PRIMARY KEY(tenant_id,id),
  FOREIGN KEY(tenant_id) REFERENCES cc_organization(id)
)`,
			`INSERT INTO cc_workspace_v20(tenant_id,id,name,state,version,created_at)
 SELECT tenant_id,id,name,state,version,created_at FROM cc_workspace`,
			`DROP TABLE cc_workspace`,
			`ALTER TABLE cc_workspace_v20 RENAME TO cc_workspace`,
		}
		for _, statement := range statements {
			if _, err := tx.Exec(statement); err != nil {
				return fmt.Errorf("widen workspace lifecycle: %w", err)
			}
		}
	}
	projectExists, err := tableExists(tx, "cc_project")
	if err != nil {
		return err
	}
	if projectExists {
		statements := []string{
			`DROP TABLE IF EXISTS cc_project_v20`,
			`CREATE TABLE cc_project_v20 (
  tenant_id TEXT NOT NULL, id TEXT NOT NULL, name TEXT NOT NULL,
  state TEXT NOT NULL DEFAULT 'active' CHECK(state IN ('active','paused','archived','cancelled')),
  version INTEGER NOT NULL DEFAULT 1 CHECK(version > 0),
  created_at INTEGER NOT NULL,
  PRIMARY KEY(tenant_id,id)
)`,
			`INSERT INTO cc_project_v20(tenant_id,id,name,state,version,created_at)
 SELECT tenant_id,id,name,state,version,created_at FROM cc_project`,
			`DROP TABLE cc_project`,
			`ALTER TABLE cc_project_v20 RENAME TO cc_project`,
		}
		for _, statement := range statements {
			if _, err := tx.Exec(statement); err != nil {
				return fmt.Errorf("widen project lifecycle: %w", err)
			}
		}
	}
	return nil
}

// tableExists reports whether a migrated table is present. Additive migrations
// use it before issuing ALTER TABLE, because minimal legacy fixtures and
// databases created before a feature may not contain every optional table.
func tableExists(tx *sql.Tx, table string) (bool, error) {
	var count int
	if err := tx.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?`, table).Scan(&count); err != nil {
		return false, err
	}
	return count > 0, nil
}

// tableHasColumn reports whether a migrated table already contains a column.
// It is used by additive migrations that SQLite cannot express with
// ADD COLUMN IF NOT EXISTS.
func tableHasColumn(tx *sql.Tx, table, column string) (bool, error) {
	rows, err := tx.Query(`PRAGMA table_info(` + table + `)`)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, kind string
		var notNull, primaryKey int
		var defaultValue any
		if err := rows.Scan(&cid, &name, &kind, &notNull, &defaultValue, &primaryKey); err != nil {
			return false, err
		}
		if name == column {
			return true, nil
		}
	}
	return false, rows.Err()
}

// Close interrupts in-process executions and gives them a bounded opportunity
// to record a terminal state before the database closes. A runner that cannot
// settle leaves a durable "running" row that an operator can cancel later.
func (s *Store) Close() error {
	s.closeOnce.Do(func() { close(s.done) })
	s.mu.Lock()
	entries := make([]*runningExecution, 0, len(s.running))
	for _, entry := range s.running {
		entries = append(entries, entry)
	}
	s.mu.Unlock()
	for _, entry := range entries {
		entry.cancel(errExecutionCancelled)
	}
	deadline := time.Now().Add(3 * time.Second)
	for _, entry := range entries {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			break
		}
		timer := time.NewTimer(remaining)
		select {
		case <-entry.done:
		case <-timer.C:
		}
		timer.Stop()
	}
	return s.db.Close()
}

func validID(v string) bool {
	if len(v) == 0 || len(v) > 100 {
		return false
	}
	for _, c := range v {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.') {
			return false
		}
	}
	return v != "." && v != ".."
}

func validText(v string, max int) bool {
	if len(v) > max || strings.TrimSpace(v) == "" {
		return false
	}
	for _, r := range v {
		// Newlines, carriage returns and tabs are meaningful in multi-line
		// objectives and evidence. Other C0 controls and DEL are not text: they
		// corrupt terminals, logs and SQLite clients, and NUL is not round-trippable
		// through every driver.
		if (r < 0x20 && r != '\n' && r != '\r' && r != '\t') || r == 0x7f {
			return false
		}
	}
	return true
}

func authorize(p Principal, kind ActorKind) error {
	if !validID(p.TenantID) || !validID(p.ActorID) || p.Kind != kind {
		return ErrDenied
	}
	return nil
}

func newID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

// mutate commits state, event(s), and the idempotency receipt together. A
// replay returns the original response, not the task's later state.
func mutate[T any](ctx context.Context, s *Store, p Principal, key, operation string, payload any, check func(*sql.Tx) error, fn func(*sql.Tx) (T, error)) (T, error) {
	result, _, err := mutateReplay(ctx, s, p, key, operation, payload, check, fn)
	return result, err
}

// mutateReplay is mutate with an explicit replay flag. Callers use the flag for
// responses that must not repeat a one-time secret on replay.
func mutateReplay[T any](ctx context.Context, s *Store, p Principal, key, operation string, payload any, check func(*sql.Tx) error, fn func(*sql.Tx) (T, error)) (T, bool, error) {
	var zero T
	if !validText(key, 200) {
		return zero, false, ErrInvalid
	}
	fingerprint, err := commandFingerprint(operation, payload)
	if err != nil {
		return zero, false, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return zero, false, err
	}
	defer tx.Rollback()
	// Check current authorization before returning an idempotency receipt as
	// well as before committing new work. Revocation takes effect immediately.
	if err := check(tx); err != nil {
		return zero, false, err
	}
	var storedHash, response string
	err = tx.QueryRowContext(ctx, `SELECT fingerprint, response FROM cc_command WHERE tenant_id=? AND actor_id=? AND actor_kind=? AND idempotency_key=?`, p.TenantID, p.ActorID, p.Kind, key).Scan(&storedHash, &response)
	if err == nil {
		if storedHash != fingerprint {
			return zero, false, ErrConflict
		}
		var result T
		if err := json.Unmarshal([]byte(response), &result); err != nil {
			return zero, false, err
		}
		return result, true, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return zero, false, err
	}
	result, err := fn(tx)
	if err != nil {
		return zero, false, err
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		return zero, false, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO cc_command(tenant_id, actor_id, actor_kind, idempotency_key, fingerprint, response) VALUES(?,?,?,?,?,?)`, p.TenantID, p.ActorID, p.Kind, key, fingerprint, string(encoded))
	if err != nil {
		return zero, false, err
	}
	if err := tx.Commit(); err != nil {
		return zero, false, err
	}
	return result, false, nil
}

// commandFingerprint binds an idempotency key to the exact operation and
// payload. Reusing one key for a different request is a conflict, not a replay.
func commandFingerprint(operation string, payload any) (string, error) {
	data, err := json.Marshal(struct {
		Operation string
		Payload   any
	}{operation, payload})
	if err != nil {
		return "", err
	}
	hash := sha256.Sum256(data)
	return hex.EncodeToString(hash[:]), nil
}

func (s *Store) event(ctx context.Context, tx *sql.Tx, p Principal, project, task, kind string, state State, version int64) error {
	id, err := newID()
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO cc_event(id, trace_id, tenant_id, project_id, task_id, actor, type, state, task_version, created_at) VALUES(?,?,?,?,?,?,?,?,?,?)`, id, traceIDFor(p.TenantID, project, task), p.TenantID, project, task, string(p.Kind)+":"+p.ActorID, kind, state, version, s.now().Unix())
	if err == nil {
		// This is only an advisory wakeup, not publication of event data. The
		// stream must still read the committed database under its own role.
		// A rolled-back transaction can cause an empty read, never delivery.
		s.eventStreams.notify(p.TenantID, project)
	}
	return err
}

func exists(ctx context.Context, tx *sql.Tx, query string, args ...any) (bool, error) {
	var n int
	err := tx.QueryRowContext(ctx, query, args...).Scan(&n)
	return n != 0, err
}

func mockRegistered(ctx context.Context, tx *sql.Tx, p Principal, project string) error {
	ok, err := exists(ctx, tx, `SELECT EXISTS(SELECT 1 FROM cc_mock_harness h JOIN cc_project_workspace w ON w.tenant_id=h.tenant_id AND w.project_id=h.project_id JOIN cc_agent_identity a ON a.tenant_id=h.tenant_id AND a.id=h.id AND a.workspace_id=w.workspace_id WHERE h.tenant_id=? AND h.project_id=? AND h.id=? AND a.active=1)`, p.TenantID, project, p.ActorID)
	if err != nil {
		return err
	}
	if !ok {
		return ErrDenied
	}
	return nil
}

func (s *Store) CreateProject(ctx context.Context, p Principal, key, id, name string) (Project, error) {
	return s.CreateProjectInWorkspace(ctx, p, key, DefaultWorkspace, id, name)
}

func (s *Store) CreateProjectInWorkspace(ctx context.Context, p Principal, key, workspace, id, name string) (Project, error) {
	if err := authorize(p, Human); err != nil {
		return Project{}, err
	}
	if !validID(workspace) || !validID(id) || !validText(name, 300) {
		return Project{}, ErrInvalid
	}
	return mutate(ctx, s, p, key, "project.create", []string{workspace, id, name}, func(tx *sql.Tx) error {
		if err := requireWorkspace(ctx, tx, p, workspace, writePermission); err != nil {
			return err
		}
		return requireWorkspaceActive(ctx, tx, p, workspace)
	}, func(tx *sql.Tx) (Project, error) {
		ok, err := exists(ctx, tx, `SELECT EXISTS(SELECT 1 FROM cc_project WHERE tenant_id=? AND id=?)`, p.TenantID, id)
		if err != nil {
			return Project{}, err
		}
		if ok {
			return Project{}, ErrConflict
		}
		result := Project{ID: id, Name: name, WorkspaceID: workspace, State: LifecycleActive, Version: 1, CreatedAt: s.now().Unix()}
		if _, err = tx.ExecContext(ctx, `INSERT INTO cc_project(tenant_id,id,name,created_at) VALUES(?,?,?,?)`, p.TenantID, id, name, result.CreatedAt); err != nil {
			return Project{}, err
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO cc_project_workspace(tenant_id,project_id,workspace_id) VALUES(?,?,?)`, p.TenantID, id, workspace); err != nil {
			return Project{}, err
		}
		return result, s.event(ctx, tx, p, id, "", "project.created", "", 0)
	})
}

func (s *Store) RegisterMock(ctx context.Context, p Principal, key, project, mockID string) error {
	if err := authorize(p, Human); err != nil {
		return err
	}
	if !validID(project) || !validID(mockID) {
		return ErrInvalid
	}
	_, err := mutate(ctx, s, p, key, "mock.register", []string{project, mockID}, func(tx *sql.Tx) error {
		if err := requireProject(ctx, tx, p, project, writePermission); err != nil {
			return err
		}
		if err := requireProjectActive(ctx, tx, p, project); err != nil {
			return err
		}
		workspace, err := projectWorkspace(ctx, tx, p, project)
		if err != nil {
			return err
		}
		active, err := exists(ctx, tx, `SELECT EXISTS(SELECT 1 FROM cc_agent_identity WHERE tenant_id=? AND workspace_id=? AND id=? AND active=1)`, p.TenantID, workspace, mockID)
		if err != nil {
			return err
		}
		if !active {
			return ErrDenied
		}
		return nil
	}, func(tx *sql.Tx) (struct{}, error) {
		if err := requireProject(ctx, tx, p, project, writePermission); err != nil {
			return struct{}{}, err
		}
		ok, err := exists(ctx, tx, `SELECT EXISTS(SELECT 1 FROM cc_mock_harness WHERE tenant_id=? AND project_id=? AND id=?)`, p.TenantID, project, mockID)
		if err != nil {
			return struct{}{}, err
		}
		if ok {
			return struct{}{}, ErrConflict
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO cc_mock_harness(tenant_id, project_id, id) VALUES(?,?,?)`, p.TenantID, project, mockID); err != nil {
			return struct{}{}, err
		}
		return struct{}{}, s.event(ctx, tx, p, project, "", "mock.registered", "", 0)
	})
	return err
}

const taskColumns = `project_id, id, title, objective, acceptance, state, version, budget, usage, claimant, lease_id, lease_expires, artifact_hash, artifact_version, evidence, review_reason, control_owner, control_lease_id, control_expires, prior_state, attempt_no, max_attempts, max_rounds, idempotent, assigned_claimant, failure_reason, quota_deferred, deferred_until`

type rowScanner interface{ Scan(...any) error }

func scanTask(row rowScanner) (Task, error) {
	var (
		t                Task
		idempotentInt    int
		quotaDeferredInt int
	)
	err := row.Scan(&t.ProjectID, &t.ID, &t.Title, &t.Objective, &t.Acceptance, &t.State, &t.Version, &t.Budget, &t.Usage, &t.Claimant, &t.LeaseID, &t.LeaseExpires, &t.ArtifactHash, &t.ArtifactVersion, &t.Evidence, &t.ReviewReason, &t.ControlOwner, &t.ControlLeaseID, &t.ControlExpires, &t.PriorState, &t.AttemptNo, &t.MaxAttempts, &t.MaxRounds, &idempotentInt, &t.AssignedClaimant, &t.FailureReason, &quotaDeferredInt, &t.DeferredUntil)
	if errors.Is(err, sql.ErrNoRows) {
		return Task{}, ErrNotFound
	}
	t.Idempotent = idempotentInt != 0
	t.QuotaDeferred = quotaDeferredInt != 0
	return t, err
}

func readTask(ctx context.Context, tx *sql.Tx, p Principal, project, id string) (Task, error) {
	return scanTask(tx.QueryRowContext(ctx, `SELECT `+taskColumns+` FROM cc_task WHERE tenant_id=? AND project_id=? AND id=?`, p.TenantID, project, id))
}

// Lease tokens are not general read fields. The control lease is shown only to
// the human who owns it so that an explicit, audited release is possible.
func maskHumanTask(p Principal, t Task) Task {
	t.LeaseID = ""
	if t.ControlOwner != p.ActorID {
		t.ControlLeaseID = ""
	}
	return t
}

// The lease identifies an explicit handoff. Automatic control stays blocked
// until the owning human releases it, even after the advisory deadline; an
// expired deadline is never treated as implicit reauthorization.
func sessionControlHeld(t Task) bool {
	return t.ControlOwner != "" && t.ControlLeaseID != ""
}

func (s *Store) GetTask(ctx context.Context, p Principal, project, id string) (Task, error) {
	if err := authorize(p, Human); err != nil {
		return Task{}, err
	}
	if !validID(project) || !validID(id) {
		return Task{}, ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Task{}, err
	}
	defer tx.Rollback()
	if err := requireProject(ctx, tx, p, project, readPermission); err != nil {
		return Task{}, err
	}
	task, err := readTask(ctx, tx, p, project, id)
	if err != nil {
		return Task{}, err
	}
	verifier, err := readTaskVerifier(ctx, tx, p, project, id)
	if err != nil {
		return Task{}, err
	}
	task.Verifier = verifier
	return maskHumanTask(p, task), nil
}

func (s *Store) CreateTask(ctx context.Context, p Principal, key, project string, in NewTask) (Task, error) {
	if err := authorize(p, Human); err != nil {
		return Task{}, err
	}
	if !validID(project) {
		return Task{}, ErrInvalid
	}
	prepared, err := prepareTaskSpecification(in)
	if err != nil {
		return Task{}, err
	}
	in = prepared.input
	return mutate(ctx, s, p, key, "task.create", struct {
		Project string
		Task    NewTask
	}{project, in}, func(tx *sql.Tx) error {
		if err := requireProject(ctx, tx, p, project, writePermission); err != nil {
			return err
		}
		if err := requireProjectActive(ctx, tx, p, project); err != nil {
			return err
		}
		return s.evaluateTaskCreatePolicyTx(ctx, tx, p, project, in.Budget, false)
	}, func(tx *sql.Tx) (Task, error) {
		if _, err := readTask(ctx, tx, p, project, in.ID); err == nil {
			return Task{}, ErrConflict
		} else if !errors.Is(err, ErrNotFound) {
			return Task{}, err
		}
		if err := validateTaskVerifierInTx(ctx, tx, p, project, in.Verifier); err != nil {
			return Task{}, err
		}
		state, err := taskAdmissionState(ctx, tx, p, project, prepared.gates, in.Draft)
		if err != nil {
			return Task{}, err
		}
		// Check every new edge before writing it; published edges remain fixed.
		cyclic, err := dependencyCycle(ctx, tx, p, project, in.ID, prepared.depIDs)
		if err != nil {
			return Task{}, err
		}
		if cyclic {
			return Task{}, ErrInvalid
		}
		t := Task{ProjectID: project, ID: in.ID, Title: in.Title, Objective: in.Objective, Acceptance: in.Acceptance, State: state, Version: 1, Budget: in.Budget, MaxAttempts: in.MaxAttempts, MaxRounds: in.MaxRounds, Idempotent: in.Idempotent, Verifier: in.Verifier}
		idempotentInt := 0
		if in.Idempotent {
			idempotentInt = 1
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO cc_task(tenant_id,project_id,id,title,objective,acceptance,state,version,budget,attempt_no,max_attempts,max_rounds,idempotent) VALUES(?,?,?,?,?,?,?,?,?,0,?,?,?)`, p.TenantID, project, t.ID, t.Title, t.Objective, t.Acceptance, t.State, t.Version, t.Budget, in.MaxAttempts, in.MaxRounds, idempotentInt)
		if err != nil {
			return Task{}, err
		}
		if in.Verifier != nil {
			if _, err := tx.ExecContext(ctx, `INSERT INTO cc_task_verifier(tenant_id,project_id,task_id,spec_json,created_at) VALUES(?,?,?,?,?)`, p.TenantID, project, t.ID, prepared.verifierJSON, s.now().Unix()); err != nil {
				return Task{}, err
			}
		}
		for _, gate := range prepared.gates {
			if _, err := tx.ExecContext(ctx, `INSERT INTO cc_dependency(tenant_id,project_id,task_id,depends_on,condition) VALUES(?,?,?,?,?)`, p.TenantID, project, t.ID, gate.DependsOn, gate.Condition); err != nil {
				return Task{}, err
			}
		}
		if !in.Draft {
			if err := s.reserveNewTask(ctx, tx, p, t); err != nil {
				return Task{}, err
			}
		}
		return t, s.event(ctx, tx, p, project, t.ID, "task.created", t.State, t.Version)
	})
}

func storeTask(ctx context.Context, tx *sql.Tx, p Principal, t Task, previousVersion int64) error {
	r, err := tx.ExecContext(ctx, `UPDATE cc_task SET state=?, version=?, usage=?, claimant=?, lease_id=?, lease_expires=?, artifact_hash=?, artifact_version=?, evidence=?, review_reason=?, control_owner=?, control_lease_id=?, control_expires=?, prior_state=?, attempt_no=?, assigned_claimant=?, failure_reason=?, quota_deferred=?, deferred_until=? WHERE tenant_id=? AND project_id=? AND id=? AND version=?`, t.State, t.Version, t.Usage, t.Claimant, t.LeaseID, t.LeaseExpires, t.ArtifactHash, t.ArtifactVersion, t.Evidence, t.ReviewReason, t.ControlOwner, t.ControlLeaseID, t.ControlExpires, t.PriorState, t.AttemptNo, t.AssignedClaimant, t.FailureReason, boolInt(t.QuotaDeferred), t.DeferredUntil, p.TenantID, t.ProjectID, t.ID, previousVersion)
	if err != nil {
		return err
	}
	n, err := r.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		// A zero-row update is normally an optimistic-version conflict. Keep the
		// rare "row no longer exists" case distinct instead of reporting it as a
		// stale version the caller could retry forever.
		var present int
		err := tx.QueryRowContext(ctx, `SELECT 1 FROM cc_task WHERE tenant_id=? AND project_id=? AND id=?`, p.TenantID, t.ProjectID, t.ID).Scan(&present)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		return ErrConflict
	}
	return nil
}

func (s *Store) transition(ctx context.Context, p Principal, key, project, id, operation string, version int64, input any, apply func(*sql.Tx, *Task) error) (Task, error) {
	if !validID(project) || !validID(id) || version <= 0 {
		return Task{}, ErrInvalid
	}
	return mutate(ctx, s, p, key, operation, struct {
		Project, ID string
		Version     int64
		Input       any
	}{project, id, version, input}, func(tx *sql.Tx) error {
		if p.Kind == Mock {
			if err := mockRegistered(ctx, tx, p, project); err != nil {
				return err
			}
			if err := requireProjectOpen(ctx, tx, p, project); err != nil {
				return err
			}
			if operation == "task.claimed" || operation == "task.started" {
				return requireProjectActive(ctx, tx, p, project)
			}
			return nil
		}
		action := writePermission
		if operation == "task.reviewed" {
			action = reviewPermission
		}
		if err := requireProject(ctx, tx, p, project, action); err != nil {
			return err
		}
		if err := requireProjectOpen(ctx, tx, p, project); err != nil {
			return err
		}
		if operation == "task.claimed" || operation == "task.started" || operation == "task.published" {
			return requireProjectActive(ctx, tx, p, project)
		}
		return nil
	}, func(tx *sql.Tx) (Task, error) {
		t, err := readTask(ctx, tx, p, project, id)
		if err != nil {
			return Task{}, err
		}
		if t.Version != version || t.Version == math.MaxInt64 {
			return Task{}, ErrConflict
		}
		// A human-owned session has exclusive write control. Expired lease
		// metadata alone never silently restores automatic control; the task
		// must be released explicitly with a recorded reason.
		if p.Kind == Mock && sessionControlHeld(t) {
			return Task{}, ErrDenied
		}
		if err := apply(tx, &t); err != nil {
			return Task{}, err
		}
		t.Version++
		if err := storeTask(ctx, tx, p, t, version); err != nil {
			return Task{}, err
		}
		// An empty operation means the command emits its own typed event
		// inside apply (for example cancellation_ack vs cancellation_unknown).
		if operation != "" {
			if err := s.event(ctx, tx, p, project, id, operation, t.State, t.Version); err != nil {
				return Task{}, err
			}
		}
		if isTerminalTaskState(t.State) {
			if err := s.resolveDependents(ctx, tx, p, project, id); err != nil {
				return Task{}, err
			}
		}
		return t, nil
	})
}

func (s *Store) Claim(ctx context.Context, p Principal, key, project, id string, in Claim) (Task, error) {
	if err := authorize(p, Mock); err != nil {
		return Task{}, err
	}
	if in.LeaseSeconds < 1 || in.LeaseSeconds > int64(maxLease/time.Second) {
		return Task{}, ErrInvalid
	}
	return s.transitionWithLocalRecovery(ctx, p, key, project, id, "task.claimed", in.Version, in, func(tx *sql.Tx, t *Task) error {
		if t.State != Ready {
			return ErrConflict
		}
		if t.budgetExhausted() {
			return ErrTaskBudgetExhausted
		}
		if err := s.requireTaskExecutionIdle(ctx, tx, p, project, id); err != nil {
			return err
		}
		if t.AssignedClaimant != "" && t.AssignedClaimant != p.ActorID {
			return ErrDenied
		}
		if err := checkAgentClaimRoleInTx(ctx, tx, p.TenantID, project, p.ActorID, *t); err != nil {
			return err
		}
		nowUnix := s.now().Unix()
		if t.DeferredUntil > 0 && t.DeferredUntil > nowUnix && t.AssignedClaimant == "" {
			return ErrQuotaExhausted
		}
		lease, err := newID()
		if err != nil {
			return err
		}
		if !t.QuotaDeferred {
			t.AttemptNo++
		}
		t.QuotaDeferred = false
		t.DeferredUntil = 0
		t.AssignedClaimant, t.FailureReason = "", ""
		t.State, t.Claimant, t.LeaseID, t.LeaseExpires = Claimed, p.ActorID, lease, nowUnix+in.LeaseSeconds
		return nil
	})
}

func (s *Store) checkLease(p Principal, t *Task, lease string) error {
	if lease == "" || t.Claimant != p.ActorID || t.LeaseID != lease {
		return ErrDenied
	}
	if t.LeaseExpires <= s.now().Unix() {
		return ErrExpired
	}
	return nil
}

func (s *Store) Start(ctx context.Context, p Principal, key, project, id string, in LeaseCommand) (Task, error) {
	if err := authorize(p, Mock); err != nil {
		return Task{}, err
	}
	return s.transition(ctx, p, key, project, id, "task.started", in.Version, in, func(tx *sql.Tx, t *Task) error {
		if err := s.checkLease(p, t, in.LeaseID); err != nil {
			return err
		}
		if t.State != Claimed {
			return ErrConflict
		}
		if t.budgetExhausted() {
			return ErrTaskBudgetExhausted
		}
		if err := checkAgentClaimRoleInTx(ctx, tx, p.TenantID, project, p.ActorID, *t); err != nil {
			return err
		}
		t.State = Running
		return nil
	})
}

func validHash(v string) bool {
	b, err := hex.DecodeString(v)
	return err == nil && len(b) == sha256.Size && v == strings.ToLower(v)
}

func (s *Store) SubmitResult(ctx context.Context, p Principal, key, project, id string, in Result) (Task, error) {
	if err := authorize(p, Mock); err != nil {
		return Task{}, err
	}
	if !validHash(in.ArtifactHash) || !validText(in.Evidence, 4000) || in.Usage < 0 {
		return Task{}, ErrInvalid
	}
	return s.transitionWithLocalRecovery(ctx, p, key, project, id, "task.result_submitted", in.Version, in, func(tx *sql.Tx, t *Task) error {
		if err := s.checkLease(p, t, in.LeaseID); err != nil {
			return err
		}
		if t.State != Running {
			return ErrConflict
		}
		// A task cannot enter review while any execution is still running or
		// unconfirmed: clearing the lease would strand the live process and a
		// subsequent approval would release downstream tasks onto live files.
		if err := s.requireTaskExecutionIdle(ctx, tx, p, project, id); err != nil {
			return err
		}
		if in.Usage > t.Budget-t.Usage {
			return ErrDenied
		}
		if t.ArtifactVersion >= MaxArtifactVersions {
			return ErrConflict
		}
		if err := checkAgentSubmitRoleInTx(ctx, tx, p.TenantID, project, p.ActorID, in.Evidence); err != nil {
			return err
		}
		workspace, err := projectWorkspace(ctx, tx, p, project)
		if err != nil {
			return err
		}
		if err := evaluateTenantPolicyTx(ctx, tx, s.now().Unix(), p.TenantID, workspace, PolicyActionArtifactPublish, PolicyEvalContext{BudgetCents: t.Budget}); err != nil {
			return err
		}
		if err := s.settleTaskBudget(ctx, tx, p, *t, in.Usage); err != nil {
			return err
		}
		t.ArtifactVersion++
		if err := s.recordArtifact(ctx, tx, p, *t, in); err != nil {
			return err
		}
		t.State, t.ArtifactHash, t.Evidence = AwaitingReview, in.ArtifactHash, in.Evidence
		t.Usage += in.Usage
		t.LeaseID, t.LeaseExpires = "", 0
		return nil
	})
}

func (s *Store) Review(ctx context.Context, p Principal, key, project, id string, in Review) (Task, error) {
	if err := authorize(p, Human); err != nil {
		return Task{}, err
	}
	if in.ArtifactVersion <= 0 || !validHash(in.ArtifactHash) || !validText(in.Reason, 1000) {
		return Task{}, ErrInvalid
	}
	return s.transitionWithLocalRecovery(ctx, p, key, project, id, "task.reviewed", in.Version, in, func(tx *sql.Tx, t *Task) error {
		if t.State != AwaitingReview || t.ArtifactVersion != in.ArtifactVersion || t.ArtifactHash != in.ArtifactHash {
			return ErrConflict
		}
		// Defense in depth for pre-fix rows already in awaiting_review: never
		// advance to completed (which resolves dependents) while a task execution
		// is running or lacks durable termination confirmation.
		if err := s.requireTaskExecutionIdle(ctx, tx, p, project, id); err != nil {
			return err
		}
		if in.Approve {
			hasVerifier, err := exists(ctx, tx, `SELECT EXISTS(SELECT 1 FROM cc_task_verifier WHERE tenant_id=? AND project_id=? AND task_id=?)`, p.TenantID, project, id)
			if err != nil {
				return err
			}
			if hasVerifier {
				verified, err := latestPassingVerification(ctx, tx, p.TenantID, *t)
				if err != nil {
					return err
				}
				if verified == nil {
					return ErrVerification
				}
			}
		}
		if err := s.recordReview(ctx, tx, p, *t, in); err != nil {
			return err
		}
		if in.Approve {
			if err := s.releaseTaskBudget(ctx, tx, p, *t); err != nil {
				return err
			}
			t.State = Completed
		} else {
			t.State = Rejected
		}
		t.ReviewReason = in.Reason
		return nil
	})
}

// Cancel is the human force-cancel path. It releases remaining reserved budget,
// marks any running execution cancelled in the same transaction, and signals
// the runner to stop after commit without deleting task or audit history.
func (s *Store) Cancel(ctx context.Context, p Principal, key, project, id string, in Versioned) (Task, error) {
	if err := authorize(p, Human); err != nil {
		return Task{}, err
	}
	var executionIDs []string
	task, err := s.transition(ctx, p, key, project, id, "task.cancelled", in.Version, in, func(tx *sql.Tx, t *Task) error {
		if t.State == Completed || t.State == Cancelled || t.State == FailedTerminal {
			return ErrConflict
		}
		if t.State == Draft {
			if err := ensureUnallocatedDraft(ctx, tx, p, *t); err != nil {
				return err
			}
		} else if err := s.releaseTaskBudget(ctx, tx, p, *t); err != nil {
			return err
		}
		ids, err := s.cancelTaskExecutions(ctx, tx, p, *t, "cancelled by "+string(p.Kind)+":"+p.ActorID)
		if err != nil {
			return err
		}
		executionIDs = append(executionIDs, ids...)
		t.State, t.Claimant, t.LeaseID, t.LeaseExpires = Cancelled, "", "", 0
		clearControl(t)
		return nil
	})
	if err != nil {
		return Task{}, err
	}
	for _, execID := range executionIDs {
		s.signalExecution(execID)
	}
	return task, nil
}

// RecoverExpired is an explicit human action; it never launches work or
// automatically replays side effects from an expired record. An outstanding
// execution must settle (or be explicitly cancelled and stopped) first.
func (s *Store) RecoverExpired(ctx context.Context, p Principal, key, project, id string, in Versioned) (Task, error) {
	if err := authorize(p, Human); err != nil {
		return Task{}, err
	}
	return s.transitionWithLocalRecovery(ctx, p, key, project, id, "task.lease_recovered", in.Version, in, func(tx *sql.Tx, t *Task) error {
		if (t.State != Claimed && t.State != Running) || t.LeaseExpires > s.now().Unix() {
			return ErrConflict
		}
		if err := s.requireTaskExecutionIdle(ctx, tx, p, project, id); err != nil {
			return err
		}
		t.State, t.Claimant, t.LeaseID, t.LeaseExpires = Ready, "", "", 0
		return nil
	})
}

// dependencyCycle reports whether the project graph would contain a cycle once
// taskID depends on dependencies. The edges being written are combined with the
// stored edges and the union is walked depth-first; a back edge means the write
// would leave the project without a DAG. Callers run this inside the create
// transaction, before the task row and its edges are inserted.
func dependencyCycle(ctx context.Context, tx *sql.Tx, p Principal, project, taskID string, dependencies []string) (bool, error) {
	return dependencyCycleAfter(ctx, tx, p, project, taskID, dependencies, false)
}

func dependencyCycleAfter(ctx context.Context, tx *sql.Tx, p Principal, project, taskID string, dependencies []string, replaceDraftEdges bool) (bool, error) {
	rows, err := tx.QueryContext(ctx, `SELECT task_id,depends_on FROM cc_dependency WHERE tenant_id=? AND project_id=?`, p.TenantID, project)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	adjacent := make(map[string][]string)
	for rows.Next() {
		var task, dependsOn string
		if err := rows.Scan(&task, &dependsOn); err != nil {
			return false, err
		}
		if replaceDraftEdges && task == taskID {
			continue
		}
		adjacent[task] = append(adjacent[task], dependsOn)
	}
	if err := rows.Err(); err != nil {
		return false, err
	}
	for _, dependency := range dependencies {
		adjacent[taskID] = append(adjacent[taskID], dependency)
	}

	const (
		white int8 = iota
		gray
		black
	)
	color := make(map[string]int8, len(adjacent))
	var visit func(string) bool
	visit = func(node string) bool {
		color[node] = gray
		for _, next := range adjacent[node] {
			switch color[next] {
			case gray:
				return true
			case white:
				if visit(next) {
					return true
				}
			}
		}
		color[node] = black
		return false
	}
	for node := range adjacent {
		if color[node] == white && visit(node) {
			return true, nil
		}
	}
	return false, nil
}

func (s *Store) Events(ctx context.Context, p Principal, project string, after int64, limit int) ([]Event, error) {
	if err := authorize(p, Human); err != nil {
		return nil, err
	}
	if !validID(project) || after < 0 || limit < 1 || limit > 500 {
		return nil, ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err := requireProject(ctx, tx, p, project, readPermission); err != nil {
		return nil, err
	}
	return queryEvents(ctx, tx, p, project, after, limit)
}

func queryEvents(ctx context.Context, tx *sql.Tx, p Principal, project string, after int64, limit int) ([]Event, error) {
	rows, err := tx.QueryContext(ctx, `SELECT sequence,id,trace_id,project_id,task_id,actor,type,state,task_version,created_at FROM cc_event WHERE tenant_id=? AND project_id=? AND sequence>? ORDER BY sequence LIMIT ?`, p.TenantID, project, after, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	events := make([]Event, 0)
	for rows.Next() {
		e := Event{Version: ProtocolVersion}
		if err := rows.Scan(&e.Sequence, &e.ID, &e.TraceID, &e.ProjectID, &e.TaskID, &e.Actor, &e.Type, &e.State, &e.TaskVersion, &e.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan event: %w", err)
		}
		events = append(events, e)
	}
	return events, rows.Err()
}

func (s *Store) Projects(ctx context.Context, p Principal) ([]Project, error) {
	if err := authorize(p, Human); err != nil {
		return nil, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	o, err := organizationFor(ctx, tx, p)
	if err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT p.id,p.name,w.workspace_id,p.created_at,p.state,p.version FROM cc_project p JOIN cc_project_workspace w ON w.tenant_id=p.tenant_id AND w.project_id=p.id LEFT JOIN cc_workspace_member m ON m.tenant_id=w.tenant_id AND m.workspace_id=w.workspace_id AND m.actor_id=? WHERE p.tenant_id=? AND (?=? OR m.actor_id IS NOT NULL) ORDER BY p.id`, p.ActorID, p.TenantID, p.ActorID, o.OwnerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	projects := make([]Project, 0)
	for rows.Next() {
		var project Project
		if err := rows.Scan(&project.ID, &project.Name, &project.WorkspaceID, &project.CreatedAt, &project.State, &project.Version); err != nil {
			return nil, err
		}
		projects = append(projects, project)
	}
	return projects, rows.Err()
}

// TaskGraph is a read-only consistent snapshot. Dependencies are immutable
// once created; every edge points to a previously existing task in the same
// project, which establishes a DAG by construction.
func (s *Store) TaskGraph(ctx context.Context, p Principal, project string) (Graph, error) {
	return s.TaskGraphPage(ctx, p, project, "", MaxGraphTasks)
}

// TaskGraphPage returns at most limit tasks (up to MaxGraphTasks) ordered by id
// after an optional task id cursor, along with edges whose source task falls on
// the returned page.
func (s *Store) TaskGraphPage(ctx context.Context, p Principal, project, after string, limit int) (Graph, error) {
	if err := authorize(p, Human); err != nil {
		return Graph{}, err
	}
	if !validID(project) || (after != "" && !validID(after)) {
		return Graph{}, ErrInvalid
	}
	if limit == 0 {
		limit = MaxGraphTasks
	}
	if limit < 1 || limit > MaxGraphTasks {
		return Graph{}, ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Graph{}, err
	}
	defer tx.Rollback()
	if err := requireProject(ctx, tx, p, project, readPermission); err != nil {
		return Graph{}, err
	}
	graph := Graph{Tasks: make([]Task, 0), Dependencies: make([]Dependency, 0)}
	query := `SELECT ` + taskColumns + ` FROM cc_task WHERE tenant_id=? AND project_id=?`
	args := []any{p.TenantID, project}
	if after != "" {
		query += ` AND id>?`
		args = append(args, after)
	}
	query += ` ORDER BY id LIMIT ?`
	args = append(args, limit+1)
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return Graph{}, err
	}
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			rows.Close()
			return Graph{}, err
		}
		graph.Tasks = append(graph.Tasks, maskHumanTask(p, t))
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return Graph{}, err
	}
	if len(graph.Tasks) > limit {
		graph.Tasks = graph.Tasks[:limit]
		graph.Truncated = true
		graph.NextAfter = graph.Tasks[len(graph.Tasks)-1].ID
	}
	if err := attachTaskVerifiers(ctx, tx, p, project, graph.Tasks); err != nil {
		return Graph{}, err
	}
	included := make(map[string]bool, len(graph.Tasks))
	for _, t := range graph.Tasks {
		included[t.ID] = true
	}
	rows, err = tx.QueryContext(ctx, `SELECT task_id,depends_on,condition FROM cc_dependency WHERE tenant_id=? AND project_id=? ORDER BY task_id,depends_on`, p.TenantID, project)
	if err != nil {
		return Graph{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var d Dependency
		if err := rows.Scan(&d.TaskID, &d.DependsOn, &d.Condition); err != nil {
			return Graph{}, err
		}
		if (after == "" && !graph.Truncated) || included[d.TaskID] {
			graph.Dependencies = append(graph.Dependencies, d)
		}
	}
	return graph, rows.Err()
}
