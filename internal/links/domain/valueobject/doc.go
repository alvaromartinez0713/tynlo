// Package valueobject holds the value objects of the links context: the
// seven-character base62 ShortCode and the DestinationURL with its validation.
//
// It imports only the standard library. Each value object reports every
// violation it finds as a code, never a sentence, because the text a client
// reads belongs to the error catalog of the transport that renders it.
package valueobject
