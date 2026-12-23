package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/kahz12/droidmcp/internal/core"
	"github.com/mark3labs/mcp-go/mcp"
)

// Per-call timeout bounds, shared by query/execute/export_csv.
const (
	defaultTimeout = 30 * time.Second
	maxTimeout     = 600 * time.Second
	defaultMaxRows = 1000
)

// dbCache memoizes one connection pool per database file and mode, so
// repeated tool calls reuse it instead of reopening the file each time. Each
// entry remembers which file it opened: SQLite keeps the open inode, so after
// the file is deleted or replaced the pool would go on reading and writing
// that inode rather than whatever file is at the path, and getDB opens a
// fresh pool instead. A server works with a handful of databases and each
// pool holds a single connection, so the cache stays small for the life of
// the process.
var (
	dbMu    sync.Mutex
	dbCache = map[string]cachedDB{}
)

type cachedDB struct {
	db   *sql.DB
	file os.FileInfo
}

// busyTimeoutMs is how long a connection waits on a lock held by another
// process before failing with "database is locked".
const busyTimeoutMs = 5000

// getDB returns a ready connection pool for the database at absPath, opening it
// on first use. When readOnly is set the pool is opened with SQLite's read-only
// URI (mode=ro), so the engine itself refuses every write on that handle — this
// is what makes the `query` tool genuinely read-only, rejecting a write even
// when it is smuggled in as a trailing statement (`SELECT 1; DELETE …`) or
// hidden behind a leading CTE (`WITH … DELETE …`), neither of which a
// leading-keyword check catches. open_db and execute use the read-write pool.
//
// The pool is capped at a single open connection: SQLite serializes writers per
// file, and one connection sidesteps "database is locked" races between
// concurrent tool calls in this process. Pools are cached per (path, mode) and
// released when the process exits, or when the file at the path changes.
func getDB(absPath string, readOnly bool) (*sql.DB, error) {
	dbMu.Lock()
	defer dbMu.Unlock()
	key := dbCacheKey(absPath, readOnly)
	if c, ok := dbCache[key]; ok {
		if current, err := os.Stat(absPath); err == nil && os.SameFile(c.file, current) {
			return c.db, nil
		}
		_ = c.db.Close()
		delete(dbCache, key)
	}
	db, err := sql.Open("sqlite", dsnFor(absPath, readOnly))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	// Ping forces the driver to actually open (and, for open_db, create) the
	// file so a bad path fails here with a clear error.
	if err := db.Ping(); err != nil {
		_ = db.Close()
		return nil, err
	}
	file, err := os.Stat(absPath)
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	dbCache[key] = cachedDB{db: db, file: file}
	return db, nil
}

// dsnFor builds the driver name for the database at absPath. It is always a
// file: URI with the path escaped: the driver cuts a plain name at its first
// '?' to read parameters, so "a?b.db" would open "a", a file securePath never
// checked. The busy timeout is a DSN parameter so every connection the pool
// opens gets it, not just the first. readOnly adds mode=ro.
func dsnFor(absPath string, readOnly bool) string {
	q := url.Values{}
	q.Set("_busy_timeout", strconv.Itoa(busyTimeoutMs))
	if readOnly {
		q.Set("mode", "ro")
	}
	return (&url.URL{Scheme: "file", Path: absPath, RawQuery: q.Encode()}).String()
}

// dbCacheKey namespaces cached pools by mode so the read-only and read-write
// pools for the same file never collide.
func dbCacheKey(absPath string, readOnly bool) string {
	if readOnly {
		return "ro\x00" + absPath
	}
	return "rw\x00" + absPath
}

// dbForQuery resolves a root-relative database path that must already exist and
// returns its connection pool. readOnly selects the mode=ro pool for the read
// tools; execute passes false for the read-write pool. Only open_db is allowed
// to create databases; the read/write tools refuse a missing file so a
// misspelled path fails instead of leaving an empty database behind. On
// failure it returns an error tool result ready to be returned to the caller.
func dbForQuery(rel string, readOnly bool) (*sql.DB, *mcp.CallToolResult) {
	abs, err := securePath(rel)
	if err != nil {
		return nil, mcp.NewToolResultError(err.Error())
	}
	info, err := os.Stat(abs)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, mcp.NewToolResultError(fmt.Sprintf("database %q does not exist; call open_db first", rel))
		}
		return nil, mcp.NewToolResultError(err.Error())
	}
	if !info.Mode().IsRegular() {
		return nil, notADatabase(rel, info)
	}
	db, err := getDB(abs, readOnly)
	if err != nil {
		return nil, mcp.NewToolResultError(err.Error())
	}
	return db, nil
}

