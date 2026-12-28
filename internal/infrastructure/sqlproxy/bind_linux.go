//go:build linux

package sqlproxy

import (
	"fmt"
	"syscall"
)

// bindToInterface returns the Control function of a listener that binds its socket to a network
// interface, which the kernel then lets receive only what arrives through it. It needs no
// privilege on Linux 5.7 and later. It is nil for no interface.
func bindToInterface(name string) func(network, address string, conn syscall.RawConn) error {
	if name == "" {
		return nil
	}
	return func(_, _ string, conn syscall.RawConn) error {
		var bindErr error
		if err := conn.Control(func(fd uintptr) {
			bindErr = syscall.SetsockoptString(int(fd), syscall.SOL_SOCKET, syscall.SO_BINDTODEVICE, name)
		}); err != nil {
			return err
		}
		if bindErr != nil {
			return fmt.Errorf("bind to interface %s: %w", name, bindErr)
		}
		return nil
	}
}
