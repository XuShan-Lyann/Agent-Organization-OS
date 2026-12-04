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

const (
	maxSubscriptions    = 20
	maxSubscriptionPage = 100
)

const subscriptionColumns = `id,project_id,cursor,delivered_through,version,created_at,updated_at`

func scanSubscription(row rowScanner) (EventSubscription, error) {
	var sub EventSubscription
	err := row.Scan(&sub.ID, &sub.ProjectID, &sub.Cursor, &sub.DeliveredThrough, &sub.Version, &sub.CreatedAt, &sub.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return EventSubscription{}, ErrNotFound
	}
	return sub, err
}

func readSubscription(ctx context.Context, tx *sql.Tx, p Principal, project, id string) (EventSubscription, error) {
	return scanSubscription(tx.QueryRowContext(ctx, `SELECT `+subscriptionColumns+` FROM cc_event_subscription WHERE tenant_id=? AND project_id=? AND actor_id=? AND id=?`, p.TenantID, project, p.ActorID, id))
}

// Cursor values are global event sequences but must refer to an event visible
// in the specific project, or zero for a complete replay.
func validateEventCursor(ctx context.Context, tx *sql.Tx, p Principal, project string, cursor int64) error {
	if cursor < 0 {
		return ErrInvalid
	}
	if cursor == 0 {
		return nil
	}
	ok, err := exists(ctx, tx, `SELECT EXISTS(SELECT 1 FROM cc_event WHERE tenant_id=? AND project_id=? AND sequence=?)`, p.TenantID, project, cursor)
	if err != nil {
		return err
	}
	if !ok {
		return ErrInvalid
	}
	return nil
}

