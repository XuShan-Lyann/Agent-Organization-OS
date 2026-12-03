// Copyright 2026 The OpenAgent Authors. All Rights Reserved.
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

package tool

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestExcelRoundTripWithCurrentExcelize(t *testing.T) {
	path := filepath.Join(t.TempDir(), "round-trip.xlsx")
	const csvData = "name,value\nAlice,1\nBob,2\n"

	rows, cols, err := writeExcelFile(path, "Sheet1", csvData)
	if err != nil {
		t.Fatalf("writeExcelFile: %v", err)
	}
	if rows != 3 || cols != 2 {
		t.Fatalf("writeExcelFile returned %d rows, %d cols; want 3, 2", rows, cols)
	}

	got, err := readExcelFile(path, "")
	if err != nil {
		t.Fatalf("readExcelFile: %v", err)
	}
	if !strings.HasPrefix(got, "Sheet: Sheet1 (3 rows)\n") {
		t.Fatalf("unexpected header: %q", got)
	}
	if !strings.Contains(got, csvData) {
		t.Fatalf("round trip lost data: %q", got)
	}
}

func TestExcelReadRejectsUnknownSheet(t *testing.T) {
	path := filepath.Join(t.TempDir(), "round-trip.xlsx")
	if _, _, err := writeExcelFile(path, "Sheet1", "a,b\n1,2\n"); err != nil {
		t.Fatalf("writeExcelFile: %v", err)
	}
	if _, err := readExcelFile(path, "Missing"); err == nil {
		t.Fatal("readExcelFile accepted an unknown sheet")
	}
}

func TestExcelWriteRejectsMalformedCSV(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bad.xlsx")
	if _, _, err := writeExcelFile(path, "Sheet1", "a,\"unterminated\n"); err == nil {
		t.Fatal("writeExcelFile accepted malformed CSV")
	}
}
