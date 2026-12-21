//go:build linux

package netroute

import (
	"context"
	"net"
	"syscall"
)

// DialContext dials network/addr applying per-socket SO_MARK or SO_BINDTODEVICE
// according to route. No global routing rules or tables are modified.
func DialContext(ctx context.Context, base *net.Dialer, route Route, network, addr string) (net.Conn, error) {
	d := *base
	if route.Kind == "fwmark" || route.Kind == "interface" {
		d.Control = func(_, _ string, c syscall.RawConn) error {
			var sockErr error
			if err := c.Control(func(fd uintptr) {
				switch route.Kind {
				case "fwmark":
					sockErr = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_MARK, int(route.Mark))
				case "interface":
					sockErr = syscall.BindToDevice(int(fd), route.Interface)
				}
			}); err != nil {
				return err
			}
			return sockErr
		}
	}
	return d.DialContext(ctx, network, addr)
}
