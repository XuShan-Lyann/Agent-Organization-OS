// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

package commandcenter

import (
	"context"
	"database/sql"
	"time"
)

func migrateExecutionTermination(tx *sql.Tx) error {
	present, err := tableExists(tx, "cc_execution")
	if err != nil || !present {
		return err
	}
	exists, err := tableHasColumn(tx, "cc_execution", "termination_confirmed")
	if err != nil {
		return err
	}
	if !exists {
		if _, err := tx.Exec(`ALTER TABLE cc_execution ADD COLUMN termination_confirmed INTEGER NOT NULL DEFAULT 0 CHECK(termination_confirmed IN (0,1))`); err != nil {
			return err
		}
		// A legacy local receipt was updated only after the runner returned.
		// The cancelled row by itself could have preceded process exit. For
		// SSH and remote failures the old receipt did not distinguish a lost
		// transport from a definitive termination.
		if _, err := tx.Exec(`
WITH cancelled_receipts AS (
  SELECT tenant_id, actor_kind || ':' || actor_id AS requested_by,
    json_extract(response, '$.project_id') AS project_id,
    json_extract(response, '$.task_id') AS task_id,
    json_extract(response, '$.id') AS id
  FROM cc_command
  WHERE json_valid(response) AND json_extract(response, '$.state') = 'cancelled'
)
UPDATE cc_execution AS e SET termination_confirmed=1
WHERE e.state='succeeded' OR (e.state<>'running' AND EXISTS (
  SELECT 1 FROM cc_adapter a
  WHERE a.tenant_id=e.tenant_id AND a.workspace_id=e.workspace_id
    AND a.id=e.adapter_id AND a.kind='local'
    AND json_valid(a.config)
    AND COALESCE(json_extract(a.config, '$.local.isolation.mode'), '') <> 'container'
) AND (e.state<>'cancelled' OR EXISTS (
  SELECT 1 FROM cancelled_receipts r
  WHERE r.tenant_id=e.tenant_id AND r.requested_by=e.requested_by
    AND r.project_id=e.project_id AND r.task_id=e.task_id AND r.id=e.id
)))`); err != nil {
			return err
		}
	}
	_, err = tx.Exec(`CREATE INDEX IF NOT EXISTS cc_execution_unconfirmed ON cc_execution(tenant_id,project_id,task_id) WHERE termination_confirmed=0;
CREATE INDEX IF NOT EXISTS cc_execution_by_id ON cc_execution(id)`)
	return err
}

// migrateExecutionTerminationV37 repairs databases already stamped v36 whose
// historical SSH executions failed with an explicit positive remote exit code.
// runSSH only assigns exit_code>0 from *ssh.ExitError (ExitStatus), which proves
// the remote command exited; transport loss, signals, and local cancellation
// record exit_code=-1 and intentionally remain unconfirmed until reconfirmed.
func migrateExecutionTerminationV37(tx *sql.Tx) error {
	present, err := tableExists(tx, "cc_execution")
	if err != nil || !present {
		return err
	}
	hasCol, err := tableHasColumn(tx, "cc_execution", "termination_confirmed")
	if err != nil || !hasCol {
		return err
	}
	_, err = tx.Exec(`UPDATE cc_execution AS e SET termination_confirmed=1
WHERE e.termination_confirmed=0 AND e.state=? AND COALESCE(e.exit_code,0)>0 AND EXISTS (
  SELECT 1 FROM cc_adapter a
  WHERE a.tenant_id=e.tenant_id AND a.workspace_id=e.workspace_id
    AND a.id=e.adapter_id AND a.kind='ssh'
)`, ExecutionFailed)
	return err
}

// migrateExecutionTerminationV38 repairs container termination_confirmed flags
// wrongly backfilled to 1 by the v36 migration (e.g. commit 3a605210) and carried
// into databases stamped v36 or already stamped v37 by released v37 builds.
// Those backfills treated container-mode local adapters like plain host local
// processes, where a recorded receipt only proved the host CLI returned, not that
// the container workload exited on the daemon. To converge v35 -> historical v36
// -> v38 with direct v35 -> v38 (migrateExecutionTermination excludes container
// mode from non-succeeded backfill), non-running, non-succeeded rows of container
// local adapters are reset to termination_confirmed=0. This is fail-closed: tasks
// stay fenced by requireTaskExecutionIdle until OCI daemon reconfirmation
// (confirmContainerTermination via CancelExecution) proves the container is gone.
// Succeeded executions, non-container local rows, SSH rows (v37 backfill), and
// running executions are never touched.
func migrateExecutionTerminationV38(tx *sql.Tx) error {
	present, err := tableExists(tx, "cc_execution")
	if err != nil || !present {
		return err
	}
	hasCol, err := tableHasColumn(tx, "cc_execution", "termination_confirmed")
	if err != nil || !hasCol {
		return err
	}
	_, err = tx.Exec(`UPDATE cc_execution AS e SET termination_confirmed=0
WHERE e.termination_confirmed=1 AND e.state<>'running' AND e.state<>'succeeded' AND EXISTS (
  SELECT 1 FROM cc_adapter a
  WHERE a.tenant_id=e.tenant_id AND a.workspace_id=e.workspace_id
    AND a.id=e.adapter_id AND a.kind='local'
    AND json_valid(a.config)
    AND COALESCE(json_extract(a.config, '$.local.isolation.mode'), '') = ?
)`, string(IsolationContainer))
	return err
}

// A cancellation issued by a different Store only updates the database. The
// owning runner also observes that update so it can stop and settle its work.
func (s *Store) watchExecutionCancellation(ctx context.Context, id string, cancel context.CancelCauseFunc) {
	const interval = 250 * time.Millisecond
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			state, err := s.durableExecutionState(ctx, id)
			if err == nil && state != ExecutionRunning {
				cancel(errExecutionCancelled)
				return
			}
		}
	}
}
