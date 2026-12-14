// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

//go:build cgo && !libsqlite3
// +build cgo,!libsqlite3

package sqlite3

import (
	"bytes"
	"errors"
	"math"
	"testing"
)

// Keep the largest possible ROWID in use so SQLite picks random candidates.
func createMaxRowidTable(t *testing.T, c *SQLiteConn) {
	t.Helper()
	mustExec(t, c, `CREATE TABLE dst (id INTEGER PRIMARY KEY, v)`)
	mustExec(t, c, `INSERT INTO dst VALUES (?, 0)`, int64(math.MaxInt64))
}

// Test_SeededRandom_Rowid checks the sequence across connections, statements
// and a trigger. Only one connection consumes SQL random values before the
// inserts, and the inserts must leave the other connection's SQL stream intact.
func Test_SeededRandom_Rowid(t *testing.T) {
	a, b := openSeededRandomConn(t), openSeededRandomConn(t)
	for _, c := range []*SQLiteConn{a, b} {
		createMaxRowidTable(t, c)
		mustExec(t, c, `CREATE TABLE src (v)`)
		mustExec(t, c, `CREATE TRIGGER ai AFTER INSERT ON src BEGIN
			INSERT INTO dst VALUES (NULL, new.v);
		END`)
		mustSeedRandom(t, c, testSeed(0))
	}
	queryRow(t, a, `SELECT random(), randomblob(65)`)

	// ChaCha20 with a zero key, counter 0 and nonce words (0, 0, 1).
	// SQLite keeps the low 62 bits of each little-endian word and adds 1.
	want := []int64{2071352313939123463, 3547250823292946333, 1819363790666573357}
	for _, c := range []*SQLiteConn{a, b} {
		mustExec(t, c, `INSERT INTO dst(v) VALUES (1), (2)`)
		mustExec(t, c, `INSERT INTO src VALUES (3)`)
		rows := queryRows(t, c, `SELECT id FROM dst WHERE v>0 ORDER BY v`)
		if len(rows) != len(want) {
			t.Fatalf("expected %d rows, got %d", len(want), len(rows))
		}
		for i, row := range rows {
			if row[0] != want[i] {
				t.Fatalf("row %d: expected %d, got %v", i, want[i], row[0])
			}
		}
	}
	if got := queryBlob(t, b, `SELECT randomblob(64)`); !bytes.Equal(got, mustDecodeHex(t, chachaZeroKeyBlock0)) {
		t.Fatalf("ROWID allocation advanced the SQL stream: %x", got)
	}
}

// Test_SeededRandom_RowidCollision restarts the stream before each insert.
// Each previous candidate is taken, so SQLite must try one more each time.
func Test_SeededRandom_RowidCollision(t *testing.T) {
	c := openSeededRandomConn(t)
	createMaxRowidTable(t, c)
	seed := testSeed(0x42)
	for i := 0; i < 100; i++ {
		mustSeedRandom(t, c, seed)
		mustExec(t, c, `INSERT INTO dst DEFAULT VALUES`)
	}
	mustSeedRandom(t, c, seed)
	if _, err := c.Exec(`INSERT INTO dst DEFAULT VALUES`, nil); !errors.Is(err, ErrFull) {
		t.Fatalf("after 100 collisions: expected ErrFull, got %v", err)
	}

	// A different seed starts a different sequence.
	mustSeedRandom(t, c, testSeed(0))
	mustExec(t, c, `INSERT INTO dst DEFAULT VALUES`)
}

// Test_SeededRandom_RowidNormal checks that ordinary allocation and an
// exhausted AUTOINCREMENT table consume no random ROWID candidates.
func Test_SeededRandom_RowidNormal(t *testing.T) {
	c := openSeededRandomConn(t)
	createMaxRowidTable(t, c)
	mustSeedRandom(t, c, testSeed(0x42))
	mustExec(t, c, `CREATE TABLE t (v)`)
	mustExec(t, c, `INSERT INTO t VALUES (1), (2)`)
	if got := queryRow(t, c, `SELECT rowid FROM t WHERE v=2`)[0]; got != int64(2) {
		t.Fatalf("expected rowid 2, got %v", got)
	}
	mustExec(t, c, `CREATE TABLE seq (id INTEGER PRIMARY KEY AUTOINCREMENT)`)
	mustExec(t, c, `INSERT INTO seq VALUES (?)`, int64(math.MaxInt64))
	if _, err := c.Exec(`INSERT INTO seq DEFAULT VALUES`, nil); !errors.Is(err, ErrFull) {
		t.Fatalf("AUTOINCREMENT: expected ErrFull, got %v", err)
	}
	const first int64 = 727758140049197081
	if got := queryRow(t, c, `INSERT INTO dst DEFAULT VALUES RETURNING id`)[0]; got != first {
		t.Fatalf("expected first candidate %d, got %v", first, got)
	}
}

// Test_SeededRandom_RowidUnseeded checks SQLite's fallback before registration,
// before seeding and after removing the seed.
func Test_SeededRandom_RowidUnseeded(t *testing.T) {
	c := openAttachAuthorizerConn(t, ":memory:")
	createMaxRowidTable(t, c)
	insert := func() int64 {
		t.Helper()
		mustExec(t, c, `DELETE FROM dst WHERE v IS NULL`)
		return queryRow(t, c, `INSERT INTO dst DEFAULT VALUES RETURNING id`)[0].(int64)
	}
	before := insert()
	if err := c.RegisterSeededRandom(); err != nil {
		t.Fatal(err)
	}
	registered := insert()
	mustSeedRandom(t, c, testSeed(0))
	seeded := insert()
	// Restart the stream so an ineffective UnseedRandom would repeat seeded.
	mustSeedRandom(t, c, testSeed(0))
	if err := c.UnseedRandom(); err != nil {
		t.Fatal(err)
	}
	after := insert()
	if before == registered || registered == seeded || after == seeded {
		t.Fatalf("unexpected repeated ROWID: %d, %d, %d, %d", before, registered, seeded, after)
	}
}
