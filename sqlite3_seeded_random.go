// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

//go:build cgo
// +build cgo

package sqlite3

/*
#cgo !libsqlite3 CFLAGS: -DSQLITE_ROWID_RANDOM=rqliteRowidRandom

#ifndef USE_LIBSQLITE3
#include "sqlite3-binding.h"
#else
#include <sqlite3.h>
#endif
#include <stdint.h>
#include <string.h>

// The name the state is attached to the connection under.
#define SEEDED_RANDOM_NAME "go-sqlite3.seededRandom"

// Each stream starts at block 0 of the ChaCha20 keystream (RFC 8439).
typedef struct seededRandomStream {
  uint32_t state[16];     // ChaCha20 input: constants, key, counter, nonce.
  unsigned char buf[64];  // The most recent partly-used keystream block.
  int avail;              // Unread bytes, which are at the end of buf.
} seededRandomStream;

// Keep the streams separate so a ROWID collision cannot change the values
// returned by random() or randomblob().
typedef struct seededRandom {
  int seeded;             // Nonzero while a seed is set.
  seededRandomStream sql;
#ifdef SQLITE_ROWID_RANDOM
  seededRandomStream rowid;
#endif
} seededRandom;

#define SR_ROTL32(v, n) (((v) << (n)) | ((v) >> (32 - (n))))
#define SR_QUARTERROUND(a, b, c, d)        \
  a += b; d ^= a; d = SR_ROTL32(d, 16);    \
  c += d; b ^= c; b = SR_ROTL32(b, 12);    \
  a += b; d ^= a; d = SR_ROTL32(d, 8);     \
  c += d; b ^= c; b = SR_ROTL32(b, 7);

// seededRandomBlock writes the next 64-byte keystream block to out and
// advances the block counter. Words are serialized little-endian whatever
// the byte order of the machine, so every platform produces the same bytes.
//
// RFC 8439 has a 32-bit counter. Here it carries into the first nonce word,
// so the stream does not repeat after 256 GiB. Up to that point the output
// is exactly that of RFC 8439.
static void seededRandomBlock(seededRandomStream *s, unsigned char *out) {
  uint32_t x[16];
  int i;
  memcpy(x, s->state, sizeof(x));
  for (i = 0; i < 10; i++) {
    SR_QUARTERROUND(x[0], x[4], x[8],  x[12])
    SR_QUARTERROUND(x[1], x[5], x[9],  x[13])
    SR_QUARTERROUND(x[2], x[6], x[10], x[14])
    SR_QUARTERROUND(x[3], x[7], x[11], x[15])
    SR_QUARTERROUND(x[0], x[5], x[10], x[15])
    SR_QUARTERROUND(x[1], x[6], x[11], x[12])
    SR_QUARTERROUND(x[2], x[7], x[8],  x[13])
    SR_QUARTERROUND(x[3], x[4], x[9],  x[14])
  }
  for (i = 0; i < 16; i++) {
    uint32_t v = x[i] + s->state[i];
    out[4*i]   = (unsigned char)(v);
    out[4*i+1] = (unsigned char)(v >> 8);
    out[4*i+2] = (unsigned char)(v >> 16);
    out[4*i+3] = (unsigned char)(v >> 24);
  }
  if (++s->state[12] == 0) {
    ++s->state[13];
  }
}

// seededRandomFill writes the next n bytes of the keystream to out. Bytes
// left over from a block are kept for the next call, so the bytes a
// statement sees do not depend on how its requests are sized.
static void seededRandomFill(seededRandomStream *s, unsigned char *out, sqlite3_uint64 n) {
  while (n > 0) {
    int take;
    if (s->avail == 0) {
      if (n >= 64) {
        seededRandomBlock(s, out);
        out += 64;
        n -= 64;
        continue;
      }
      seededRandomBlock(s, s->buf);
      s->avail = 64;
    }
    take = s->avail;
    if ((sqlite3_uint64)take > n) {
      take = (int)n;
    }
    memcpy(out, s->buf + (64 - s->avail), take);
    s->avail -= take;
    out += take;
    n -= take;
  }
}

// Read the next eight bytes as a little-endian integer on every platform.
static sqlite3_int64 seededRandomInt64(seededRandomStream *stream) {
  unsigned char b[8];
  sqlite3_uint64 u = 0;
  int i;
  seededRandomFill(stream, b, sizeof(b));
  for (i = 7; i >= 0; i--) {
    u = (u << 8) | b[i];
  }
  return (sqlite3_int64)u;
}

#ifdef SQLITE_ROWID_RANDOM
// OP_NewRowid calls this with the connection mutex held. Return zero to
// use SQLite's PRNG. SQLite masks the candidate and checks for collisions.
int rqliteRowidRandom(sqlite3 *db, sqlite3_int64 *out) {
  seededRandom *s = (seededRandom*)sqlite3_get_clientdata(db, SEEDED_RANDOM_NAME);
  if (s == 0 || !s->seeded) {
    return 0;
  }
  *out = seededRandomInt64(&s->rowid);
  return 1;
}
#endif

// seededRandomFunc implements random().
static void seededRandomFunc(sqlite3_context *ctx, int argc, sqlite3_value **argv) {
  seededRandom *s = (seededRandom*)sqlite3_user_data(ctx);
  sqlite3_int64 r;
  (void)argc;
  (void)argv;
  if (s->seeded) {
    r = seededRandomInt64(&s->sql);
  } else {
    sqlite3_randomness(sizeof(r), &r);
  }
  // As the built-in does, never return the most negative integer, since
  // abs() of it is an error. A negative value has its sign bit cleared and
  // is then negated.
  if (r < 0) {
    r = -(r & 0x7fffffffffffffffLL);
  }
  sqlite3_result_int64(ctx, r);
}

// seededRandomBlobFunc implements randomblob(N). As with the built-in, N
// less than 1 gives a 1-byte blob and N beyond the length limit of the
// connection is an error.
static void seededRandomBlobFunc(sqlite3_context *ctx, int argc, sqlite3_value **argv) {
  seededRandom *s = (seededRandom*)sqlite3_user_data(ctx);
  sqlite3_int64 n = sqlite3_value_int64(argv[0]);
  unsigned char *p;
  (void)argc;
  if (n < 1) {
    n = 1;
  }
  if (n > sqlite3_limit(sqlite3_context_db_handle(ctx), SQLITE_LIMIT_LENGTH, -1)) {
    sqlite3_result_error_toobig(ctx);
    return;
  }
  p = (unsigned char*)sqlite3_malloc64((sqlite3_uint64)n);
  if (p == 0) {
    sqlite3_result_error_nomem(ctx);
    return;
  }
  if (s->seeded) {
    seededRandomFill(&s->sql, p, (sqlite3_uint64)n);
  } else {
    sqlite3_randomness((int)n, p);
  }
  sqlite3_result_blob64(ctx, p, (sqlite3_uint64)n, sqlite3_free);
}

// seededRandomRegister overrides random() and randomblob() on db. The state
// belongs to the connection, which frees it when it is closed, and so it
// outlives any later replacement of either function. Registering again
// keeps the state, and any seed, and restores the two functions.
static int seededRandomRegister(sqlite3 *db) {
  int rc;
  seededRandom *s = (seededRandom*)sqlite3_get_clientdata(db, SEEDED_RANDOM_NAME);
  if (s == 0) {
    s = (seededRandom*)sqlite3_malloc(sizeof(seededRandom));
    if (s == 0) {
      return SQLITE_NOMEM;
    }
    memset(s, 0, sizeof(seededRandom));
    rc = sqlite3_set_clientdata(db, SEEDED_RANDOM_NAME, s, sqlite3_free);
    if (rc != SQLITE_OK) {
      return rc;  // SQLite has already freed s.
    }
  }
  // SQLITE_INNOCUOUS keeps the functions usable where the built-ins are:
  // in triggers, views and column defaults when trusted_schema is off.
  rc = sqlite3_create_function_v2(db, "random", 0, SQLITE_UTF8 | SQLITE_INNOCUOUS,
                                  s, seededRandomFunc, 0, 0, 0);
  if (rc == SQLITE_OK) {
    rc = sqlite3_create_function_v2(db, "randomblob", 1, SQLITE_UTF8 | SQLITE_INNOCUOUS,
                                    s, seededRandomBlobFunc, 0, 0, 0);
  }
  return rc;
}

// seededRandomSeed restarts both streams with the 32-byte key, or, if key
// is NULL, removes the seed. It returns SQLITE_NOTFOUND if the functions
// have not been registered on db.
static int seededRandomSeed(sqlite3 *db, const unsigned char *key) {
  int i;
  sqlite3_mutex *mu;
  seededRandom *s = (seededRandom*)sqlite3_get_clientdata(db, SEEDED_RANDOM_NAME);
  if (s == 0) {
    return SQLITE_NOTFOUND;
  }
  // The functions run with the connection mutex held.
  mu = sqlite3_db_mutex(db);
  sqlite3_mutex_enter(mu);
  memset(s, 0, sizeof(seededRandom));
  if (key != 0) {
    uint32_t *state = s->sql.state;
    state[0] = 0x61707865;  // "expand 32-byte k"
    state[1] = 0x3320646e;
    state[2] = 0x79622d32;
    state[3] = 0x6b206574;
    for (i = 0; i < 8; i++) {
      state[4+i] = (uint32_t)key[4*i] | ((uint32_t)key[4*i+1] << 8) |
                   ((uint32_t)key[4*i+2] << 16) | ((uint32_t)key[4*i+3] << 24);
    }
#ifdef SQLITE_ROWID_RANDOM
    // Keep the SQL nonce all zero. The counter can carry into word 13,
    // so distinguish the ROWID stream using the last nonce word.
    s->rowid = s->sql;
    s->rowid.state[15] = 1;
#endif
    s->seeded = 1;
  }
  sqlite3_mutex_leave(mu);
  return SQLITE_OK;
}
*/
import "C"
import (
	"errors"
	"unsafe"
)

