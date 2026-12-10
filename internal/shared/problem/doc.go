// Package problem owns the RFC 9457 problem document: its struct, the writer
// that sets Content-Type: application/problem+json, and the builder of the type
// URI https://tynlo.link/problems/<code>.
//
// It is standard-library only. It knows no domain type, no sentinel and no
// status decision: the layer that turns a failure into a response passes all
// three in.
package problem
