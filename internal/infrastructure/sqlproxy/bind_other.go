//go:build !linux

package sqlproxy

import (
	"errors"
	"syscall"
)

var errBindUnsupported = errors.New("binding a listener to an interface is only supported on Linux")

// bindToInterface fails a listener that asks for an interface: only Linux can restrict it to
// one, and a listener that would be open on every interface instead must not start.
func bindToInterface(name string) func(network, address string, conn syscall.RawConn) error {
	if name == "" {
		return nil
	}
	return func(_, _ string, _ syscall.RawConn) error { return errBindUnsupported }
}
