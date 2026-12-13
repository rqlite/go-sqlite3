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
#include <stdint.h>
#include <limits.h>

typedef struct {
  int action;
  const char *arg1, *arg2, *database, *source;
} authorizerRequest;

static int attachesDatabase(const authorizerRequest *r, const char *unused) {
  (void)unused;
  // SQLite passes NULL for a filename supplied by a parameter or expression.
  return r->action == SQLITE_ATTACH && (r->arg1 == NULL || r->arg1[0] != '\0');
}

static int isPragma(const authorizerRequest *r, const char *name) {
  return r->action == SQLITE_PRAGMA && sqlite3_stricmp(r->arg1, name) == 0;
}

static int changesPragma(const authorizerRequest *r, const char *name) {
  return r->arg2 != NULL && isPragma(r, name);
}

static int runsCheckpoint(const authorizerRequest *r, const char *name) {
  if (!isPragma(r, name))
    return 0;
  // A missing or unknown mode runs a passive checkpoint. SQLite 3.51.0
  // introduced NOOP, which only reports the WAL frame counts.
  return r->arg2 == NULL || sqlite3_stricmp(r->arg2, "noop") != 0 ||
         sqlite3_libversion_number() < 3051000;
}

enum {
  CHECK_ATTACH, CHECK_PRAGMA_SYNCHRONOUS, CHECK_PRAGMA_WAL_CHECKPOINT,
  CHECK_PRAGMA_WAL_AUTOCHECKPOINT, CHECK_PRAGMA_JOURNAL_MODE
};
static const struct {
  int (*matches)(const authorizerRequest *, const char *);
  const char *name;
} authorizerRules[] = {
  [CHECK_ATTACH] = {attachesDatabase, NULL},
  [CHECK_PRAGMA_SYNCHRONOUS] = {changesPragma, "synchronous"},
  [CHECK_PRAGMA_WAL_CHECKPOINT] = {runsCheckpoint, "wal_checkpoint"},
  [CHECK_PRAGMA_WAL_AUTOCHECKPOINT] = {changesPragma, "wal_autocheckpoint"},
  [CHECK_PRAGMA_JOURNAL_MODE] = {changesPragma, "journal_mode"},
};
enum { CHECK_COUNT = sizeof(authorizerRules) / sizeof(authorizerRules[0]) };
_Static_assert(CHECK_COUNT <= sizeof(uintptr_t) * CHAR_BIT, "authorizer mask too small");

static int checkAuthorizer(void *data, int action, const char *arg1, const char *arg2,
                           const char *database, const char *source) {
  uintptr_t mask = (uintptr_t)data;
  authorizerRequest r = {action, arg1, arg2, database, source};
  for (int i = 0; i < CHECK_COUNT; i++) {
    if ((mask & ((uintptr_t)1 << i)) && authorizerRules[i].matches(&r, authorizerRules[i].name))
      return SQLITE_DENY;
  }
  return SQLITE_OK;
}

static int setAuthorizerChecks(sqlite3 *db, uintptr_t mask) {
  // SQLite stores the mask by value in its opaque callback argument. Setting
  // the authorizer also expires prepared statements so they use the new mask.
  return sqlite3_set_authorizer(db, checkAuthorizer, (void *)mask);
}
*/
import "C"

import (
	"errors"
	"fmt"
)

// AuthorizerCheck identifies an operation the built-in C authorizer can deny.
type AuthorizerCheck int

const (
	// AuthorizerCheckAttach denies ATTACH with any filename other than the empty literal.
	AuthorizerCheckAttach AuthorizerCheck = C.CHECK_ATTACH
	// AuthorizerCheckPragmaSynchronous denies assignments to PRAGMA synchronous on any schema.
	// Reading the current setting is allowed.
	AuthorizerCheckPragmaSynchronous AuthorizerCheck = C.CHECK_PRAGMA_SYNCHRONOUS
	// AuthorizerCheckPragmaWALCheckpoint denies SQL checkpoints, including a bare
	// PRAGMA wal_checkpoint. SQLite 3.51.0 and later allow read-only NOOP reports.
	AuthorizerCheckPragmaWALCheckpoint AuthorizerCheck = C.CHECK_PRAGMA_WAL_CHECKPOINT
	// AuthorizerCheckPragmaWALAutoCheckpoint denies assignments to PRAGMA wal_autocheckpoint.
	AuthorizerCheckPragmaWALAutoCheckpoint AuthorizerCheck = C.CHECK_PRAGMA_WAL_AUTOCHECKPOINT
	// AuthorizerCheckPragmaJournalMode denies assignments to PRAGMA journal_mode on any schema.
	AuthorizerCheckPragmaJournalMode AuthorizerCheck = C.CHECK_PRAGMA_JOURNAL_MODE
)

func (check AuthorizerCheck) flag() (uintptr, error) {
	if check < 0 || check >= C.CHECK_COUNT {
		return 0, fmt.Errorf("unknown authorizer check %d", check)
	}
	return 1 << check, nil
}

// RegisterAuthorizerChecks replaces the connection's authorizer with a C
// authorizer enforcing exactly the listed checks. With no arguments it allows
// all operations until a check is enabled using SetAuthorizerCheck.
// Use SQLiteDriver.ConnectHook to install the checks on every connection in a pool.
func (c *SQLiteConn) RegisterAuthorizerChecks(checks ...AuthorizerCheck) error {
	if !c.lockAuthorizer() {
		return errConnClosed
	}
	defer c.authorizerMu.Unlock()

	var mask uintptr
	for _, check := range checks {
		flag, err := check.flag()
		if err != nil {
			return err
		}
		mask |= flag
	}
	return c.setAuthorizerChecks(mask)
}

// SetAuthorizerCheck enables or disables one check on this connection. It
// returns an error if the built-in authorizer has not been registered or was
// replaced by RegisterAuthorizer. Changes apply the next time a statement
// runs, including statements already prepared or cached by the driver.
func (c *SQLiteConn) SetAuthorizerCheck(check AuthorizerCheck, enforce bool) error {
	if !c.lockAuthorizer() {
		return errConnClosed
	}
	defer c.authorizerMu.Unlock()

	flag, err := check.flag()
	if err != nil {
		return err
	}
	if !c.hasAuthorizerChecks {
		return errors.New("built-in authorizer is not registered on this connection")
	}
	mask := c.authorizerChecks &^ flag
	if enforce {
		mask |= flag
	}
	if mask == c.authorizerChecks {
		return nil
	}
	return c.setAuthorizerChecks(mask)
}

// The caller holds authorizerMu.
func (c *SQLiteConn) setAuthorizerChecks(mask uintptr) error {
	if rc := C.setAuthorizerChecks(c.db, C.uintptr_t(mask)); rc != C.SQLITE_OK {
		return Error{Code: ErrNo(rc)}
	}
	deleteHandle(c.authorizerHandle)
	c.authorizerHandle = nil
	c.hasAuthorizerChecks = true
	c.authorizerChecks = mask
	return nil
}
