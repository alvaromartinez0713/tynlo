// Package usecase holds one file per use case, each declaring its own Input and
// Output types.
//
// It imports two module paths and nothing else: links/domain and
// links/domain/valueobject, which is where every type it handles is declared.
// Its one business event per domain action (S7) is written through log/slog,
// and the process default handler — the one the composition root installs from
// platform/logging — supplies request_id from the context the record was written
// on, so the package needs no infrastructure import to be correlated (§2 rule
// 1). No transport, no repository implementation and no configuration. Its use
// cases call the boundaries the domain declares, and no use case calls another.
package usecase
