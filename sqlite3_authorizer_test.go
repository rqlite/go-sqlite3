// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

//go:build cgo

package sqlite3

import (
	"context"
	"database/sql/driver"
	"errors"
	"path/filepath"
	"testing"
)

func setCheck(t *testing.T, c *SQLiteConn, check AuthorizerCheck, enforce bool) {
	t.Helper()
	if err := c.SetAuthorizerCheck(check, enforce); err != nil {
		t.Fatal(err)
	}
}

func pragmaRow(t *testing.T, c *SQLiteConn, query string) []driver.Value {
	t.Helper()
	rows, err := c.Query(query, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	values := make([]driver.Value, len(rows.Columns()))
	if err := rows.Next(values); err != nil {
		t.Fatal(err)
	}
	return values
}

func checkPragmaValue(t *testing.T, c *SQLiteConn, query string, want driver.Value) {
	t.Helper()
	if got := pragmaRow(t, c, query)[0]; got != want {
		t.Fatalf("%s = %v, want %v", query, got, want)
	}
}

func TestAuthorizerChecks_PragmaChanges(t *testing.T) {
	const attach = "ATTACH ':memory:' AS other"
	c := openAttachAuthorizerConn(t, ":memory:")
	mustRegisterAttachAuthorizer(t, c)
	other := openAttachAuthorizerConn(t, ":memory:")
	mustRegisterAttachAuthorizer(t, other)
	mustExec(t, c, "PRAGMA synchronous=FULL")
	setCheck(t, c, AuthorizerCheckPragmaSynchronous, true)

	mustBeDenied(t, c, "PRAGMA synchronous=OFF")
	mustBeDenied(t, c, "PRAGMA main.SyNcHrOnOuS(NORMAL)")
	mustBeDenied(t, c, "PRAGMA temp.synchronous=OFF")
	mustBeDenied(t, c, attach)
	mustExec(t, c, "PRAGMA cache_size=100")
	checkPragmaValue(t, c, "PRAGMA main.synchronous", int64(2)) // FULL

	mustExec(t, other, "PRAGMA synchronous=OFF")
	checkPragmaValue(t, other, "PRAGMA synchronous", int64(0))

	setCheck(t, c, AuthorizerCheckPragmaSynchronous, false)
	mustExec(t, c, "PRAGMA synchronous=OFF")
	checkPragmaValue(t, c, "PRAGMA synchronous", int64(0))
	mustBeDenied(t, c, attach)

	if err := c.RegisterAuthorizerChecks(AuthorizerCheckAttach, AuthorizerCheckPragmaSynchronous); err != nil {
		t.Fatal(err)
	}
	setCheck(t, c, AuthorizerCheckAttach, false)
	mustExec(t, c, attach)
	mustBeDenied(t, c, "PRAGMA synchronous=NORMAL")
}

func TestAuthorizerChecks_WALPragmas(t *testing.T) {
	path := filepath.Join(t.TempDir(), "main.db")
	c := openAttachAuthorizerConn(t, path)
	mustExec(t, c, "PRAGMA journal_mode=WAL")
	mustExec(t, c, "PRAGMA wal_autocheckpoint=0")
	mustExec(t, c, "CREATE TABLE t (id INTEGER)")

	if err := c.RegisterAuthorizerChecks(AuthorizerCheckPragmaJournalMode,
		AuthorizerCheckPragmaWALAutoCheckpoint, AuthorizerCheckPragmaWALCheckpoint); err != nil {
		t.Fatal(err)
	}
	mustBeDenied(t, c, "PRAGMA main.Journal_Mode(DELETE)")
	mustBeDenied(t, c, "PRAGMA WAL_AutoCheckpoint=10")
	checkPragmaValue(t, c, "PRAGMA journal_mode", "wal")
	checkPragmaValue(t, c, "PRAGMA wal_autocheckpoint", int64(0))

	const truncate = "PRAGMA main.WAL_Checkpoint(TRUNCATE)"
	for _, query := range []string{
		"PRAGMA wal_checkpoint",
		"PRAGMA wal_checkpoint=PASSIVE",
		"PRAGMA wal_checkpoint(FULL)",
		"PRAGMA wal_checkpoint(RESTART)",
		truncate,
		"PRAGMA wal_checkpoint(unknown_mode)", // SQLite defaults to PASSIVE.
	} {
		mustBeDenied(t, c, query)
	}
	const noop = "PRAGMA main.wal_checkpoint(nOoP)"
	if _, version, _ := Version(); version >= 3051000 {
		counts := pragmaRow(t, c, noop)
		if counts[0] != int64(0) || counts[1].(int64) <= 0 || counts[2] != int64(0) {
			t.Fatalf("NOOP returned %v, want pending WAL frames and zero frames checkpointed", counts)
		}
	} else {
		mustBeDenied(t, c, noop)
	}

	setCheck(t, c, AuthorizerCheckPragmaWALAutoCheckpoint, false)
	mustExec(t, c, "PRAGMA wal_autocheckpoint=10")
	checkPragmaValue(t, c, "PRAGMA wal_autocheckpoint", int64(10))
	mustBeDenied(t, c, truncate)
	setCheck(t, c, AuthorizerCheckPragmaWALCheckpoint, false)
	mustExec(t, c, truncate)
	if size := walSize(t, path); size != 0 {
		t.Fatalf("WAL size after TRUNCATE = %d, want 0", size)
	}
	mustBeDenied(t, c, "PRAGMA journal_mode=DELETE")
	setCheck(t, c, AuthorizerCheckPragmaJournalMode, false)
	mustExec(t, c, "PRAGMA journal_mode=DELETE")
	checkPragmaValue(t, c, "PRAGMA main.journal_mode", "delete")
}

func TestAuthorizerChecks_ExistingStatements(t *testing.T) {
	c := openAttachAuthorizerConn(t, ":memory:?_stmt_cache_size=8")
	if err := c.RegisterAuthorizerChecks(); err != nil {
		t.Fatal(err)
	}
	const cached = "PRAGMA synchronous=FULL"
	// A cancellable context routes ExecContext through the statement cache.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	execCached := func() error {
		_, err := c.ExecContext(ctx, cached, nil)
		return err
	}
	if err := execCached(); err != nil {
		t.Fatal(err)
	}
	if len(c.stmtCache) != 1 || c.stmtCache[0].cacheKey != cached {
		t.Fatal("PRAGMA did not enter the statement cache")
	}
	stmt, err := c.Prepare("PRAGMA synchronous=NORMAL")
	if err != nil {
		t.Fatal(err)
	}
	defer stmt.Close()

	setCheck(t, c, AuthorizerCheckPragmaSynchronous, true)
	if err := execCached(); !errors.Is(err, ErrAuth) {
		t.Fatalf("cached PRAGMA error = %v, want ErrAuth", err)
	}
	if _, err := stmt.Exec(nil); !errors.Is(err, ErrAuth) {
		t.Fatalf("prepared PRAGMA error = %v, want ErrAuth", err)
	}
	setCheck(t, c, AuthorizerCheckPragmaSynchronous, false)
	if _, err := stmt.Exec(nil); err != nil {
		t.Fatal(err)
	}
	if err := execCached(); err != nil {
		t.Fatal(err)
	}
}