// notADatabase is the error for a path that is not a regular file. SQLite
// would block reading a FIFO, so only regular files are opened.
func notADatabase(rel string, info os.FileInfo) *mcp.CallToolResult {
	if info.IsDir() {
		return mcp.NewToolResultError(fmt.Sprintf("%q is a directory, not a database file", rel))
	}
	return mcp.NewToolResultError(fmt.Sprintf("%q is not a regular file, so not a database file", rel))
}

// callContext derives a context bounded by the request's timeout_seconds
// parameter (clamped to (0, maxTimeout]).
func callContext(parent context.Context, req mcp.CallToolRequest) (context.Context, context.CancelFunc) {
	return context.WithTimeout(parent, core.TimeoutArg(req, defaultTimeout, maxTimeout))
}

// toolArgs reads the optional "args" array and normalizes each element for
// binding. Numbers arrive from JSON as float64; integral values are converted to
// int64 so they bind as SQLite integers rather than reals.
func toolArgs(req mcp.CallToolRequest) ([]any, error) {
	raw, ok := req.GetArguments()["args"]
	if !ok || raw == nil {
		return nil, nil
	}
	list, ok := raw.([]any)
	if !ok {
		return nil, errors.New("\"args\" must be an array of positional parameters")
	}
	out := make([]any, len(list))
	for i, v := range list {
		out[i] = normalizeArg(v)
	}
	return out, nil
}

func normalizeArg(v any) any {
	if f, ok := v.(float64); ok && f == math.Trunc(f) {
		switch {
		case f >= -0x1p63 && f < 0x1p63:
			return int64(f)
		case f == 0x1p63:
			// 9223372036854775807 cannot be represented as a float64 and decodes
			// from JSON to exactly 2^63. Keep binding it as the INTEGER the caller
			// meant (MaxInt64) instead of a REAL that never equals it.
			return int64(math.MaxInt64)
		}
	}
	return v
}

// readKeywords is the set of statement kinds the `query` tool accepts. This
// leading-keyword check is a fast, friendly rejection ("use execute for
// writes") — it is not the security boundary: query runs on a mode=ro
// connection (see getDB), so the SQLite engine rejects any write regardless of
// how the statement is shaped.
var readKeywords = map[string]bool{
	"SELECT": true, "WITH": true, "PRAGMA": true, "EXPLAIN": true, "VALUES": true,
}

// leadingKeyword returns the uppercased first token of a SQL statement, or "" if
// there is none. A statement wrapped in parentheses (e.g. "(SELECT …)") is
// treated as a SELECT.
func leadingKeyword(sqlText string) string {
	s := strings.TrimSpace(sqlText)
	if s == "" {
		return ""
	}
	if s[0] == '(' {
		return "SELECT"
	}
	i := 0
	for i < len(s) && !isSpaceByte(s[i]) && s[i] != '(' {
		i++
	}
	return strings.ToUpper(s[:i])
}

func isSpaceByte(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r' || b == '\v' || b == '\f'
}

// normalizeValue converts a scanned SQL value into a JSON-friendly form. SQLite
// TEXT/BLOB columns scan as []byte; they are returned as strings (BLOBs are
// therefore lossy for non-UTF-8 data, which is an accepted trade-off for this
// tool's text-oriented output).
func normalizeValue(v any) any {
	switch t := v.(type) {
	case []byte:
		return string(t)
	case time.Time:
		return timeText(t)
	default:
		return v
	}
}

// timeText writes a time the driver parsed in the form SQLite's own date
// functions use. Only the rows queryRows could not read as stored need it.
func timeText(t time.Time) string {
	const layout = "2006-01-02 15:04:05.999999999"
	if _, offset := t.Zone(); offset != 0 {
		return t.Format(layout + "-07:00")
	}
	return t.Format(layout)
}

// queryRows runs a read statement and returns its rows with dates as they are
// stored.
//
// The driver parses the text of a column declared DATE, DATETIME or TIMESTAMP
// into a time.Time, and the original spelling is lost: "2026-01-05" and
// "2026-01-05T00:00:00Z" come out the same, and a caller that uses the result
// in WHERE d = ? finds nothing. It has no option for this, but it goes by the
// declared type, which SQLite only reports for plain column references. So when
// the result has such a column, the statement runs again as a subquery that
// returns it as the expression +column, which leaves the value alone.
//
// A text with several statements cannot be a subquery; its dates come out as
// timeText writes them.
func queryRows(ctx context.Context, db *sql.DB, sqlText string, args []any) (*sql.Rows, error) {
	rows, err := db.QueryContext(ctx, sqlText, args...)
	if err != nil {
		return nil, err
	}
	types, err := rows.ColumnTypes()
	if err != nil {
		_ = rows.Close()
		return nil, err
	}
	wrapped, ok := storedDatesQuery(sqlText, types)
	if !ok {
		return rows, nil
	}
	// The pool has a single connection, and rows holds it.
	if err := rows.Close(); err != nil {
		return nil, err
	}
	raw, err := db.QueryContext(ctx, wrapped, args...)
	if err != nil && ctx.Err() == nil {
		return db.QueryContext(ctx, sqlText, args...)
	}
	return raw, err
}

