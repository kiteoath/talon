//go:build !windows && !linux

package executor

import (
	"encoding/json"
	"errors"
)

// notify is Windows-only. The capability is not advertised on other platforms
// (see Caps), but a direct executor invocation still gets the contract's
// explicit "unsupported platform" error instead of the generic
// ErrCapNotSupported.
func notify(_ json.RawMessage) (any, error) {
	return nil, errors.New("unsupported platform")
}
