// Package data implements the boundaries the links domain declares, over
// PostgreSQL.
//
// It holds the SQL and no business rule: the resolvability of a link, the
// format of a code and the bounds of a TTL are decided above it, and a
// comparison against the database clock keeps its state in SQL only because the
// clock is the database's. The domain never imports this package; the
// composition root is the only place that knows both.
package data
