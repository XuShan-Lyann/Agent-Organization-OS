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
	"database/sql"
	"errors"
	"math"
)

type NotificationMode string

const (
	NotifyAll      NotificationMode = "all"
	NotifyRequests NotificationMode = "requests"
	NotifyMuted    NotificationMode = "muted"
)

func validNotificationMode(mode NotificationMode) bool {
	return mode == NotifyAll || mode == NotifyRequests || mode == NotifyMuted
}

type NotificationPreference struct {
	ProjectID string           `json:"project_id"`
	Mode      NotificationMode `json:"mode"`
	Version   int64            `json:"version"`
	UpdatedAt int64            `json:"updated_at"`
}

type SetNotificationPreference struct {
	Mode    NotificationMode `json:"mode"`
	Version int64            `json:"version"`
}

type ProjectNotification struct {
	NotificationPreference
	ProjectName       string `json:"project_name"`
	UnreadCount       int64  `json:"unread_count"`
	NotificationCount int64  `json:"notification_count"`
}

type WorkspaceNotifications struct {
	WorkspaceID string                `json:"workspace_id"`
	Items       []ProjectNotification `json:"items"`
	NextAfter   string                `json:"next_after,omitempty"`
}

func readNotificationPreference(ctx context.Context, tx *sql.Tx, p Principal, project string) (NotificationPreference, error) {
	preference := NotificationPreference{ProjectID: project, Mode: NotifyAll}
	err := tx.QueryRowContext(ctx, `SELECT mode,version,updated_at FROM cc_notification_preference WHERE tenant_id=? AND project_id=? AND actor_id=?`, p.TenantID, project, p.ActorID).Scan(&preference.Mode, &preference.Version, &preference.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return preference, nil
	}
	return preference, err
}

func (s *Store) GetNotificationPreference(ctx context.Context, p Principal, project string) (NotificationPreference, error) {
	if err := checkMessageReadScope(p, project, ""); err != nil {
		return NotificationPreference{}, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return NotificationPreference{}, err
	}
	defer tx.Rollback()
	if err := requireProject(ctx, tx, p, project, readPermission); err != nil {
		return NotificationPreference{}, err
	}
	return readNotificationPreference(ctx, tx, p, project)
}

// UpdateNotificationPreference changes only the current human's display
// preference. It never acknowledges messages or emits task/project events.
func (s *Store) UpdateNotificationPreference(ctx context.Context, p Principal, key, project string, in SetNotificationPreference) (NotificationPreference, error) {
	if err := checkMessageReadScope(p, project, ""); err != nil {
		return NotificationPreference{}, err
	}
	if !validNotificationMode(in.Mode) || in.Version < 0 {
		return NotificationPreference{}, ErrInvalid
	}
	return mutate(ctx, s, p, key, "notification.preference", struct {
		Project string
		Input   SetNotificationPreference
	}{project, in}, func(tx *sql.Tx) error {
		return requireProject(ctx, tx, p, project, readPermission)
	}, func(tx *sql.Tx) (NotificationPreference, error) {
		current, err := readNotificationPreference(ctx, tx, p, project)
		if err != nil {
			return NotificationPreference{}, err
		}
		if current.Version != in.Version {
			return NotificationPreference{}, ErrConflict
		}
		if current.Mode == in.Mode {
			return current, nil
		}
		if current.Version == math.MaxInt64 {
			return NotificationPreference{}, ErrInvalid
		}
		now := s.now().Unix()
		if current.Version == 0 {
			_, err = tx.ExecContext(ctx, `INSERT INTO cc_notification_preference(tenant_id,project_id,actor_id,mode,version,updated_at) VALUES(?,?,?,?,1,?)`, p.TenantID, project, p.ActorID, in.Mode, now)
		} else {
			var result sql.Result
			result, err = tx.ExecContext(ctx, `UPDATE cc_notification_preference SET mode=?,version=version+1,updated_at=? WHERE tenant_id=? AND project_id=? AND actor_id=? AND version=?`, in.Mode, now, p.TenantID, project, p.ActorID, in.Version)
			if err == nil {
				var changed int64
				changed, err = result.RowsAffected()
				if err == nil && changed != 1 {
					return NotificationPreference{}, ErrConflict
				}
			}
		}
		if err != nil {
			return NotificationPreference{}, err
		}
		return NotificationPreference{ProjectID: project, Mode: in.Mode, Version: current.Version + 1, UpdatedAt: now}, nil
	})
}

