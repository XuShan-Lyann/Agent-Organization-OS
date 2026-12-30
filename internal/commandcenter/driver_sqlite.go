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
	"database/sql/driver"
	"errors"

	// Register the same pure-Go SQLite driver already used by OpenAgent.
	_ "modernc.org/sqlite"
)

var errNilSQLiteRows = errors.New("sqlite: query returned nil driver.Rows")

// openSQLiteDB wraps modernc.org/sqlite so canceled contexts cannot trigger
// the driver's interruptOnDone race (which can return (nil, nil) from query,
// panicking database/sql.(*Rows).awaitDone, or silently skip exec statements).
// Context cancellation is still enforced before every driver call and by
// database/sql itself during connection acquisition, Rows iteration, and Tx.
func openSQLiteDB(dsn string) (*sql.DB, error) {
	probe, err := sql.Open("sqlite", "")
	if err != nil {
		return nil, err
	}
	baseDriver := probe.Driver()
	_ = probe.Close()
	return sql.OpenDB(&safeSQLiteConnector{
		dsn:    dsn,
		driver: &safeSQLiteDriver{base: baseDriver},
	}), nil
}

func detachedCtx(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return context.WithoutCancel(ctx)
}

func ctxErrOrNilRows(ctx context.Context) error {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	return errNilSQLiteRows
}

var (
	_ driver.Connector          = (*safeSQLiteConnector)(nil)
	_ driver.Driver             = (*safeSQLiteDriver)(nil)
	_ driver.Conn               = (*safeSQLiteConn)(nil)
	_ driver.ConnBeginTx        = (*safeSQLiteConn)(nil)
	_ driver.ConnPrepareContext = (*safeSQLiteConn)(nil)
	_ driver.ExecerContext      = (*safeSQLiteConn)(nil)
	_ driver.QueryerContext     = (*safeSQLiteConn)(nil)
	_ driver.Pinger             = (*safeSQLiteConn)(nil)
	_ driver.Stmt               = (*safeSQLiteStmt)(nil)
	_ driver.StmtExecContext    = (*safeSQLiteStmt)(nil)
	_ driver.StmtQueryContext   = (*safeSQLiteStmt)(nil)
)

type safeSQLiteConnector struct {
	dsn    string
	driver *safeSQLiteDriver
}

func (c *safeSQLiteConnector) Connect(ctx context.Context) (driver.Conn, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	return c.driver.Open(c.dsn)
}

func (c *safeSQLiteConnector) Driver() driver.Driver {
	return c.driver
}

type safeSQLiteDriver struct {
	base driver.Driver
}

func (d *safeSQLiteDriver) Open(name string) (driver.Conn, error) {
	conn, err := d.base.Open(name)
	if err != nil {
		return nil, err
	}
	return &safeSQLiteConn{base: conn}, nil
}

type safeSQLiteConn struct {
	base driver.Conn
}

func (c *safeSQLiteConn) Prepare(query string) (driver.Stmt, error) {
	stmt, err := c.base.Prepare(query)
	if err != nil {
		return nil, err
	}
	return &safeSQLiteStmt{base: stmt}, nil
}

func (c *safeSQLiteConn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	var (
		stmt driver.Stmt
		err  error
	)
	if p, ok := c.base.(driver.ConnPrepareContext); ok {
		stmt, err = p.PrepareContext(detachedCtx(ctx), query)
	} else {
		stmt, err = c.base.Prepare(query)
	}
	if err != nil {
		return nil, err
	}
	return &safeSQLiteStmt{base: stmt}, nil
}

func (c *safeSQLiteConn) Close() error {
	return c.base.Close()
}

func (c *safeSQLiteConn) Begin() (driver.Tx, error) {
	return c.base.Begin()
}

func (c *safeSQLiteConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	if b, ok := c.base.(driver.ConnBeginTx); ok {
		return b.BeginTx(detachedCtx(ctx), opts)
	}
	return c.base.Begin()
}

func (c *safeSQLiteConn) Ping(ctx context.Context) error {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	if p, ok := c.base.(driver.Pinger); ok {
		return p.Ping(detachedCtx(ctx))
	}
	return nil
}

func (c *safeSQLiteConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	ec, ok := c.base.(driver.ExecerContext)
	if !ok {
		return nil, driver.ErrSkip
	}
	return ec.ExecContext(detachedCtx(ctx), query, args)
}

func (c *safeSQLiteConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	qc, ok := c.base.(driver.QueryerContext)
	if !ok {
		return nil, driver.ErrSkip
	}
	rows, err := qc.QueryContext(detachedCtx(ctx), query, args)
	if err != nil {
		return nil, err
	}
	if rows == nil {
		return nil, ctxErrOrNilRows(ctx)
	}
	if ctx != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			_ = rows.Close()
			return nil, ctxErr
		}
	}
	return rows, nil
}

type safeSQLiteStmt struct {
	base driver.Stmt
}

func (s *safeSQLiteStmt) Close() error {
	return s.base.Close()
}

func (s *safeSQLiteStmt) NumInput() int {
	return s.base.NumInput()
}

func (s *safeSQLiteStmt) Exec(args []driver.Value) (driver.Result, error) {
	return s.base.Exec(args)
}

func (s *safeSQLiteStmt) ExecContext(ctx context.Context, args []driver.NamedValue) (driver.Result, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	ec, ok := s.base.(driver.StmtExecContext)
	if !ok {
		return nil, driver.ErrSkip
	}
	return ec.ExecContext(detachedCtx(ctx), args)
}

func (s *safeSQLiteStmt) Query(args []driver.Value) (driver.Rows, error) {
	rows, err := s.base.Query(args)
	if err != nil {
		return nil, err
	}
	if rows == nil {
		return nil, errNilSQLiteRows
	}
	return rows, nil
}

func (s *safeSQLiteStmt) QueryContext(ctx context.Context, args []driver.NamedValue) (driver.Rows, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	qc, ok := s.base.(driver.StmtQueryContext)
	if !ok {
		return nil, driver.ErrSkip
	}
	rows, err := qc.QueryContext(detachedCtx(ctx), args)
	if err != nil {
		return nil, err
	}
	if rows == nil {
		return nil, ctxErrOrNilRows(ctx)
	}
	if ctx != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			_ = rows.Close()
			return nil, ctxErr
		}
	}
	return rows, nil
}
