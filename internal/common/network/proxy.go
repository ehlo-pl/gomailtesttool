package network

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"golang.org/x/net/proxy"
)

// defaultDialTimeout applies when the caller sets no timeout.
const defaultDialTimeout = 30 * time.Second

// Dial opens a TCP connection to address ("host:port"), through the proxy of
// proxyURL if it is not empty: http and https proxies are asked for a tunnel
// with CONNECT, socks5 proxies resolve the host name themselves. timeout
// limits the whole setup. Errors never contain the proxy password.
func Dial(ctx context.Context, address, proxyURL string, timeout time.Duration) (net.Conn, error) {
	if timeout <= 0 {
		timeout = defaultDialTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	dialer := &net.Dialer{}
	if proxyURL == "" {
		return dialer.DialContext(ctx, "tcp", address)
	}

	u, err := url.Parse(proxyURL)
	if err != nil {
		return nil, errors.New("invalid proxy URL") // err would repeat the URL
	}
	defaultPort := map[string]string{"http": "80", "https": "443", "socks5": "1080"}[strings.ToLower(u.Scheme)]
	if defaultPort == "" {
		return nil, fmt.Errorf("unsupported proxy scheme %q", u.Scheme)
	}
	port := u.Port()
	if port == "" {
		port = defaultPort
	}
	proxyAddress := net.JoinHostPort(u.Hostname(), port)

	if strings.EqualFold(u.Scheme, "socks5") {
		var auth *proxy.Auth
		if u.User != nil {
			password, _ := u.User.Password()
			auth = &proxy.Auth{User: u.User.Username(), Password: password}
		}
		socks, err := proxy.SOCKS5("tcp", proxyAddress, auth, dialer)
		if err != nil {
			return nil, proxyError(proxyAddress, err)
		}
		conn, err := socks.(proxy.ContextDialer).DialContext(ctx, "tcp", address)
		if err != nil {
			return nil, proxyError(proxyAddress, err)
		}
		return conn, nil
	}

	conn, err := dialer.DialContext(ctx, "tcp", proxyAddress)
	if err != nil {
		return nil, proxyError(proxyAddress, err)
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	tunnel, err := connectTunnel(ctx, conn, u, address)
	if !stop() && err == nil {
		err = ctx.Err()
	}
	if err != nil {
		_ = conn.Close()
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return nil, proxyError(proxyAddress, err)
	}
	return tunnel, nil
}

// proxyError marks a failure as one of the connection, like net/http does.
func proxyError(address string, err error) error {
	var refused *refusedError
	if errors.As(err, &refused) {
		return fmt.Errorf("proxy %s: %w", address, err)
	}
	return fmt.Errorf("proxy %s: %w", address, &net.OpError{Op: "proxyconnect", Net: "tcp", Err: err})
}

// refusedError is the proxy's answer that it does not open this tunnel, which
// trying again does not change.
type refusedError struct{ status string }

func (e *refusedError) Error() string { return "connection refused by the proxy: " + e.status }

func connectTunnel(ctx context.Context, conn net.Conn, u *url.URL, address string) (net.Conn, error) {
	if strings.EqualFold(u.Scheme, "https") {
		secure := tls.Client(conn, &tls.Config{ServerName: u.Hostname(), MinVersion: tls.VersionTLS12})
		if err := secure.HandshakeContext(ctx); err != nil {
			return nil, err
		}
		conn = secure
	}
	request := &http.Request{Method: http.MethodConnect, URL: &url.URL{Opaque: address}, Host: address, Header: http.Header{}}
	if u.User != nil {
		password, _ := u.User.Password()
		request.Header.Set("Proxy-Authorization",
			"Basic "+base64.StdEncoding.EncodeToString([]byte(u.User.Username()+":"+password)))
	}
	if err := request.Write(conn); err != nil {
		return nil, err
	}
	reader := bufio.NewReader(conn)
	response, err := http.ReadResponse(reader, request)
	if err != nil {
		return nil, err
	}
	switch {
	case response.StatusCode == http.StatusOK:
		// A mail server speaks first, so its greeting may already be buffered.
		return &bufferedConn{Conn: conn, reader: reader}, nil
	case response.StatusCode >= 500:
		return nil, fmt.Errorf("the proxy could not connect: %s", response.Status)
	}
	return nil, &refusedError{response.Status}
}

// bufferedConn reads what is left in reader before reading from Conn.
type bufferedConn struct {
	net.Conn
	reader *bufio.Reader
}

func (c *bufferedConn) Read(p []byte) (int, error) { return c.reader.Read(p) }