// RandomSeedSize is the length in bytes of the seed taken by SeedRandom.
const RandomSeedSize = 32

// errSeededRandomNotRegistered is returned by SeedRandom and UnseedRandom
// on a connection which RegisterSeededRandom has not been called on.
var errSeededRandomNotRegistered = errors.New("seeded random functions are not registered on this connection")

// RegisterSeededRandom replaces the SQL functions random() and randomblob()
// on the connection with versions whose output can be fixed by a seed.
//
// Until SeedRandom is called the replacements behave as the built-in
// functions do, and return real random values. After SeedRandom they return
// values which depend only on the seed and on the calls made since it was
// set, wherever they are evaluated, including column defaults and triggers.
// Two connections given the same seed, which then run the same statement
// against the same data, see the same values.
//
// The values are successive bytes of the ChaCha20 keystream (RFC 8439) for
// the seed, with an all-zero nonce and the block counter starting at 0.
// randomblob(N) takes the next N bytes. random() takes the next 8 as a
// little-endian integer, and then, as the built-in does, maps a negative
// value so that the result is never the most negative integer. Calls within
// a statement therefore return different values. Which call gets which bytes
// depends on the order in which SQLite evaluates them.
//
// With the bundled SQLite, the seed also controls the random ROWIDs SQLite
// picks when the largest possible ROWID is in use. These come from a separate
// stream with the same key and nonce words (0, 0, 1). Each candidate, even
// one that collides, takes eight bytes. AUTOINCREMENT tables still return
// SQLITE_FULL at the limit. The libsqlite3 build only seeds the SQL functions.
//
// The functions are implemented in C, so calling them involves no cgo
// callback. It is safe to call RegisterSeededRandom more than once on a
// connection. Doing so keeps any seed, and restores the functions if they
// have since been replaced using RegisterFunc.
//
// It requires SQLite 3.44.0 or later.
func (c *SQLiteConn) RegisterSeededRandom() error {
	if !c.dbConnOpen() {
		return errConnClosed
	}
	if rc := C.seededRandomRegister(c.db); rc != C.SQLITE_OK {
		// Allocating the per-connection state can fail without setting a
		// connection error, so report SQLITE_NOMEM from the return code.
		if rc == C.SQLITE_NOMEM {
			return Error{Code: ErrNomem, ExtendedCode: ErrNoExtended(rc)}
		}
		return c.lastError()
	}
	return nil
}

// SeedRandom restarts the random() and randomblob() sequence and, with the
// bundled SQLite, the random ROWID sequence. The seed remains in place across
// statements until SeedRandom or UnseedRandom is called. Do not change it
// while a statement is running on the connection.
func (c *SQLiteConn) SeedRandom(seed [RandomSeedSize]byte) error {
	if !c.dbConnOpen() {
		return errConnClosed
	}
	return seededRandomError(C.seededRandomSeed(c.db, (*C.uchar)(unsafe.Pointer(&seed[0]))))
}

// UnseedRandom restores SQLite's randomness for random(), randomblob() and
// random ROWIDs on the connection.
func (c *SQLiteConn) UnseedRandom() error {
	if !c.dbConnOpen() {
		return errConnClosed
	}
	return seededRandomError(C.seededRandomSeed(c.db, nil))
}

func seededRandomError(rc C.int) error {
	switch rc {
	case C.SQLITE_OK:
		return nil
	case C.SQLITE_NOTFOUND:
		return errSeededRandomNotRegistered
	default:
		return Error{Code: ErrNo(rc)}
	}
}
