package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type queryOut struct {
	Columns []string         `json:"columns"`
	Rows    []map[string]any `json:"rows"`
}

func queryJSON(t *testing.T, sqlText string, args ...any) queryOut {
	t.Helper()
	text := okText(t, handleQuery, map[string]any{"db": "app.db", "sql": sqlText, "args": args})
	var out queryOut
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatalf("%v: %s", err, text)
	}
	return out
}

func execSQL(t *testing.T, sqlText string) {
	t.Helper()
	okText(t, handleExecute, map[string]any{"db": "app.db", "sql": sqlText})
}

// A script that fails between BEGIN and COMMIT must not leave its transaction
// open: the calls after it would write inside it.
func TestExecuteRollsBackAFailedScript(t *testing.T) {
	withRoot(t)
	okText(t, handleOpenDB, map[string]any{"db": "app.db"})
	execSQL(t, "CREATE TABLE n(v INTEGER NOT NULL)")

	msg, failed := resultText(t, mustCall(t, handleExecute, map[string]any{
		"db": "app.db", "sql": "BEGIN; INSERT INTO n VALUES (1); INSERT INTO n VALUES (NULL); COMMIT;",
	}))
	if !failed || !strings.Contains(msg, "rolled back") {
		t.Fatalf("got %q", msg)
	}
	execSQL(t, "INSERT INTO n VALUES (2)")
	// query reads through another connection, so it only sees what was saved.
	if out := queryJSON(t, "SELECT v FROM n"); len(out.Rows) != 1 || out.Rows[0]["v"] != 2.0 {
		t.Fatalf("saved rows = %v, want only the 2", out.Rows)
	}

	// Without a transaction there is nothing to say about one.
	msg, failed = resultText(t, mustCall(t, handleExecute, map[string]any{"db": "app.db", "sql": "INSERT INTO n VALUES (NULL)"}))
	if !failed || strings.Contains(msg, "rolled back") {
		t.Errorf("got %q", msg)
	}
}

// A timeout in the middle of a transaction ends it as well.
func TestExecuteRollsBackAfterATimeout(t *testing.T) {
	withRoot(t)
	okText(t, handleOpenDB, map[string]any{"db": "app.db"})
	execSQL(t, "CREATE TABLE n(v INTEGER)")
	_, failed := resultText(t, mustCall(t, handleExecute, map[string]any{
		"db": "app.db", "timeout_seconds": 1.0,
		"sql": "BEGIN; INSERT INTO n VALUES (1); WITH RECURSIVE c(x) AS (VALUES(1) UNION ALL SELECT x+1 FROM c) INSERT INTO n SELECT x FROM c WHERE x < 0; COMMIT;",
	}))
	if !failed {
		t.Fatal("expected a timeout")
	}
	execSQL(t, "INSERT INTO n VALUES (2)")
	if out := queryJSON(t, "SELECT v FROM n"); len(out.Rows) != 1 || out.Rows[0]["v"] != 2.0 {
		t.Fatalf("saved rows = %v, want only the 2", out.Rows)
	}
}

// A transaction may span several calls while they all succeed.
func TestTransactionAcrossCalls(t *testing.T) {
	withRoot(t)
	okText(t, handleOpenDB, map[string]any{"db": "app.db"})
	execSQL(t, "CREATE TABLE n(v INTEGER)")
	for _, sqlText := range []string{"BEGIN", "INSERT INTO n VALUES (1)", "INSERT INTO n VALUES (2)", "COMMIT"} {
		execSQL(t, sqlText)
	}
	if out := queryJSON(t, "SELECT v FROM n"); len(out.Rows) != 2 {
		t.Fatalf("saved rows = %v", out.Rows)
	}
}

func TestQueryKeepsColumnsThatShareAName(t *testing.T) {
	withRoot(t)
	okText(t, handleOpenDB, map[string]any{"db": "app.db"})
	execSQL(t, `CREATE TABLE users(id INTEGER, name TEXT);
		CREATE TABLE orders(id INTEGER, user_id INTEGER);
		INSERT INTO users VALUES (7, 'ana'); INSERT INTO orders VALUES (40, 7);`)
	out := queryJSON(t, "SELECT * FROM users JOIN orders ON orders.user_id = users.id")
	if got := strings.Join(out.Columns, ","); got != "id,name,id_2,user_id" {
		t.Errorf("columns = %s", got)
	}
	if row := out.Rows[0]; row["id"] != 7.0 || row["id_2"] != 40.0 || row["user_id"] != 7.0 {
		t.Errorf("row = %v", row)
	}
}

