// Package peer names the process at the other end of a Unix socket, as
// the OS says it, for Incant's approval of its clients.
package peer

import "errors"

// ErrUnsupported is a platform whose peers are not read yet.
var ErrUnsupported = errors.New("this platform's client identity is not read yet, so no client is approved")
