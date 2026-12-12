// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

//go:build cgo
// +build cgo

package sqlite3

/*
#ifndef USE_LIBSQLITE3
#include "sqlite3-binding.h"
#else
#include <sqlite3.h>
#endif
#include <stdlib.h>

// Added in SQLite 3.51.0. An older system library rejects it with
// SQLITE_MISUSE.
#ifndef SQLITE_CHECKPOINT_NOOP
#define SQLITE_CHECKPOINT_NOOP -1
#endif
*/
import "C"

import (
	"runtime"
	"strings"
	"unsafe"
)

// CheckpointMode selects the operation performed by sqlite3_wal_checkpoint_v2.
//
// See https://www.sqlite.org/c3ref/c_checkpoint_full.html
type CheckpointMode int32

const (
	// CheckpointNoop checkpoints no frames. It only reports the counts.
	// It needs SQLite 3.51.0 or later.
	CheckpointNoop CheckpointMode = C.SQLITE_CHECKPOINT_NOOP
	// CheckpointPassive checkpoints as many frames as it can without waiting
	// for readers or writers, and never invokes the busy handler.
	CheckpointPassive CheckpointMode = C.SQLITE_CHECKPOINT_PASSIVE
	// CheckpointFull waits until there is no writer and every reader is on
	// the latest snapshot, then checkpoints every frame in the WAL.
	CheckpointFull CheckpointMode = C.SQLITE_CHECKPOINT_FULL
	// CheckpointRestart checkpoints the WAL and waits until the next writer
	// can restart the log from the beginning.
	CheckpointRestart CheckpointMode = C.SQLITE_CHECKPOINT_RESTART
	// CheckpointTruncate also truncates the WAL to zero bytes on success.
	CheckpointTruncate CheckpointMode = C.SQLITE_CHECKPOINT_TRUNCATE
)

// WALCheckpoint checkpoints the named schema using the connection's busy
// handler and synchronous setting. An empty schema selects "main".
//
// logFrames is the number of frames in the WAL. checkpointedFrames counts
// all frames checkpointed, including those checkpointed before this call.
// SQLITE_BUSY returns busy=true, the counts from SQLite, and a nil error.
// A passive checkpoint that readers or writers held back is not busy. It
// returns busy=false with checkpointedFrames less than logFrames.
// A reader can block truncation even when both counts are equal. A successful
// truncation returns (0, 0) for the counts. Outside WAL mode they are (-1, -1).
func (c *SQLiteConn) WALCheckpoint(schema string, mode CheckpointMode) (busy bool, logFrames, checkpointedFrames int, err error) {
	if !c.dbConnOpen() {
		return false, -1, -1, errConnClosed
	}
	if schema == "" {
		schema = "main"
	}
	// A leading NUL would tell SQLite to checkpoint every attached database.
	if strings.IndexByte(schema, 0) >= 0 {
		return false, -1, -1, Error{Code: ErrMisuse, ExtendedCode: ErrNoExtended(ErrMisuse), err: "checkpoint schema contains a NUL byte"}
	}
	cSchema := C.CString(schema)
	defer C.free(unsafe.Pointer(cSchema))
	defer runtime.KeepAlive(c)

	var nLog, nCkpt C.int
	rc := C.sqlite3_wal_checkpoint_v2(c.db, cSchema, C.int(mode), &nLog, &nCkpt)
	switch rc {
	case C.SQLITE_OK, C.SQLITE_BUSY:
		return rc == C.SQLITE_BUSY, int(nLog), int(nCkpt), nil
	case C.SQLITE_MISUSE:
		// SQLite can reject an invalid mode without setting the connection error.
		return false, -1, -1, Error{Code: ErrMisuse, ExtendedCode: ErrNoExtended(rc)}
	default:
		return false, -1, -1, c.lastError()
	}
}
