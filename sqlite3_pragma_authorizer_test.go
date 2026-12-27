// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

//go:build cgo

package sqlite3

import (
	"errors"
	"path/filepath"
	"testing"
)

// Test_PragmaAuthorizer_Connections verifies that a reader and writer on
// the same database can grant different access to the same PRAGMAs.
func Test_PragmaAuthorizer_Connections(t *testing.T) {
	path := filepath.Join(t.TempDir(), "main.db")
	writer := openAttachAuthorizerConn(t, path)
	mustExec(t, writer, "CREATE TABLE foo (id INTEGER)")
	reader := openAttachAuthorizerConn(t, "file:"+path+"?mode=ro&_query_only=1")
	mustExec(t, reader, "PRAGMA busy_timeout=100")

	mustRegisterPragmaAuthorizer(t, writer, PragmaPolicy{
		ReadOnly:   []string{"query_only"},
		FullAccess: []string{"busy_timeout"},
	})
	mustRegisterPragmaAuthorizer(t, reader, PragmaPolicy{
		ReadOnly:   []string{"busy_timeout", "query_only"},
		FullAccess: []string{"table_info"},
	})

	// busy_timeout is connection-local. SQLite would accept a change on
	// the read-only connection without the policy.
	mustBeDenied(t, reader, "PRAGMA busy_timeout=200")
	mustExec(t, writer, "PRAGMA busy_timeout(300)")
	if got := queryRow(t, reader, "PRAGMA busy_timeout")[0]; got != int64(100) {
		t.Fatalf("reader busy_timeout = %v, want 100", got)
	}
	if got := queryRow(t, writer, "PRAGMA busy_timeout")[0]; got != int64(300) {
		t.Fatalf("writer busy_timeout = %v, want 300", got)
	}

	mustBeDenied(t, writer, "PRAGMA table_info(foo)")
	if got := queryRow(t, reader, "PRAGMA main.table_info('foo')")[1]; got != "id" {
		t.Fatalf("column = %v, want id", got)
	}
	for _, c := range []*SQLiteConn{reader, writer} {
		mustBeDenied(t, c, "PRAGMA query_only=OFF")
		mustBeDenied(t, c, "PRAGMA user_version")
	}
}

// Test_PragmaAuthorizer_ReadOnly verifies that a setting can be read but
// no argument, including an empty string, can be supplied to it.
func Test_PragmaAuthorizer_ReadOnly(t *testing.T) {
	c := openAttachAuthorizerConn(t, ":memory:")
	mustExec(t, c, "PRAGMA foreign_keys=ON")
	mustRegisterPragmaAuthorizer(t, c, PragmaPolicy{
		ReadOnly: []string{"FoReIgN_KeYs"},
	})
	for _, sql := range []string{
		"PRAGMA foreign_keys=OFF",
		"PRAGMA FOREIGN_KEYS(0)",
		`PRAGMA main."foreign_keys" = 'false'`,
		"PRAGMA temp.foreign_keys('')",
		"PRAGMA foreign_keys = ''",
		"EXPLAIN PRAGMA foreign_keys=0",
		"SELECT 1; PRAGMA foreign_keys=0",
	} {
		mustBeDenied(t, c, sql)
	}
	if got := queryRow(t, c, `PRAGMA main."FOREIGN_KEYS"`)[0]; got != int64(1) {
		t.Fatalf("foreign_keys = %v, want 1", got)
	}
}

// Test_PragmaAuthorizer_DefaultDeny verifies that unlisted PRAGMAs are
// denied in all forms, including unknown names and table-valued PRAGMAs.
func Test_PragmaAuthorizer_DefaultDeny(t *testing.T) {
	c := openAttachAuthorizerConn(t, ":memory:")
	mustRegisterPragmaAuthorizer(t, c, PragmaPolicy{
		ReadOnly:   []string{"query_only"},
		FullAccess: []string{"cache_spill"},
	})
	for _, sql := range []string{
		"PRAGMA cache_size",
		"PRAGMA main.CACHE_SIZE=8",
		"PRAGMA cache_size(16)",
		"PRAGMA cache_spill_extra",
		"PRAGMA user_version=1",
		"PRAGMA user_version",
		"SELECT * FROM pragma_user_version",
	} {
		mustBeDenied(t, c, sql)
	}
	mustExec(t, c, "PRAGMA cache_spill=ON")
	mustRegisterPragmaAuthorizer(t, c, PragmaPolicy{})
	mustBeDenied(t, c, "PRAGMA cache_spill")
	mustBeDenied(t, c, "PRAGMA cache_spill=OFF")
	mustExec(t, c, "CREATE TABLE foo (id INTEGER)")
	mustExec(t, c, "INSERT INTO foo VALUES (1)")
	mustExec(t, c, "SELECT * FROM foo")
}

