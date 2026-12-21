//go:build !linux

package netroute

import (
	"context"
	"net"
)

// DialContext falls back to a plain dial on non-Linux systems.
func DialContext(ctx context.Context, base *net.Dialer, _ Route, network, addr string) (net.Conn, error) {
	return base.DialContext(ctx, network, addr)
}
