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

// seededRowidZeroKey holds the first ROWIDs SQLite picks under an all-zero
// seed: ChaCha20 with a zero key, counter 0 and nonce words (0, 0, 1).
// SQLite keeps the low 62 bits of each little-endian word and adds 1.
var seededRowidZeroKey = []int64{2071352313939123463, 3547250823292946333, 1819363790666573357}

// Test_SeededRandom_Rowid shows what seeding does for ROWIDs. The table
// already holds the largest possible ROWID, so SQLite has to pick the ROWID
// of the next row at random. Do the same thing twice with the same seed, and
// SQLite picks the same ROWID both times.
func Test_SeededRandom_Rowid(t *testing.T) {
	insert := func() int64 {
		t.Helper()
		c := openSeededRandomConn(t)
		mustExec(t, c, `CREATE TABLE t (id INTEGER PRIMARY KEY, name TEXT)`)
		mustExec(t, c, `INSERT INTO t VALUES (?, 'max')`, int64(math.MaxInt64))
		mustSeedRandom(t, c, testSeed(0x42))
		mustExec(t, c, `INSERT INTO t (name) VALUES ('picked')`)
		return queryRow(t, c, `SELECT id FROM t WHERE name='picked'`)[0].(int64)
	}
	first, second := insert(), insert()
	if first != second {
		t.Fatalf("same seed picked different ROWIDs: %d and %d", first, second)
	}
}

// Test_SeededRandom_RowidSequence checks the ROWIDs against known values,
// through the rows of one statement and on into the next statement.
func Test_SeededRandom_RowidSequence(t *testing.T) {
	c := openSeededRandomConn(t)
	createMaxRowidTable(t, c)
	mustSeedRandom(t, c, testSeed(0))
	mustExec(t, c, `INSERT INTO dst(v) VALUES (1), (2)`)
	mustExec(t, c, `INSERT INTO dst(v) VALUES (3)`)
	checkSeededRowids(t, c, seededRowidZeroKey)
}

// Test_SeededRandom_RowidIndependent checks that ROWIDs and the SQL functions
// draw from separate streams, so that using one does not change the other.
func Test_SeededRandom_RowidIndependent(t *testing.T) {
	c := openSeededRandomConn(t)
	createMaxRowidTable(t, c)
	mustSeedRandom(t, c, testSeed(0))

	// Picking a ROWID leaves randomblob() at the start of its stream.
	mustExec(t, c, `INSERT INTO dst(v) VALUES (1)`)
	if got := queryBlob(t, c, `SELECT randomblob(64)`); !bytes.Equal(got, mustDecodeHex(t, chachaZeroKeyBlock0)) {
		t.Fatalf("ROWID allocation advanced the SQL stream: %x", got)
	}

	// Calling random() and randomblob() does not move the ROWIDs on.
	queryRow(t, c, `SELECT random(), randomblob(65)`)
	mustExec(t, c, `INSERT INTO dst(v) VALUES (2)`)
	checkSeededRowids(t, c, seededRowidZeroKey[:2])
}

// Test_SeededRandom_RowidTrigger checks that an insert made by a trigger
// takes the next ROWID in the sequence.
func Test_SeededRandom_RowidTrigger(t *testing.T) {
	c := openSeededRandomConn(t)
	createMaxRowidTable(t, c)
	mustExec(t, c, `CREATE TABLE src (v)`)
	mustExec(t, c, `CREATE TRIGGER ai AFTER INSERT ON src BEGIN
		INSERT INTO dst VALUES (NULL, new.v);
	END`)
	mustSeedRandom(t, c, testSeed(0))
	mustExec(t, c, `INSERT INTO dst(v) VALUES (1)`)
	mustExec(t, c, `INSERT INTO src VALUES (2)`)
	checkSeededRowids(t, c, seededRowidZeroKey[:2])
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

// createMaxRowidTable creates the table dst and keeps the largest possible
// ROWID in use in it, so that SQLite picks random candidates.
func createMaxRowidTable(t *testing.T, c *SQLiteConn) {
	t.Helper()
	mustExec(t, c, `CREATE TABLE dst (id INTEGER PRIMARY KEY, v)`)
	mustExec(t, c, `INSERT INTO dst VALUES (?, 0)`, int64(math.MaxInt64))
}

// checkSeededRowids checks the ROWIDs of the rows added to dst, taking the
// rows in the order of their v values.
func checkSeededRowids(t *testing.T, c *SQLiteConn, want []int64) {
	t.Helper()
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
