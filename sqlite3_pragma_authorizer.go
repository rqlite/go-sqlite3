// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

//go:build cgo

package sqlite3

/*
#ifndef USE_LIBSQLITE3
#include "sqlite3-binding.h"
#else
#include <sqlite3.h>
#endif
#include <stdlib.h>
#include <string.h>

typedef struct {
  const char *name; // PRAGMA name, matched case-insensitively without the schema prefix.
  int readOnly;     // Nonzero permits only the form without an argument. Zero permits all forms.
} pragmaRule;

typedef struct {
  size_t count;
  pragmaRule rules[];
} pragmaPolicy;

static int comparePragmaRules(const void *a, const void *b) {
  return sqlite3_stricmp(((const pragmaRule *)a)->name, ((const pragmaRule *)b)->name);
}

static int pragmaAuthorizer(void *data, int action, const char *name,
                            const char *arg, const char *schema, const char *source) {
  (void)schema;
  (void)source;
  // VACUUM attaches the empty filename. A NULL filename is an expression
  // whose value SQLite does not know at prepare time.
  if (action == SQLITE_ATTACH)
    return name && name[0] == '\0' ? SQLITE_OK : SQLITE_DENY;
  if (action != SQLITE_PRAGMA)
    return SQLITE_OK;
  if (!name)
    return SQLITE_DENY;

  const pragmaPolicy *policy = data;
  const pragmaRule key = {name, 0};
  const pragmaRule *rule = bsearch(&key, policy->rules, policy->count,
                                   sizeof(pragmaRule), comparePragmaRules);
  if (!rule || (rule->readOnly && arg != NULL))
    return SQLITE_DENY;
  return SQLITE_OK;
}

// newPragmaPolicy copies count NUL-terminated names into a sorted policy.
// The first readOnly names permit only the argument-free form.
static pragmaPolicy *newPragmaPolicy(const char *names, size_t bytes,
                                     size_t readOnly, size_t count) {
  sqlite3_uint64 size = sizeof(pragmaPolicy) + (sqlite3_uint64)count * sizeof(pragmaRule) + bytes;
  pragmaPolicy *policy = sqlite3_malloc64(size);
  if (!policy)
    return NULL;
  policy->count = count;
  if (count) {
    char *name = (char *)&policy->rules[count];
    memcpy(name, names, bytes);
    for (size_t i = 0; i < count; i++) {
      policy->rules[i].name = name;
      policy->rules[i].readOnly = i < readOnly;
      name += strlen(name) + 1;
    }
    qsort(policy->rules, count, sizeof(pragmaRule), comparePragmaRules);
  }
  return policy;
}

// sqlite3_set_authorizer has no destructor. Keep ownership of the current
// policy on the connection, even if a different authorizer replaces it.
#define PRAGMA_POLICY_KEY "go-sqlite3.pragmaPolicy"

static void freePragmaPolicySlot(void *slot) {
  sqlite3_free(*(pragmaPolicy **)slot);
  sqlite3_free(slot);
}

// setPragmaAuthorizer takes ownership of policy only on success.
static int setPragmaAuthorizer(sqlite3 *db, pragmaPolicy *policy) {
  pragmaPolicy **slot = sqlite3_get_clientdata(db, PRAGMA_POLICY_KEY);
  if (!slot) {
    slot = sqlite3_malloc(sizeof(*slot));
    if (!slot)
      return SQLITE_NOMEM;
    *slot = NULL;
    int rc = sqlite3_set_clientdata(db, PRAGMA_POLICY_KEY, slot, freePragmaPolicySlot);
    if (rc != SQLITE_OK)
      return rc; // SQLite has already freed the slot.
  }

  int rc = sqlite3_set_authorizer(db, pragmaAuthorizer, policy);
  if (rc != SQLITE_OK)
    return rc;
  sqlite3_free(*slot);
  *slot = policy;
  return SQLITE_OK;
}
*/
import "C"

import (
	"fmt"
	"strings"
	"unsafe"
)

// PragmaPolicy controls which PRAGMAs a connection may run. Names are bare,
// case-insensitive identifiers, without a schema or arguments. Unlisted
// names are denied. The zero value denies all PRAGMAs. Registration fails
// if a name appears in both lists.
type PragmaPolicy struct {
	// ReadOnly permits the form without an argument. Both name=value and
	// name(value) are denied, even for an empty value. Only list settings
	// whose bare form reads a value. Omit commands such as optimize from
	// both lists to prevent them from running without an argument.
	ReadOnly []string

	// FullAccess permits all forms, including reads that take an argument
	// such as table_info(table). SQLite's own access checks still apply.
	FullAccess []string
}

// RegisterPragmaAuthorizer installs a C authorizer on this connection.
// It copies the policy, so changes to the slices have no effect until the
// next registration. A failed registration leaves the old authorizer in place.
//
// Like RegisterAttachAuthorizer, it denies ATTACH except for the empty
// filename literal needed by VACUUM. The policy controls every PRAGMA,
// including query_only. Put query_only in ReadOnly to preserve its value
// while allowing it to be read.
//
// SQLite has one authorizer per connection. This method, RegisterAuthorizer
// and RegisterAttachAuthorizer replace one another. Register after setting
// any connection options that the policy will prevent SQL from changing.
func (c *SQLiteConn) RegisterPragmaAuthorizer(policy PragmaPolicy) error {
	if !c.dbConnOpen() {
		return errConnClosed
	}
	compiled, err := policy.compile()
	if err != nil {
		return err
	}

	c.authorizerMu.Lock()
	defer c.authorizerMu.Unlock()
	if rc := C.setPragmaAuthorizer(c.db, compiled); rc != C.SQLITE_OK {
		C.sqlite3_free(unsafe.Pointer(compiled))
		return Error{Code: ErrNo(rc), ExtendedCode: ErrNoExtended(rc)}
	}
	deleteHandle(c.authorizerHandle)
	c.authorizerHandle = nil
	return nil
}

// compile validates the lists and returns a C-owned copy of the policy.
// The caller must install the policy or free it with sqlite3_free.
func (p PragmaPolicy) compile() (*C.pragmaPolicy, error) {
	readOnly := make(map[string]bool, len(p.ReadOnly))
	for _, name := range p.ReadOnly {
		readOnly[strings.ToLower(name)] = true
	}
	for _, name := range p.FullAccess {
		if readOnly[strings.ToLower(name)] {
			return nil, fmt.Errorf("PRAGMA %q appears in both ReadOnly and FullAccess", name)
		}
	}

	var names []byte
	for _, list := range [][]string{p.ReadOnly, p.FullAccess} {
		for _, name := range list {
			if name == "" || strings.IndexByte(name, 0) >= 0 {
				return nil, fmt.Errorf("invalid PRAGMA name %q", name)
			}
			names = append(names, name...)
			names = append(names, 0)
		}
	}
	ro := len(p.ReadOnly)
	policy := C.newPragmaPolicy((*C.char)(unsafe.Pointer(unsafe.SliceData(names))),
		C.size_t(len(names)), C.size_t(ro), C.size_t(ro+len(p.FullAccess)))
	if policy == nil {
		return nil, Error{Code: ErrNomem, ExtendedCode: ErrNoExtended(ErrNomem)}
	}
	return policy, nil
}
