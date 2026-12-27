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

// attachAuthorizer is an authorizer callback, as passed to
// sqlite3_set_authorizer, which denies assignments to PRAGMA query_only
// and denies ATTACH unless the filename is the empty string.
//
// For SQLITE_ATTACH arg3 is the filename. It is NULL when the filename is
// not a string literal (a bound parameter, say, or any other expression), in
// which case the file to be attached is unknown and so it is denied too.
//
// For SQLITE_PRAGMA arg3 is the pragma name and arg4 is NULL for a read.
// Both name=value and name(value) supply a non-NULL arg4, even for ''.
static int attachAuthorizer(void *pUserData, int action, const char *arg3,
                            const char *arg4, const char *arg5, const char *arg6) {
  (void)pUserData;
  (void)arg5;
  (void)arg6;
  if (action == SQLITE_ATTACH && (arg3 == NULL || arg3[0] != '\0'))
    return SQLITE_DENY;
  if (action == SQLITE_PRAGMA && arg4 != NULL && arg3 != NULL &&
      sqlite3_stricmp(arg3, "query_only") == 0)
    return SQLITE_DENY;
  return SQLITE_OK;
}

static int setAttachAuthorizer(sqlite3 *db) {
  return sqlite3_set_authorizer(db, attachAuthorizer, NULL);
}
*/
import "C"

// RegisterAttachAuthorizer denies assignments to PRAGMA query_only and any
// ATTACH DATABASE statement unless the filename is the empty string literal.
//
// Set query_only before registering the authorizer. Reading the setting is
// allowed, but assigning any value on a reader or writer fails with SQLITE_AUTH.
//
// An empty filename attaches a private, temporary on-disk database, and it is
// also what SQLite itself uses internally to run a plain VACUUM, which
// therefore continues to work. Every other form of ATTACH fails with
// SQLITE_AUTH ("not authorized"). This includes ":memory:", any filename which
// is not a string literal, such as a bound parameter, and the ATTACH performed
// internally by VACUUM INTO.
//
// The authorizer is implemented in C, so it adds no cgo callback overhead to
// statement preparation. It is also something RegisterAuthorizer cannot
// express, as a Go authorizer cannot tell a NULL filename from an empty one.
//
// SQLite allows one authorizer per connection. This method,
// [SQLiteConn.RegisterAuthorizer], and [SQLiteConn.RegisterPragmaAuthorizer]
// replace one another. RegisterAuthorizer(nil) clears the active authorizer.
//
// RegisterPragmaAuthorizer enforces the same ATTACH restriction and uses
// the supplied policy to control access to query_only.
func (c *SQLiteConn) RegisterAttachAuthorizer() error {
	if !c.dbConnOpen() {
		return errConnClosed
	}
	c.authorizerMu.Lock()
	defer c.authorizerMu.Unlock()

	if rc := C.setAttachAuthorizer(c.db); rc != C.SQLITE_OK {
		return Error{Code: ErrNo(rc)}
	}
	// SQLite no longer uses the previous callback after replacing it.
	deleteHandle(c.authorizerHandle)
	c.authorizerHandle = nil
	return nil
}