// storedDatesQuery builds the statement queryRows runs to read dates as stored.
// ok is false when no column needs it or sqlText cannot be a subquery.
func storedDatesQuery(sqlText string, types []*sql.ColumnType) (query string, ok bool) {
	inner := make([]string, len(types))
	outer := make([]string, len(types))
	for i, t := range types {
		inner[i] = fmt.Sprintf("c%d", i)
		expr := inner[i]
		switch t.DatabaseTypeName() {
		case "DATE", "DATETIME", "TIMESTAMP":
			expr = "+" + expr
			ok = true
		}
		outer[i] = expr + " AS " + quoteIdent(t.Name())
	}
	if !ok {
		return "", false
	}
	stmt, ok := soleStatement(sqlText)
	if !ok {
		return "", false
	}
	// The line break ends a trailing "--" comment.
	return "WITH q(" + strings.Join(inner, ", ") + ") AS (" + stmt + "\n) SELECT " + strings.Join(outer, ", ") + " FROM q", true
}

// scanRows reads up to maxRows rows into maps keyed by column name; columns
// that share a name get different ones (core.UniqueNames). maxRows == 0 means
// unlimited. It reports whether more rows were available than were returned.
func scanRows(rows *sql.Rows, maxRows int) (cols []string, out []map[string]any, truncated bool, err error) {
	cols, err = rows.Columns()
	if err != nil {
		return nil, nil, false, err
	}
	cols = core.UniqueNames(cols)
	out = make([]map[string]any, 0, 16)
	vals := make([]any, len(cols))
	ptrs := make([]any, len(cols))
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	for rows.Next() {
		if maxRows > 0 && len(out) >= maxRows {
			truncated = true
			break
		}
		if err = rows.Scan(ptrs...); err != nil {
			return nil, nil, false, err
		}
		row := make(map[string]any, len(cols))
		for i, c := range cols {
			row[c] = normalizeValue(vals[i])
		}
		out = append(out, row)
	}
	if err = rows.Err(); err != nil {
		return nil, nil, false, err
	}
	return cols, out, truncated, nil
}

func handleOpenDB(_ context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	rel, err := req.RequireString("db")
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	abs, err := securePath(rel)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	// Record existence before opening so we can report whether this call created
	// the file.
	created := false
	if info, statErr := os.Stat(abs); os.IsNotExist(statErr) {
		created = true
	} else if statErr != nil {
		return mcp.NewToolResultError(statErr.Error()), nil
	} else if !info.Mode().IsRegular() {
		return notADatabase(rel, info), nil
	}

	// SQLite cannot create the file in a missing directory; make the parent path
	// (which securePath already confined to root) before opening.
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}

	db, err := getDB(abs, false)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}

	var version string
	if err := db.QueryRow("SELECT sqlite_version()").Scan(&version); err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}

	return core.JSONResult(map[string]any{
		"path":           rel,
		"created":        created,
		"sqlite_version": version,
	})
}

func handleQuery(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	rel, err := req.RequireString("db")
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	sqlText, err := req.RequireString("sql")
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	if kw := leadingKeyword(sqlText); !readKeywords[kw] {
		return mcp.NewToolResultError(fmt.Sprintf("query only runs read statements (SELECT/WITH/PRAGMA/EXPLAIN/VALUES); got %q — use execute for writes", kw)), nil
	}
	if err := rejectFileAccessSQL(sqlText); err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	args, err := toolArgs(req)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	maxRows := req.GetInt("max_rows", defaultMaxRows)
	if maxRows < 0 {
		return mcp.NewToolResultError("max_rows must be >= 0"), nil
	}

	// Read-only pool: mode=ro makes the engine reject any write reachable from
	// this statement, so the read-only contract holds even for stacked or
	// CTE-hidden writes the leadingKeyword check above cannot see.
	db, errRes := dbForQuery(rel, true)
	if errRes != nil {
		return errRes, nil
	}

	cctx, cancel := callContext(ctx, req)
	defer cancel()

	rows, err := queryRows(cctx, db, sqlText, args)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	defer rows.Close()

	cols, data, truncated, err := scanRows(rows, maxRows)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}

	return core.JSONResult(map[string]any{
		"columns":   cols,
		"rows":      data,
		"count":     len(data),
		"truncated": truncated,
	})
}

