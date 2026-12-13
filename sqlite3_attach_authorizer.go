// Use of this source code is governed by an MIT-style
// license that can be found in the LICENSE file.

//go:build cgo
// +build cgo

package sqlite3

// RegisterAttachAuthorizer sets an authorizer on the connection which denies
// any ATTACH DATABASE statement, unless the filename is the empty string
// literal. It is equivalent to RegisterAuthorizerChecks(AuthorizerCheckAttach).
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
// A connection has only one authorizer. This call replaces any authorizer set
// by RegisterAuthorizer, and a later call to RegisterAuthorizer, including
// RegisterAuthorizer(nil), replaces this one.
func (c *SQLiteConn) RegisterAttachAuthorizer() error {
	return c.RegisterAuthorizerChecks(AuthorizerCheckAttach)
}
