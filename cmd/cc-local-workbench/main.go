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

// cc-local-workbench is an isolated, human-only SQLite workbench. It does not
// import the OpenAgent server, runtime, integrations, or authentication system.
package main

import (
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	_ "embed"
	"encoding/hex"
	"flag"
	"fmt"
	"html/template"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

//go:embed index.html
var indexHTML string

//go:embed workbench.css
var stylesheet []byte

//go:embed install.js
var installScript []byte

//go:embed workbench.webmanifest
var manifest []byte

const appPath = "/command-center/app"

type record struct {
	ID        int64
	Title     string
	Notes     string
	Completed bool
	CreatedAt string
}

type workbench struct {
	db      *sql.DB
	host    string
	csrf    string
	page    *template.Template
	icon192 []byte
	icon512 []byte
}

func newWorkbench(db *sql.DB, host, assetDir string) (*workbench, error) {
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS manual_records (
		id INTEGER PRIMARY KEY,
		title TEXT NOT NULL,
		notes TEXT NOT NULL DEFAULT '',
		completed INTEGER NOT NULL DEFAULT 0 CHECK (completed IN (0, 1)),
		created_at TEXT NOT NULL
	)`); err != nil {
		return nil, err
	}
	var token [32]byte
	if _, err := rand.Read(token[:]); err != nil {
		return nil, err
	}
	icon192, err := os.ReadFile(filepath.Join(assetDir, "command-center-icon-192.png"))
	if err != nil {
		return nil, err
	}
	icon512, err := os.ReadFile(filepath.Join(assetDir, "command-center-icon-512.png"))
	if err != nil {
		return nil, err
	}
	page, err := template.New("workbench").Parse(indexHTML)
	if err != nil {
		return nil, err
	}
	return &workbench{db: db, host: host, csrf: hex.EncodeToString(token[:]), page: page, icon192: icon192, icon512: icon512}, nil
}

func (a *workbench) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// A loopback listener alone does not protect against DNS rebinding or
	// cross-site form submissions. Accept only the configured literal host.
	if r.Host != a.host {
		http.Error(w, "Invalid host", http.StatusForbidden)
		return
	}
	w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self'; script-src 'self'; img-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		switch r.URL.Path {
		case "/":
			http.Redirect(w, r, appPath, http.StatusSeeOther)
		case appPath:
			a.show(w, r)
		case "/workbench.css":
			asset(w, r, "text/css; charset=utf-8", stylesheet)
		case "/install.js":
			asset(w, r, "text/javascript; charset=utf-8", installScript)
		case "/workbench.webmanifest":
			asset(w, r, "application/manifest+json", manifest)
		case "/command-center-icon-192.png":
			asset(w, r, "image/png", a.icon192)
		case "/command-center-icon-512.png":
			asset(w, r, "image/png", a.icon512)
		case "/healthz":
			if err := a.db.PingContext(r.Context()); err != nil {
				http.Error(w, "SQLite unavailable", http.StatusServiceUnavailable)
				return
			}
			asset(w, r, "text/plain; charset=utf-8", []byte("local workbench ready\n"))
		default:
			http.NotFound(w, r)
		}
		return
	}
	if r.Method != http.MethodPost || (r.URL.Path != "/records" && r.URL.Path != "/records/complete") {
		http.NotFound(w, r)
		return
	}
	if origin := r.Header.Get("Origin"); origin != "" && origin != "http://"+a.host {
		http.Error(w, "Invalid origin", http.StatusForbidden)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form", http.StatusBadRequest)
		return
	}
	if subtle.ConstantTimeCompare([]byte(r.PostForm.Get("csrf")), []byte(a.csrf)) != 1 {
		http.Error(w, "Invalid form token; reload the workbench", http.StatusForbidden)
		return
	}
	if r.URL.Path == "/records" {
		title := strings.TrimSpace(r.PostForm.Get("title"))
		notes := strings.TrimSpace(r.PostForm.Get("notes"))
		if len([]rune(title)) == 0 || len([]rune(title)) > 120 || len([]rune(notes)) > 2000 {
			http.Error(w, "Title must be 1–120 characters; notes at most 2000", http.StatusBadRequest)
			return
		}
		if _, err := a.db.ExecContext(r.Context(), `INSERT INTO manual_records (title, notes, created_at) VALUES (?, ?, ?)`, title, notes, time.Now().UTC().Format(time.RFC3339)); err != nil {
			http.Error(w, "Unable to save record", http.StatusInternalServerError)
			return
		}
	} else {
		id, err := strconv.ParseInt(r.PostForm.Get("id"), 10, 64)
		if err != nil || id <= 0 {
			http.Error(w, "Invalid record", http.StatusBadRequest)
			return
		}
		if _, err := a.db.ExecContext(r.Context(), `UPDATE manual_records SET completed = 1 WHERE id = ?`, id); err != nil {
			http.Error(w, "Unable to save record", http.StatusInternalServerError)
			return
		}
	}
	http.Redirect(w, r, appPath, http.StatusSeeOther)
}

func asset(w http.ResponseWriter, r *http.Request, contentType string, data []byte) {
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	if r.Method != http.MethodHead {
		_, _ = w.Write(data)
	}
}

func (a *workbench) show(w http.ResponseWriter, r *http.Request) {
	rows, err := a.db.QueryContext(r.Context(), `SELECT id, title, notes, completed, created_at FROM manual_records ORDER BY completed, id DESC`)
	if err != nil {
		http.Error(w, "Unable to load records", http.StatusInternalServerError)
		return
	}
	defer rows.Close()
	var records []record
	for rows.Next() {
		var item record
		if err := rows.Scan(&item.ID, &item.Title, &item.Notes, &item.Completed, &item.CreatedAt); err != nil {
			http.Error(w, "Unable to load records", http.StatusInternalServerError)
			return
		}
		records = append(records, item)
	}
	if err := rows.Err(); err != nil {
		http.Error(w, "Unable to load records", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if r.Method == http.MethodHead {
		return
	}
	if err := a.page.Execute(w, struct {
		CSRF    string
		Records []record
	}{a.csrf, records}); err != nil {
		log.Printf("Render error: %v", err)
	}
}

func run() error {
	port := flag.Int("port", 14001, "local loopback port")
	dataPath := flag.String("data", "data/local-workbench/workbench.db", "independent SQLite database")
	assets := flag.String("assets", "web/public", "directory containing Command Center icons")
	flag.Parse()
	if *port < 1 || *port > 65535 {
		return fmt.Errorf("invalid port")
	}
	// Reserve the port before creating or changing database files.
	host := net.JoinHostPort("127.0.0.1", strconv.Itoa(*port))
	listener, err := net.Listen("tcp", host)
	if err != nil {
		return err
	}
	defer listener.Close()
	if err := os.MkdirAll(filepath.Dir(*dataPath), 0o700); err != nil {
		return err
	}
	db, err := sql.Open("sqlite", *dataPath)
	if err != nil {
		return err
	}
	defer db.Close()
	app, err := newWorkbench(db, host, *assets)
	if err != nil {
		return err
	}
	server := &http.Server{
		Handler: app, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second,
		WriteTimeout: 30 * time.Second, IdleTimeout: 30 * time.Second,
	}
	log.Printf("Isolated local workbench: http://%s%s", host, appPath)
	return server.Serve(listener)
}

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}