func handleExecute(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	rel, err := req.RequireString("db")
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	sqlText, err := req.RequireString("sql")
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	if err := rejectFileAccessSQL(sqlText); err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	args, err := toolArgs(req)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}

	db, errRes := dbForQuery(rel, false)
	if errRes != nil {
		return errRes, nil
	}

	cctx, cancel := callContext(ctx, req)
	defer cancel()

	// One connection for the statement and the rollback after it.
	conn, err := db.Conn(cctx)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	defer func() { _ = conn.Close() }()

	res, err := conn.ExecContext(cctx, sqlText, args...)
	if err != nil {
		msg := err.Error()
		if rollbackOpen(conn) {
			msg += "; the open transaction was rolled back, so nothing since its BEGIN was saved"
		}
		return mcp.NewToolResultError(msg), nil
	}

	out := map[string]any{}
	if affected, aerr := res.RowsAffected(); aerr == nil {
		out["rows_affected"] = affected
	}
	if lastID, ierr := res.LastInsertId(); ierr == nil {
		out["last_insert_id"] = lastID
	}
	return core.JSONResult(out)
}

// rollbackTimeout bounds rollbackOpen, which runs after the call's own timeout
// may have passed.
const rollbackTimeout = 10 * time.Second

// rollbackOpen ends the transaction a failed script left open, and reports
// whether there was one. A script that stops between BEGIN and COMMIT leaves it
// on the pool's only connection: later calls would write inside it and report
// success, their changes would be lost when the server stops, and other
// processes could not write to the database meanwhile.
func rollbackOpen(conn *sql.Conn) bool {
	ctx, cancel := context.WithTimeout(context.Background(), rollbackTimeout)
	defer cancel()
	// Outside a transaction SQLite answers ROLLBACK with an error.
	_, err := conn.ExecContext(ctx, "ROLLBACK")
	return err == nil
}

// tableRow is one entry returned by list_tables.
type tableRow struct {
	Name string `json:"name"`
	Type string `json:"type"` // "table" or "view"
}

func handleListTables(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	rel, err := req.RequireString("db")
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	db, errRes := dbForQuery(rel, true)
	if errRes != nil {
		return errRes, nil
	}

	cctx, cancel := callContext(ctx, req)
	defer cancel()

	rows, err := db.QueryContext(cctx,
		`SELECT name, type FROM sqlite_master
		 WHERE type IN ('table','view') AND name NOT LIKE 'sqlite\_%' ESCAPE '\'
		 ORDER BY name`)
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	defer rows.Close()

	out := make([]tableRow, 0, 16)
	for rows.Next() {
		var tr tableRow
		if err := rows.Scan(&tr.Name, &tr.Type); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		out = append(out, tr)
	}
	if err := rows.Err(); err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	return core.JSONResult(out)
}

// columnInfo is one column entry returned by describe_table (PRAGMA table_info).
type columnInfo struct {
	CID     int    `json:"cid"`
	Name    string `json:"name"`
	Type    string `json:"type"`
	NotNull bool   `json:"notnull"`
	Default any    `json:"default"`
	PK      int    `json:"pk"`
}

func handleDescribeTable(ctx context.Context, req mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	rel, err := req.RequireString("db")
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	table, err := req.RequireString("table")
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	db, errRes := dbForQuery(rel, true)
	if errRes != nil {
		return errRes, nil
	}

	cctx, cancel := callContext(ctx, req)
	defer cancel()

	// PRAGMA does not accept bound parameters, so confirm the table exists with a
	// parameterized lookup first, then interpolate a properly quoted identifier.
	var exists string
	err = db.QueryRowContext(cctx,
		`SELECT name FROM sqlite_master WHERE type IN ('table','view') AND name = ? LIMIT 1`,
		table).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return mcp.NewToolResultError(fmt.Sprintf("no such table or view: %q", table)), nil
	}
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}

	rows, err := db.QueryContext(cctx, "PRAGMA table_info("+quoteIdent(exists)+")")
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	defer rows.Close()

	cols := make([]columnInfo, 0, 8)
	for rows.Next() {
		var (
			ci      columnInfo
			notnull int
			dflt    sql.NullString
		)
		if err := rows.Scan(&ci.CID, &ci.Name, &ci.Type, &notnull, &dflt, &ci.PK); err != nil {
			return mcp.NewToolResultError(err.Error()), nil
		}
		ci.NotNull = notnull != 0
		if dflt.Valid {
			ci.Default = dflt.String
		}
		cols = append(cols, ci)
	}
	if err := rows.Err(); err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}

	return core.JSONResult(map[string]any{
		"table":   exists,
		"columns": cols,
	})
}

// quoteIdent wraps a SQL identifier in double quotes, escaping any embedded
// quote by doubling it.
func quoteIdent(s string) string {
	return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
}