func TestAuthorizerChecks_Registration(t *testing.T) {
	c := openAttachAuthorizerConn(t, ":memory:")
	if err := c.SetAuthorizerCheck(AuthorizerCheckAttach, true); err == nil {
		t.Fatal("enabled a check before registration")
	}
	mustRegisterAttachAuthorizer(t, c)
	if err := c.RegisterAuthorizerChecks(AuthorizerCheckPragmaSynchronous, -1); err == nil {
		t.Fatal("registered an unknown check")
	}
	if err := c.SetAuthorizerCheck(1000, true); err == nil {
		t.Fatal("enabled an unknown check")
	}
	mustBeDenied(t, c, "ATTACH ':memory:' AS other")
	mustExec(t, c, "PRAGMA synchronous=NORMAL")

	c.RegisterAuthorizer(func(int, string, string, string) int { return SQLITE_DENY })
	if err := c.SetAuthorizerCheck(AuthorizerCheckAttach, false); err == nil {
		t.Fatal("changed a check after the Go authorizer replaced it")
	}
	mustBeDenied(t, c, "SELECT 1")
	c.RegisterAuthorizer(nil)
	if err := c.SetAuthorizerCheck(AuthorizerCheckAttach, true); err == nil {
		t.Fatal("enabled a check after clearing the authorizer")
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if err := c.RegisterAuthorizerChecks(); !errors.Is(err, errConnClosed) {
		t.Fatalf("registration after close returned %v, want errConnClosed", err)
	}
	if err := c.SetAuthorizerCheck(AuthorizerCheckAttach, false); !errors.Is(err, errConnClosed) {
		t.Fatalf("toggle after close returned %v, want errConnClosed", err)
	}
}
