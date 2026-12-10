// Package problem owns the RFC 9457 problem document: its struct, the writer
// that sets Content-Type: application/problem+json, and the builder of the type
// URI https://tynlo.link/problems/<code>.
//
// It is standard-library only. It knows no domain type, no domain sentinel and
// no status decision: the layer that turns a failure into a response passes all
// three in. The one sentinel it owns is ErrInvalidJSON, the transport-level
// result of a binding failure.
package problem
