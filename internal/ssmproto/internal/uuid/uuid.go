// Package uuid is a minimal stand-in for github.com/twinj/uuid, which the
// upstream Session Manager plugin uses. It keeps the upstream call sites
// unchanged while using github.com/google/uuid underneath.
//
// PipeWrench modification (see ../../UPSTREAM.md).
package uuid

import gu "github.com/google/uuid"

// UUID matches the subset of twinj/uuid's UUID interface the plugin uses.
type UUID interface {
	Bytes() []byte
	String() string
}

type id gu.UUID

func (i id) Bytes() []byte  { b := gu.UUID(i); return b[:] }
func (i id) String() string { return gu.UUID(i).String() }

// New wraps 16 raw bytes (big-endian, as on the wire) as a UUID.
func New(b []byte) UUID {
	var u gu.UUID
	copy(u[:], b)
	return id(u)
}

// NewV4 returns a random UUID.
func NewV4() UUID { return id(gu.New()) }

// Format mirrors twinj/uuid's format selector. Only CleanHyphen is used, and
// it's google/uuid's default, so SwitchFormat is a no-op.
type Format string

// CleanHyphen is the canonical lowercase hyphenated form.
const CleanHyphen Format = "%x-%x-%x-%x-%x"

// SwitchFormat is a no-op kept for upstream call-site compatibility.
func SwitchFormat(Format) {}
