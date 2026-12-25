package tls

import (
	"context"
	"crypto/tls"
	"time"
)

// Handshake runs the TLS handshake of conn within timeout; 0 means 30 seconds.
func Handshake(ctx context.Context, conn *tls.Conn, timeout time.Duration) error {
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return conn.HandshakeContext(ctx)
}