func (s *Store) CreateSubscription(ctx context.Context, p Principal, key, project string, in NewSubscription) (EventSubscription, error) {
	if err := authorize(p, Human); err != nil {
		return EventSubscription{}, err
	}
	if !validID(project) || !validID(in.ID) || in.StartAfter < 0 {
		return EventSubscription{}, ErrInvalid
	}
	return mutate(ctx, s, p, key, "subscription.create", struct {
		Project string
		Input   NewSubscription
	}{project, in}, func(tx *sql.Tx) error {
		return requireProject(ctx, tx, p, project, readPermission)
	}, func(tx *sql.Tx) (EventSubscription, error) {
		if err := validateEventCursor(ctx, tx, p, project, in.StartAfter); err != nil {
			return EventSubscription{}, err
		}
		if _, err := readSubscription(ctx, tx, p, project, in.ID); err == nil {
			return EventSubscription{}, ErrConflict
		} else if !errors.Is(err, ErrNotFound) {
			return EventSubscription{}, err
		}
		var count int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM cc_event_subscription WHERE tenant_id=? AND project_id=? AND actor_id=?`, p.TenantID, project, p.ActorID).Scan(&count); err != nil {
			return EventSubscription{}, err
		}
		if count >= maxSubscriptions {
			return EventSubscription{}, ErrSubscriptionLimit
		}
		now := s.now().Unix()
		sub := EventSubscription{ID: in.ID, ProjectID: project, Cursor: in.StartAfter, DeliveredThrough: in.StartAfter, Version: 1, CreatedAt: now, UpdatedAt: now}
		_, err := tx.ExecContext(ctx, `INSERT INTO cc_event_subscription(tenant_id,project_id,actor_id,id,cursor,delivered_through,version,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?)`, p.TenantID, project, p.ActorID, sub.ID, sub.Cursor, sub.DeliveredThrough, sub.Version, now, now)
		return sub, err
	})
}

func (s *Store) Subscriptions(ctx context.Context, p Principal, project string) ([]EventSubscription, error) {
	if err := authorize(p, Human); err != nil {
		return nil, err
	}
	if !validID(project) {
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
	rows, err := tx.QueryContext(ctx, `SELECT `+subscriptionColumns+` FROM cc_event_subscription WHERE tenant_id=? AND project_id=? AND actor_id=? ORDER BY id`, p.TenantID, project, p.ActorID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := make([]EventSubscription, 0)
	for rows.Next() {
		sub, err := scanSubscription(rows)
		if err != nil {
			return nil, err
		}
		list = append(list, sub)
	}
	return list, rows.Err()
}

func (s *Store) Subscription(ctx context.Context, p Principal, project, id string) (EventSubscription, error) {
	if err := authorize(p, Human); err != nil {
		return EventSubscription{}, err
	}
	if !validID(project) || !validID(id) {
		return EventSubscription{}, ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return EventSubscription{}, err
	}
	defer tx.Rollback()
	if err := requireProject(ctx, tx, p, project, readPermission); err != nil {
		return EventSubscription{}, err
	}
	return readSubscription(ctx, tx, p, project, id)
}

func (s *Store) persistSubscription(ctx context.Context, tx *sql.Tx, p Principal, sub *EventSubscription, previousVersion int64) error {
	if previousVersion == math.MaxInt64 {
		return ErrConflict
	}
	sub.Version = previousVersion + 1
	sub.UpdatedAt = s.now().Unix()
	r, err := tx.ExecContext(ctx, `UPDATE cc_event_subscription SET cursor=?,delivered_through=?,version=?,updated_at=? WHERE tenant_id=? AND project_id=? AND actor_id=? AND id=? AND version=?`, sub.Cursor, sub.DeliveredThrough, sub.Version, sub.UpdatedAt, p.TenantID, sub.ProjectID, p.ActorID, sub.ID, previousVersion)
	if err != nil {
		return err
	}
	n, err := r.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrConflict
	}
	return nil
}

// PollEvents reads from the acknowledged cursor and persists only the upper
// delivery watermark. Repeated polling is safe and returns unacknowledged
// events again. It never modifies project tasks or emits project events.
func (s *Store) PollEvents(ctx context.Context, p Principal, project, id string, in PollSubscription) (EventBatch, error) {
	if err := authorize(p, Human); err != nil {
		return EventBatch{}, err
	}
	if !validID(project) || !validID(id) || in.Limit < 1 || in.Limit > maxSubscriptionPage {
		return EventBatch{}, ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return EventBatch{}, err
	}
	defer tx.Rollback()
	if err := requireProject(ctx, tx, p, project, readPermission); err != nil {
		return EventBatch{}, err
	}
	sub, err := readSubscription(ctx, tx, p, project, id)
	if err != nil {
		return EventBatch{}, err
	}
	events, err := queryEvents(ctx, tx, p, project, sub.Cursor, in.Limit+1)
	if err != nil {
		return EventBatch{}, err
	}
	hasMore := len(events) > in.Limit
	if hasMore {
		events = events[:in.Limit]
	}
	if len(events) != 0 && events[len(events)-1].Sequence > sub.DeliveredThrough {
		sub.DeliveredThrough = events[len(events)-1].Sequence
		if err := s.persistSubscription(ctx, tx, p, &sub, sub.Version); err != nil {
			return EventBatch{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return EventBatch{}, err
	}
	return EventBatch{Subscription: sub, Events: events, HasMore: hasMore}, nil
}

func (s *Store) AcknowledgeSubscription(ctx context.Context, p Principal, key, project, id string, in AcknowledgeEvents) (EventSubscription, error) {
	if err := authorize(p, Human); err != nil {
		return EventSubscription{}, err
	}
	if !validID(project) || !validID(id) || in.Version <= 0 || in.Cursor < 0 {
		return EventSubscription{}, ErrInvalid
	}
	return mutate(ctx, s, p, key, "subscription.ack", struct {
		Project, ID string
		Input       AcknowledgeEvents
	}{project, id, in}, func(tx *sql.Tx) error {
		return requireProject(ctx, tx, p, project, readPermission)
	}, func(tx *sql.Tx) (EventSubscription, error) {
		sub, err := readSubscription(ctx, tx, p, project, id)
		if err != nil {
			return EventSubscription{}, err
		}
		if sub.Version != in.Version || in.Cursor < sub.Cursor || in.Cursor > sub.DeliveredThrough {
			return EventSubscription{}, ErrConflict
		}
		if err := validateEventCursor(ctx, tx, p, project, in.Cursor); err != nil {
			return EventSubscription{}, err
		}
		if sub.Cursor == in.Cursor {
			return sub, nil
		}
		sub.Cursor = in.Cursor
		if err := s.persistSubscription(ctx, tx, p, &sub, sub.Version); err != nil {
			return EventSubscription{}, err
		}
		return sub, nil
	})
}
