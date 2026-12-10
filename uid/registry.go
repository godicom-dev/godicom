package uid

import (
	"fmt"
	"sync"
)

// TransferSyntaxInfo is what a private transfer syntax means to a reader and
// writer: its name, whether its pixel data is encapsulated, and how a dataset
// stored under it is encoded.
type TransferSyntaxInfo struct {
	Name           string
	IsCompressed   bool
	IsImplicitVR   bool
	IsLittleEndian bool
}

var (
	transferSyntaxMu sync.RWMutex
	privateSyntaxes  = map[UID]TransferSyntaxInfo{}
)

// RegisterTransferSyntax teaches the package a private transfer syntax at run
// time, for a UID the PS3.6 dictionary does not know.
//
// Registration is process-global and intended to happen once, before any read
// or write that uses the syntax. A registered UID behaves like a standard one
// for [UID.IsTransferSyntax], [UID.IsCompressed], [UID.IsImplicitVR],
// [UID.IsLittleEndian], [UID.Name], [UID.Type] and [Lookup].
//
// Only the encoding facts are registered; there is no codec hook. Pixel data
// under a compressed private syntax is still refused by the pixel decoders,
// which have no codec for it.
//
// A UID that is already in the dictionary is refused, so the authoritative
// entries cannot be silently redefined. Registering the same private UID
// again replaces what was recorded.
func RegisterTransferSyntax(u UID, info TransferSyntaxInfo) error {
	if err := Validate(string(u)); err != nil {
		return fmt.Errorf("uid: %w", err)
	}
	if info.Name == "" {
		return fmt.Errorf("uid: a transfer syntax needs a name")
	}
	if _, ok := u.entry(); ok {
		return fmt.Errorf("uid: %s is already in the UID dictionary; RegisterTransferSyntax is for private transfer syntaxes", u)
	}

	transferSyntaxMu.Lock()
	privateSyntaxes[u] = info
	transferSyntaxMu.Unlock()
	return nil
}

func registeredTransferSyntax(u UID) (TransferSyntaxInfo, bool) {
	transferSyntaxMu.RLock()
	info, ok := privateSyntaxes[u]
	transferSyntaxMu.RUnlock()
	return info, ok
}
