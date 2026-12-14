//go:build !windows && !linux

package executor

import (
	"context"
	"encoding/json"
	"errors"
)

// computer.act is Windows-only for now. The capability is not advertised on
// other platforms (see Caps), but a direct executor invocation still gets the
// contract's explicit "unsupported platform" error instead of the generic
// ErrCapNotSupported.
func computerAct(_ context.Context, _ json.RawMessage) (any, error) {
	return nil, errors.New("unsupported platform")
}
