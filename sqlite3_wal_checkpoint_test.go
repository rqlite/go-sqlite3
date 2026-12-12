// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

//go:build cgo

package sqlite3

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func openCheckpointConn(t *testing.T, path string) *sql.Conn {
	t.Helper()
	db, err := sql.Open("sqlite3", path+"?_busy_timeout=10")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	conn, err := db.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	mustExecCheckpointSQL(t, conn, "PRAGMA wal_autocheckpoint=0")
	return conn
}

func mustExecCheckpointSQL(t *testing.T, conn *sql.Conn, query string, args ...any) {
	t.Helper()
	if _, err := conn.ExecContext(context.Background(), query, args...); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
}

func checkpoint(conn *sql.Conn, schema string, mode CheckpointMode) (busy bool, logFrames, checkpointedFrames int, err error) {
	err = conn.Raw(func(raw any) error {
		var checkpointErr error
		busy, logFrames, checkpointedFrames, checkpointErr = raw.(*SQLiteConn).WALCheckpoint(schema, mode)
		return checkpointErr
	})
	return
}

func walSize(t *testing.T, path string) int64 {
	t.Helper()
	info, err := os.Stat(path + "-wal")
	if err != nil {
		t.Fatal(err)
	}
	return info.Size()
}

// TestWALCheckpoint checks RESTART and TRUNCATE checkpoints of the main and an
// attached schema, on a connection whose authorizer denies all SQL. An empty
// schema name must select "main" only, and leave the attached database's WAL
// alone.
func TestWALCheckpoint(t *testing.T) {
	dir := t.TempDir()
	main, attached := filepath.Join(dir, "main.db"), filepath.Join(dir, "attached.db")
	writer := openCheckpointConn(t, main)
	mustExecCheckpointSQL(t, writer, "PRAGMA main.journal_mode=WAL")
	mustExecCheckpointSQL(t, writer, "CREATE TABLE t (id INTEGER)")
	mustExecCheckpointSQL(t, writer, "INSERT INTO t VALUES (1)")
	mustExecCheckpointSQL(t, writer, "ATTACH DATABASE ? AS other", attached)
	mustExecCheckpointSQL(t, writer, "PRAGMA other.journal_mode=WAL")
	mustExecCheckpointSQL(t, writer, "CREATE TABLE other.t (id INTEGER)")

	// The native checkpoint must still work when the writer denies SQL.
	if err := writer.Raw(func(raw any) error {
		raw.(*SQLiteConn).RegisterAuthorizer(func(int, string, string, string) int { return SQLITE_DENY })
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	busy, log, done, err := checkpoint(writer, "main", CheckpointRestart)
	if err != nil || busy || log <= 0 || done != log {
		t.Fatalf("RESTART main: busy=%t log=%d checkpointed=%d err=%v", busy, log, done, err)
	}
	busy, log, done, err = checkpoint(writer, "", CheckpointTruncate)
	if err != nil || busy || log != 0 || done != 0 {
		t.Fatalf("TRUNCATE main: busy=%t log=%d checkpointed=%d err=%v", busy, log, done, err)
	}
	if size := walSize(t, main); size != 0 {
		t.Fatalf("main WAL size = %d, want 0", size)
	}
	if size := walSize(t, attached); size == 0 {
		t.Fatal("checkpointing the default schema truncated the attached WAL")
	}
	busy, log, done, err = checkpoint(writer, "other", CheckpointTruncate)
	if err != nil || busy || log != 0 || done != 0 {
		t.Fatalf("TRUNCATE other: busy=%t log=%d checkpointed=%d err=%v", busy, log, done, err)
	}
	if size := walSize(t, attached); size != 0 {
		t.Fatalf("attached WAL size = %d, want 0", size)
	}
}

// TestWALCheckpointBusy checks that a reader blocking a TRUNCATE checkpoint is
// reported as busy=true with a nil error. A reader on an earlier snapshot holds
// frames back, and one on the latest snapshot blocks only the truncation. Once
// the readers finish, a retry truncates the WAL.
func TestWALCheckpointBusy(t *testing.T) {
	path := filepath.Join(t.TempDir(), "main.db")
	writer := openCheckpointConn(t, path)
	mustExecCheckpointSQL(t, writer, "PRAGMA journal_mode=WAL")
	mustExecCheckpointSQL(t, writer, "CREATE TABLE t (id INTEGER)")
	mustExecCheckpointSQL(t, writer, "INSERT INTO t VALUES (1)")
	reader := openCheckpointConn(t, path)
	readSnapshot := func(wantRows int) *sql.Tx {
		t.Helper()
		tx, err := reader.BeginTx(context.Background(), nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { tx.Rollback() })
		var rows int
		if err := tx.QueryRow("SELECT count(*) FROM t").Scan(&rows); err != nil {
			t.Fatal(err)
		}
		if rows != wantRows {
			t.Fatalf("snapshot has %d rows, want %d", rows, wantRows)
		}
		return tx
	}

	earlier := readSnapshot(1)
	mustExecCheckpointSQL(t, writer, "INSERT INTO t VALUES (2)")
	busy, log, done, err := checkpoint(writer, "main", CheckpointTruncate)
	if err != nil || !busy || done < 0 || done >= log {
		t.Fatalf("TRUNCATE with earlier reader: busy=%t log=%d checkpointed=%d err=%v", busy, log, done, err)
	}
	if err := earlier.Rollback(); err != nil {
		t.Fatal(err)
	}

	latest := readSnapshot(2)
	busy, log, done, err = checkpoint(writer, "main", CheckpointTruncate)
	if err != nil || !busy || log <= 0 || done != log {
		t.Fatalf("TRUNCATE with latest reader: busy=%t log=%d checkpointed=%d err=%v", busy, log, done, err)
	}
	if err := latest.Rollback(); err != nil {
		t.Fatal(err)
	}

	busy, log, done, err = checkpoint(writer, "main", CheckpointTruncate)
	if err != nil || busy || log != 0 || done != 0 {
		t.Fatalf("TRUNCATE after readers released: busy=%t log=%d checkpointed=%d err=%v", busy, log, done, err)
	}
	if size := walSize(t, path); size != 0 {
		t.Fatalf("WAL size after retry = %d, want 0", size)
	}
}

// TestWALCheckpointModes checks the NOOP, PASSIVE and FULL modes. NOOP only
// reports the frame counts. PASSIVE stops at a reader on an earlier snapshot
// without reporting busy, where FULL waits for that reader and does report
// busy. None of them truncates the WAL.
func TestWALCheckpointModes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "main.db")
	writer := openCheckpointConn(t, path)
	mustExecCheckpointSQL(t, writer, "PRAGMA journal_mode=WAL")
	mustExecCheckpointSQL(t, writer, "CREATE TABLE t (id INTEGER)")
	mustExecCheckpointSQL(t, writer, "INSERT INTO t VALUES (1)")

	// NOOP reports the counts and checkpoints nothing.
	busy, total, done, err := checkpoint(writer, "main", CheckpointNoop)
	if err != nil || busy || total <= 0 || done != 0 {
		t.Fatalf("NOOP: busy=%t log=%d checkpointed=%d err=%v", busy, total, done, err)
	}

	// A reader on an earlier snapshot holds back the frames written after it.
	reader := openCheckpointConn(t, path)
	tx, err := reader.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tx.Rollback() })
	var rows int
	if err := tx.QueryRow("SELECT count(*) FROM t").Scan(&rows); err != nil {
		t.Fatal(err)
	}
	mustExecCheckpointSQL(t, writer, "INSERT INTO t VALUES (2)")

	// PASSIVE checkpoints what it can and does not report the reader as busy.
	busy, log, done, err := checkpoint(writer, "main", CheckpointPassive)
	if err != nil || busy || log <= total || done != total {
		t.Fatalf("PASSIVE with earlier reader: busy=%t log=%d checkpointed=%d err=%v, want checkpointed=%d", busy, log, done, err, total)
	}
	// FULL waits for the reader, and is busy when the busy handler gives up.
	busy, log, done, err = checkpoint(writer, "main", CheckpointFull)
	if err != nil || !busy || done != total || done >= log {
		t.Fatalf("FULL with earlier reader: busy=%t log=%d checkpointed=%d err=%v", busy, log, done, err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}

	busy, log, done, err = checkpoint(writer, "main", CheckpointFull)
	if err != nil || busy || log <= total || done != log {
		t.Fatalf("FULL after reader released: busy=%t log=%d checkpointed=%d err=%v", busy, log, done, err)
	}
	// Neither FULL nor PASSIVE resets or truncates the WAL.
	if size := walSize(t, path); size == 0 {
		t.Fatal("FULL truncated the WAL")
	}
	busy, again, done, err := checkpoint(writer, "main", CheckpointPassive)
	if err != nil || busy || again != log || done != log {
		t.Fatalf("PASSIVE with nothing to do: busy=%t log=%d checkpointed=%d err=%v, want both %d", busy, again, done, err, log)
	}
	busy, again, done, err = checkpoint(writer, "main", CheckpointNoop)
	if err != nil || busy || again != log || done != log {
		t.Fatalf("NOOP after FULL: busy=%t log=%d checkpointed=%d err=%v, want both %d", busy, again, done, err, log)
	}
}

