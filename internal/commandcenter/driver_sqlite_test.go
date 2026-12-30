// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
// SPDX-License-Identifier: Apache-2.0

package commandcenter

import (
	"context"
	"fmt"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"
)

func TestSQLiteQueryAndExecContextCancellationRace(t *testing.T) {
	t.Run("concurrent_query_tx_and_stmt_cancellation", func(t *testing.T) {
		db, err := openSQLiteDB(filepath.Join(t.TempDir(), "cancel-race.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		db.SetMaxOpenConns(1)
		db.SetMaxIdleConns(1)

		if _, err := db.Exec(`CREATE TABLE items(id INTEGER PRIMARY KEY, val TEXT)`); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 40; i++ {
			if _, err := db.Exec(`INSERT INTO items(id, val) VALUES(?, ?)`, i, fmt.Sprintf("item-%d", i)); err != nil {
				t.Fatal(err)
			}
		}
		stmt, err := db.Prepare(`SELECT id, val FROM items WHERE id >= ?`)
		if err != nil {
			t.Fatal(err)
		}
		defer stmt.Close()

		var wg sync.WaitGroup
		for worker := 0; worker < 8; worker++ {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				for i := 0; i < 250; i++ {
					ctx, cancel := context.WithCancel(context.Background())
					done := make(chan struct{})
					delay := time.Duration((id*7+i*13)%41) * time.Microsecond
					go func() {
						if delay == 0 {
							runtime.Gosched()
						} else {
							timer := time.NewTimer(delay)
							select {
							case <-timer.C:
							case <-done:
								timer.Stop()
								return
							}
						}
						cancel()
					}()

					switch i % 5 {
					case 0:
						rows, qErr := db.QueryContext(ctx, `SELECT id, val FROM items WHERE id >= ?`, i%20)
						if qErr == nil && rows != nil {
							for rows.Next() {
								var rowID int
								var val string
								_ = rows.Scan(&rowID, &val)
							}
							_ = rows.Err()
							_ = rows.Close()
						}
					case 1:
						var rowID int
						var val string
						_ = db.QueryRowContext(ctx, `SELECT id, val FROM items WHERE id = ?`, i%40).Scan(&rowID, &val)
					case 2:
						tx, txErr := db.BeginTx(ctx, nil)
						if txErr == nil {
							rows, qErr := tx.QueryContext(ctx, `SELECT id, val FROM items ORDER BY id`)
							if qErr == nil && rows != nil {
								for rows.Next() {
									var rowID int
									var val string
									_ = rows.Scan(&rowID, &val)
								}
								_ = rows.Err()
								_ = rows.Close()
							}
							_ = tx.Rollback()
						}
					case 3:
						rows, qErr := stmt.QueryContext(ctx, i%20)
						if qErr == nil && rows != nil {
							for rows.Next() {
								var rowID int
								var val string
								_ = rows.Scan(&rowID, &val)
							}
							_ = rows.Err()
							_ = rows.Close()
						}
					case 4:
						_ = db.PingContext(ctx)
					}

					close(done)
					cancel()
				}
			}(worker)
		}
		wg.Wait()

		var count int
		if err := db.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM items`).Scan(&count); err != nil {
			t.Fatalf("post-stress query failed: %v", err)
		}
		if count != 40 {
			t.Fatalf("expected 40 rows after read stress, got %d", count)
		}
	})

	t.Run("exec_context_never_silently_drops_committed_writes", func(t *testing.T) {
		db, err := openSQLiteDB(filepath.Join(t.TempDir(), "exec-cancel.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		db.SetMaxOpenConns(1)
		db.SetMaxIdleConns(1)

		if _, err := db.Exec(`CREATE TABLE writes(seq INTEGER PRIMARY KEY)`); err != nil {
			t.Fatal(err)
		}
		committed := 0
		for i := 0; i < 300; i++ {
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan struct{})
			delay := time.Duration((i*11)%37) * time.Microsecond
			go func() {
				if delay == 0 {
					runtime.Gosched()
				} else {
					timer := time.NewTimer(delay)
					select {
					case <-timer.C:
					case <-done:
						timer.Stop()
						return
					}
				}
				cancel()
			}()
			_, execErr := db.ExecContext(ctx, `INSERT INTO writes(seq) VALUES(?)`, i)
			close(done)
			cancel()
			if execErr == nil {
				committed++
			}
		}

		var persisted int
		if err := db.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM writes`).Scan(&persisted); err != nil {
			t.Fatalf("count writes failed: %v", err)
		}
		if persisted != committed {
			t.Fatalf("silent write drop/phantom mismatch: persisted=%d committed=%d", persisted, committed)
		}
	})

	t.Run("empty_query_returns_error_instead_of_nil_rows", func(t *testing.T) {
		db, err := openSQLiteDB(filepath.Join(t.TempDir(), "empty-query.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		db.SetMaxOpenConns(1)
		db.SetMaxIdleConns(1)

		for _, q := range []string{"", "   ", "/* comment */"} {
			rows, qErr := db.QueryContext(context.Background(), q)
			if qErr == nil {
				if rows != nil {
					_ = rows.Close()
				}
				t.Fatalf("expected error for empty query %q, got nil", q)
			}
		}
	})

	t.Run("store_operations_under_concurrent_context_cancellation", func(t *testing.T) {
		store, err := Open(filepath.Join(t.TempDir(), "store-cancel.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer store.Close()

		bg := context.Background()
		owner := Principal{TenantID: "org-cancel", ActorID: "owner-1", Kind: Human}
		org, err := store.CreateOrganization(bg, owner, "cancel-org", "Cancel Race Org")
		if err != nil {
			t.Fatal(err)
		}
		owner.TenantID = org.ID
		const projectID = "cancel-proj"
		if _, err := store.CreateProject(bg, owner, "cancel-proj", projectID, "Cancel Project"); err != nil {
			t.Fatal(err)
		}
		task, err := store.CreateTask(bg, owner, "cancel-task", projectID, NewTask{
			ID: "t-1", Title: "Cancel probe", Objective: "Read under cancellation", Acceptance: "no panic", Budget: 10,
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.SendMessage(bg, owner, "cancel-msg-0", projectID, NewMessage{
			Type: MessageSend, TaskID: task.ID, Text: "initial message",
		}); err != nil {
			t.Fatal(err)
		}

		var wg sync.WaitGroup
		for worker := 0; worker < 6; worker++ {
			wg.Add(1)
			go func(id int) {
				defer wg.Done()
				for i := 0; i < 80; i++ {
					ctx, cancel := context.WithCancel(context.Background())
					done := make(chan struct{})
					delay := time.Duration((id*17+i*23)%60) * time.Microsecond
					go func() {
						if delay == 0 {
							runtime.Gosched()
						} else {
							timer := time.NewTimer(delay)
							select {
							case <-timer.C:
							case <-done:
								timer.Stop()
								return
							}
						}
						cancel()
					}()

					switch i % 9 {
					case 0:
						_, _ = store.GetTask(ctx, owner, projectID, task.ID)
					case 1:
						_, _ = store.TaskGraph(ctx, owner, projectID)
					case 2:
						_, _ = store.TaskFacts(ctx, owner, projectID, task.ID)
					case 3:
						_, _ = store.TaskDeliverables(ctx, owner, projectID, task.ID)
					case 4:
						_, _ = store.Attention(ctx, owner, projectID, AttentionRequest{Limit: 20})
					case 5:
						_, _ = store.IDEWorkspace(ctx, owner, projectID, task.ID)
					case 6:
						_, _ = store.Messages(ctx, owner, projectID, 0, 20, task.ID)
					case 7:
						_, _ = store.Events(ctx, owner, projectID, 0, 20)
					case 8:
						_, _ = store.SendMessage(ctx, owner, fmt.Sprintf("cancel-w%d-%d", id, i), projectID, NewMessage{
							Type: MessageSend, TaskID: task.ID, Text: "concurrent cancel write",
						})
					}

					close(done)
					cancel()
				}
			}(worker)
		}
		wg.Wait()

		gotTask, err := store.GetTask(bg, owner, projectID, task.ID)
		if err != nil || gotTask.ID != task.ID {
			t.Fatalf("post-stress GetTask failed: task=%+v err=%v", gotTask, err)
		}
		facts, err := store.TaskFacts(bg, owner, projectID, task.ID)
		if err != nil || facts.TaskID != task.ID {
			t.Fatalf("post-stress TaskFacts failed: facts=%+v err=%v", facts, err)
		}
	})
}