// Test_PragmaAuthorizer_Attach verifies that the new authorizer denies
// file attachments and VACUUM INTO while allowing a plain VACUUM.
func Test_PragmaAuthorizer_Attach(t *testing.T) {
	c := openAttachAuthorizerConn(t, ":memory:")
	mustRegisterPragmaAuthorizer(t, c, PragmaPolicy{})
	mustBeDenied(t, c, "ATTACH DATABASE ':memory:' AS other")
	mustBeDenied(t, c, "ATTACH DATABASE ? AS other", "")
	path := filepath.Join(t.TempDir(), "copy.db")
	mustBeDenied(t, c, "VACUUM INTO '"+path+"'")
	mustNotExist(t, path)
	mustExec(t, c, "VACUUM")
}

// Test_PragmaAuthorizer_InvalidPolicy verifies that conflicting sets and
// invalid names are rejected without replacing the active policy.
func Test_PragmaAuthorizer_InvalidPolicy(t *testing.T) {
	c := openAttachAuthorizerConn(t, ":memory:")
	mustRegisterPragmaAuthorizer(t, c, PragmaPolicy{ReadOnly: []string{"busy_timeout"}})
	for _, policy := range []PragmaPolicy{
		{ReadOnly: []string{"CACHE_SIZE"}, FullAccess: []string{"cache_size"}},
		{ReadOnly: []string{""}},
		{FullAccess: []string{"busy_timeout\x00extra"}},
	} {
		if err := c.RegisterPragmaAuthorizer(policy); err == nil {
			t.Fatalf("accepted invalid policy %+v", policy)
		}
		mustExec(t, c, "PRAGMA busy_timeout")
		mustBeDenied(t, c, "PRAGMA busy_timeout=0")
	}
}

// Test_PragmaAuthorizer_Replace verifies that policy changes require a new
// registration and that all three authorizer APIs replace one another.
func Test_PragmaAuthorizer_Replace(t *testing.T) {
	c := openAttachAuthorizerConn(t, ":memory:")
	policy := PragmaPolicy{FullAccess: []string{"busy_timeout"}}
	mustRegisterPragmaAuthorizer(t, c, policy)
	policy.FullAccess[0] = "cache_size"
	mustExec(t, c, "PRAGMA busy_timeout=20")
	mustBeDenied(t, c, "PRAGMA cache_size")
	mustRegisterPragmaAuthorizer(t, c, policy)
	mustBeDenied(t, c, "PRAGMA busy_timeout=20")
	mustExec(t, c, "PRAGMA cache_size=10")

	c.RegisterAuthorizer(func(int, string, string, string) int { return SQLITE_OK })
	mustExec(t, c, "PRAGMA busy_timeout=20")
	handle := c.authorizerHandle
	mustRegisterPragmaAuthorizer(t, c, PragmaPolicy{})
	if _, ok := handleVals.Load(handle); ok {
		t.Fatal("previous Go authorizer is still registered")
	}
	mustBeDenied(t, c, "PRAGMA busy_timeout")
	mustRegisterAttachAuthorizer(t, c)
	mustExec(t, c, "PRAGMA busy_timeout=20")
	mustBeDenied(t, c, "PRAGMA query_only=1")
}

// Test_PragmaAuthorizer_Prepared verifies that a stricter policy also
// governs statements prepared before the policy was installed.
func Test_PragmaAuthorizer_Prepared(t *testing.T) {
	c := openAttachAuthorizerConn(t, ":memory:")
	mustRegisterPragmaAuthorizer(t, c, PragmaPolicy{FullAccess: []string{"user_version"}})
	stmt, err := c.Prepare("PRAGMA user_version=42")
	if err != nil {
		t.Fatal(err)
	}
	defer stmt.Close()
	mustRegisterPragmaAuthorizer(t, c, PragmaPolicy{ReadOnly: []string{"user_version"}})
	if _, err := stmt.Exec(nil); !errors.Is(err, ErrAuth) {
		t.Fatalf("prepared PRAGMA error = %v, want ErrAuth", err)
	}
	if got := queryRow(t, c, "PRAGMA user_version")[0]; got != int64(0) {
		t.Fatalf("user_version = %v, want 0", got)
	}
}

// Test_PragmaAuthorizer_Closed verifies that registration fails once the
// connection has closed.
func Test_PragmaAuthorizer_Closed(t *testing.T) {
	c := openAttachAuthorizerConn(t, ":memory:")
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if err := c.RegisterPragmaAuthorizer(PragmaPolicy{}); !errors.Is(err, errConnClosed) {
		t.Fatalf("registration on closed connection = %v, want errConnClosed", err)
	}
}

func mustRegisterPragmaAuthorizer(t *testing.T, c *SQLiteConn, policy PragmaPolicy) {
	t.Helper()
	if err := c.RegisterPragmaAuthorizer(policy); err != nil {
		t.Fatalf("register PRAGMA authorizer: %v", err)
	}
}