// Dates come back exactly as stored, so they can be used in a later WHERE.
func TestDatesComeBackAsStored(t *testing.T) {
	root := withRoot(t)
	okText(t, handleOpenDB, map[string]any{"db": "app.db"})
	execSQL(t, `CREATE TABLE e(id INTEGER, d DATE, at DATETIME, ts TIMESTAMP, r REAL, b BLOB);
		INSERT INTO e VALUES (1, '2026-01-05', '2026-01-05T10:00:00Z', 1700000000, 2, 'x');
		INSERT INTO e VALUES (2, 'soon', '2026-01-05 10:00', NULL, 2.5, NULL);`)
	want := []map[string]any{
		{"id": 1.0, "d": "2026-01-05", "at": "2026-01-05T10:00:00Z", "ts": 1700000000.0, "r": 2.0, "b": "x"},
		{"id": 2.0, "d": "soon", "at": "2026-01-05 10:00", "ts": nil, "r": 2.5, "b": nil},
	}
	check := func(sqlText string, args ...any) {
		t.Helper()
		out := queryJSON(t, sqlText, args...)
		if strings.Join(out.Columns, ",") != "id,d,at,ts,r,b" || len(out.Rows) != 2 {
			t.Fatalf("%q: got %+v", sqlText, out)
		}
		for i, row := range out.Rows {
			for col, v := range want[i] {
				if row[col] != v {
					t.Errorf("%q: row %d %s = %#v, want %#v", sqlText, i, col, row[col], v)
				}
			}
		}
	}
	check("SELECT * FROM e ORDER BY id")
	check("SELECT * FROM e ORDER BY id; -- all of them")
	check("SELECT * FROM e ORDER BY id -- all of them")
	check("WITH x AS (SELECT * FROM e) SELECT * FROM x WHERE id < ? ORDER BY id", 9)

	if out := queryJSON(t, "SELECT id FROM e WHERE d = ?", want[0]["d"]); len(out.Rows) != 1 {
		t.Errorf("the date read back finds %d rows, want 1", len(out.Rows))
	}
	// Names survive, repeated or in need of quotes.
	out := queryJSON(t, `SELECT d, d, d AS "a ""b""" FROM e WHERE id = 1`)
	if got := strings.Join(out.Columns, "|"); got != `d|d_2|a "b"` {
		t.Errorf("columns = %s", got)
	}
	// Several statements cannot be wrapped; the date is still a plain one.
	out = queryJSON(t, "SELECT 1; SELECT d FROM e WHERE id = 1")
	for _, row := range out.Rows {
		if d, ok := row["d"]; ok && d != "2026-01-05 00:00:00" {
			t.Errorf("d = %v", d)
		}
	}

	okText(t, handleExportCSV, map[string]any{"db": "app.db", "destination": "e.csv", "sql": "SELECT id, d, d, at FROM e ORDER BY id;"})
	data, err := os.ReadFile(filepath.Join(root, "e.csv"))
	if err != nil {
		t.Fatal(err)
	}
	if want := "id,d,d,at\n1,2026-01-05,2026-01-05,2026-01-05T10:00:00Z\n2,soon,soon,2026-01-05 10:00\n"; string(data) != want {
		t.Errorf("csv = %q, want %q", data, want)
	}
}

func TestSoleStatement(t *testing.T) {
	for in, want := range map[string]string{
		"SELECT 1":                      "SELECT 1",
		"SELECT 1;":                     "SELECT 1",
		"SELECT 1 ; ; /* x */ -- y\n":   "SELECT 1 ",
		"SELECT ';' AS \"a;b\", [c;d];": "SELECT ';' AS \"a;b\", [c;d]",
		"SELECT 1 -- ; no":              "SELECT 1 -- ; no",
		"SELECT 1\x00; SELECT 2":        "SELECT 1",
		"SELECT 1;\ufeff":               "SELECT 1",
	} {
		if got, ok := soleStatement(in); !ok || got != want {
			t.Errorf("soleStatement(%q) = %q, %v; want %q", in, got, ok, want)
		}
	}
	for _, in := range []string{"SELECT 1; SELECT 2", "SELECT 1;(", "SELECT 1; 'x'"} {
		if got, ok := soleStatement(in); ok {
			t.Errorf("soleStatement(%q) = %q, want refused", in, got)
		}
	}
}