// NotificationSummary returns a bounded, consistent page of badges for an
// accessible workspace. Counts use only project-wide read cursors. Own human
// messages remain unread until acknowledged, but do not alert their author.
// No message bodies, other actors' preferences or delivery jobs are returned.
func (s *Store) NotificationSummary(ctx context.Context, p Principal, workspace, after string, limit int) (WorkspaceNotifications, error) {
	if err := authorize(p, Human); err != nil {
		return WorkspaceNotifications{}, err
	}
	if !validID(workspace) || (after != "" && !validID(after)) || limit < 1 || limit > 100 {
		return WorkspaceNotifications{}, ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return WorkspaceNotifications{}, err
	}
	defer tx.Rollback()
	if err := requireWorkspace(ctx, tx, p, workspace, readPermission); err != nil {
		return WorkspaceNotifications{}, err
	}
	// Bound the project page before doing any unread-range aggregation.
	rows, err := tx.QueryContext(ctx, `WITH project_page AS (
		SELECT p.tenant_id,p.id,p.name FROM cc_project p
		JOIN cc_project_workspace w ON w.tenant_id=p.tenant_id AND w.project_id=p.id
		WHERE p.tenant_id=? AND w.workspace_id=? AND p.id>? ORDER BY p.id LIMIT ?
	) SELECT p.id,p.name,COALESCE(n.mode,'all'),COALESCE(n.version,0),COALESCE(n.updated_at,0),COUNT(m.sequence),
		COALESCE(SUM(CASE WHEN m.sequence IS NULL OR redaction.message_id IS NOT NULL OR (m.actor_kind='human' AND m.actor_id=?) OR n.mode='muted' THEN 0
		WHEN COALESCE(n.mode,'all')='all' OR m.message_type IN ('request.help','request.tool','proposal.replan','approval.request') THEN 1 ELSE 0 END),0)
	FROM project_page p
	LEFT JOIN cc_notification_preference n ON n.tenant_id=p.tenant_id AND n.project_id=p.id AND n.actor_id=?
	LEFT JOIN cc_message_read_state r ON r.tenant_id=p.tenant_id AND r.project_id=p.id AND r.actor_id=? AND r.task_id=''
	LEFT JOIN cc_message m ON m.tenant_id=p.tenant_id AND m.project_id=p.id AND m.sequence>COALESCE(r.cursor,0)
	LEFT JOIN cc_message_redaction redaction ON redaction.tenant_id=m.tenant_id AND redaction.project_id=m.project_id AND redaction.message_id=m.id
	GROUP BY p.id,p.name,n.mode,n.version,n.updated_at ORDER BY p.id`, p.TenantID, workspace, after, limit+1, p.ActorID, p.ActorID, p.ActorID)
	if err != nil {
		return WorkspaceNotifications{}, err
	}
	defer rows.Close()
	page := WorkspaceNotifications{WorkspaceID: workspace, Items: make([]ProjectNotification, 0, limit)}
	for rows.Next() {
		var item ProjectNotification
		if err := rows.Scan(&item.ProjectID, &item.ProjectName, &item.Mode, &item.Version, &item.UpdatedAt, &item.UnreadCount, &item.NotificationCount); err != nil {
			return WorkspaceNotifications{}, err
		}
		if len(page.Items) == limit {
			page.NextAfter = page.Items[limit-1].ProjectID
			break
		}
		page.Items = append(page.Items, item)
	}
	return page, rows.Err()
}
