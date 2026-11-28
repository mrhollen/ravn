// Package env provides small, dependency-free helpers for reading the
// process environment from the cmd binaries. It imports only the standard
// library so it stays a neutral lower-layer package with no internal
// imports (keeps the onion layering clean).
package env

import (
	"os"
	"strconv"
	"strings"
)

// EnvOr returns the value of the environment variable key if set and
// non-empty, otherwise def.
func EnvOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// EnvBool reports whether the environment variable key is set to a truthy
// boolean value (strconv.ParseBool semantics: "1", "t", "true" etc., case
// insensitive). Unset, empty, or unparseable values yield false — fail closed.
func EnvBool(key string) bool {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return false
	}
	b, err := strconv.ParseBool(v)
	return err == nil && b
}