// TestWALCheckpointResults checks what is returned when a checkpoint cannot
// run. Outside WAL mode the counts are (-1, -1) with no error. An unknown
// schema, an invalid mode, a schema name containing a NUL byte, and a
// checkpoint inside a write transaction each return the matching error.
func TestWALCheckpointResults(t *testing.T) {
	writer := openCheckpointConn(t, filepath.Join(t.TempDir(), "main.db"))
	mustExecCheckpointSQL(t, writer, "PRAGMA journal_mode=DELETE")
	mustExecCheckpointSQL(t, writer, "CREATE TABLE t (id INTEGER)")
	busy, log, done, err := checkpoint(writer, "main", CheckpointRestart)
	if err != nil || busy || log != -1 || done != -1 {
		t.Fatalf("RESTART in DELETE mode: busy=%t log=%d checkpointed=%d err=%v", busy, log, done, err)
	}

	for _, tc := range []struct {
		schema string
		mode   CheckpointMode
		want   ErrNo
	}{
		{"unknown", CheckpointRestart, ErrError},
		{"main", 99, ErrMisuse}, // Must not report the previous unknown-schema error.
		{"\x00main", CheckpointTruncate, ErrMisuse},
		{"main\x00other", CheckpointTruncate, ErrMisuse},
	} {
		busy, _, _, err := checkpoint(writer, tc.schema, tc.mode)
		if busy || !errors.Is(err, tc.want) {
			t.Errorf("checkpoint(%q, %d): busy=%t err=%v, want %v", tc.schema, tc.mode, busy, err, tc.want)
		}
	}

	mustExecCheckpointSQL(t, writer, "PRAGMA journal_mode=WAL")
	mustExecCheckpointSQL(t, writer, "BEGIN IMMEDIATE")
	busy, _, _, err = checkpoint(writer, "main", CheckpointTruncate)
	if busy || !errors.Is(err, ErrLocked) {
		t.Fatalf("TRUNCATE in write transaction: busy=%t err=%v, want SQLITE_LOCKED", busy, err)
	}
	mustExecCheckpointSQL(t, writer, "ROLLBACK")
}
