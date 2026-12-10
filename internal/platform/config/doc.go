// Package config reads the environment once, at startup, and validates every
// variable before anything is bound or connected.
//
// It reports every problem at once so the boot path can print all of them and
// exit non-zero, and it hands each binary only what that binary may know:
// cmd/api never reads the owner credential and cmd/migrate never reads the
// serving one. It knows nothing about HTTP, about the database or about
// logging.
package config
