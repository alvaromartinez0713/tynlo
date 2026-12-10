// Package usecase holds one file per use case, each declaring its own Input and
// Output types.
//
// It may import domain and domain/valueobject and nothing else in this module:
// no transport, no repository implementation, no configuration. Its use cases
// call the boundaries the domain declares, and no use case calls another.
package usecase
