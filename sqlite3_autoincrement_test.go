// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

//go:build cgo && !libsqlite3
// +build cgo,!libsqlite3

package sqlite3

import (
	"errors"
	"math"
	"testing"
)

// Test_FullAutoincrement verifies that running out of automatic ROWIDs and
// hitting the database page limit both return ErrFull, but only the former
// returns ErrFullAutoincrement.
func Test_FullAutoincrement(t *testing.T) {
	c := openAttachAuthorizerConn(t, ":memory:")
	mustExec(t, c, "CREATE TABLE t (id INTEGER PRIMARY KEY AUTOINCREMENT, data BLOB)")
	mustExec(t, c, "INSERT INTO t(id) VALUES (?)", int64(math.MaxInt64))

	_, err := c.Exec("INSERT INTO t DEFAULT VALUES", nil)
	if !errors.Is(err, ErrFull) || !errors.Is(err, ErrFullAutoincrement) {
		t.Fatalf("expected ErrFull with ErrFullAutoincrement, got %v", err)
	}

	// An explicit ID bypasses the exhausted sequence but still needs space.
	mustExec(t, c, "PRAGMA max_page_count = 3")
	_, err = c.Exec("INSERT INTO t VALUES (1, zeroblob(1048576))", nil)
	if !errors.Is(err, ErrFull) || errors.Is(err, ErrFullAutoincrement) {
		t.Fatalf("expected a page limit error, got %v", err)
	}
}
