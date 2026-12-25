package pop3

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/ehlo-pl/gomailtesttool/internal/common/network"
	"github.com/ehlo-pl/gomailtesttool/internal/common/ratelimit"
	tlsutil "github.com/ehlo-pl/gomailtesttool/internal/common/tls"
	"github.com/ehlo-pl/gomailtesttool/internal/pop3/protocol"
)

// POP3Client wraps a POP3 connection with additional functionality.
type POP3Client struct {
	conn     net.Conn
	reader   *bufio.Reader
	host     string
	port     int
	config   *Config
	greeting string
	caps     *protocol.Capabilities
	limiter  *ratelimit.Limiter
	tlsState *tls.ConnectionState
}

// insecureAuthNote explains the --no-starttls troubleshooting opt-in.
const insecureAuthNote = "--no-starttls authenticates without TLS; this is for troubleshooting only"

// enableSTLSForAuth turns STLS on before a login unless the session is
// already implicit TLS or the operator passed --no-starttls. It reports
// whether that opt-in is in use so the caller can warn.
func enableSTLSForAuth(config *Config) (plain bool) {
	if config.POP3S || config.StartTLS {
		return false
	}
	if config.NoStartTLS {
		return config.Password != "" || config.AccessToken != ""
	}
	config.StartTLS = true
	return false
}

// NewPOP3Client creates a new POP3 client.
func NewPOP3Client(config *Config) *POP3Client {
	var limiter *ratelimit.Limiter
	if config.RateLimit > 0 {
		limiter = ratelimit.New(config.RateLimit)
	}

	return &POP3Client{
		host:    config.Host,
		port:    config.Port,
		config:  config,
		limiter: limiter,
	}
}

// Connect establishes a connection to the POP3 server.
func (c *POP3Client) Connect(ctx context.Context) error {
	if c.limiter != nil {
		if err := c.limiter.Wait(ctx); err != nil {
			return fmt.Errorf("rate limit wait: %w", err)
		}
	}

	// Determine connection address (override or default to host)
	connectHost := c.host
	if c.config.ConnectAddress != "" {
		connectHost = c.config.ConnectAddress
	}

	// Resolve to a specific address family if --ipv4/--ipv6 was requested
	connectHost, err := network.ResolveForDial(ctx, connectHost, c.config.IPv4Only, c.config.IPv6Only)
	if err != nil {
		return err
	}
	address := net.JoinHostPort(connectHost, fmt.Sprintf("%d", c.port))

	conn, err := network.Dial(ctx, address, c.config.ProxyURL, c.config.Timeout)
	if err != nil {
		if c.config.POP3S {
			return fmt.Errorf("POP3S connection failed: %w", err)
		}
		return fmt.Errorf("connection failed: %w", err)
	}

	if c.config.POP3S {
		// Implicit TLS (POP3S)
		tlsConn := tls.Client(conn, &tls.Config{
			ServerName:         c.host,
			InsecureSkipVerify: c.config.SkipVerify,
			MinVersion:         tlsutil.ParseTLSVersion(c.config.TLSVersion),
		})
		if err := tlsutil.Handshake(ctx, tlsConn, c.config.Timeout); err != nil {
			_ = conn.Close()
			return fmt.Errorf("POP3S connection failed: %w", err)
		}
		state := tlsConn.ConnectionState()
		c.tlsState = &state
		conn = tlsConn
	}

	c.conn = conn
	c.reader = bufio.NewReader(conn)

	// Read server greeting
	resp, err := protocol.ReadResponse(c.reader)
	if err != nil {
		_ = c.conn.Close()
		return fmt.Errorf("failed to read greeting: %w", err)
	}
	if !resp.Success {
		_ = c.conn.Close()
		return fmt.Errorf("server rejected connection: %s", resp.Message)
	}
	c.greeting = resp.Message

	return nil
}

// GetGreeting returns the server greeting.
func (c *POP3Client) GetGreeting() string {
	return c.greeting
}

// GetTLSState returns the TLS connection state (if TLS is active).
func (c *POP3Client) GetTLSState() *tls.ConnectionState {
	return c.tlsState
}

// StartTLS upgrades the connection to TLS using STLS command.
func (c *POP3Client) StartTLS(tlsConfig *tls.Config) error {
	if c.limiter != nil {
		ctx := context.Background()
		if err := c.limiter.Wait(ctx); err != nil {
			return fmt.Errorf("rate limit wait: %w", err)
		}
	}

	// Send STLS command
	if _, err := c.conn.Write([]byte(protocol.STLS())); err != nil {
		return fmt.Errorf("failed to send STLS: %w", err)
	}

	resp, err := protocol.ReadResponse(c.reader)
	if err != nil {
		return fmt.Errorf("failed to read STLS response: %w", err)
	}
	if !resp.Success {
		return fmt.Errorf("STLS failed: %s", resp.Message)
	}

	// Upgrade to TLS
	if tlsConfig == nil {
		tlsConfig = &tls.Config{
			ServerName:         c.host,
			InsecureSkipVerify: c.config.SkipVerify,
			MinVersion:         tlsutil.ParseTLSVersion(c.config.TLSVersion),
		}
	}

	tlsConn := tls.Client(c.conn, tlsConfig)
	if err := tlsConn.Handshake(); err != nil {
		return fmt.Errorf("TLS handshake failed: %w", err)
	}

	c.conn = tlsConn
	c.reader = bufio.NewReader(tlsConn)
	state := tlsConn.ConnectionState()
	c.tlsState = &state

	return nil
}

// Capabilities retrieves server capabilities using CAPA command.
func (c *POP3Client) Capabilities(ctx context.Context) (*protocol.Capabilities, error) {
	if c.limiter != nil {
		if err := c.limiter.Wait(ctx); err != nil {
			return nil, fmt.Errorf("rate limit wait: %w", err)
		}
	}

	if _, err := c.conn.Write([]byte(protocol.CAPA())); err != nil {
		return nil, fmt.Errorf("failed to send CAPA: %w", err)
	}

	resp, err := protocol.ReadMultilineResponse(c.reader)
	if err != nil {
		return nil, fmt.Errorf("failed to read CAPA response: %w", err)
	}
	if !resp.Success {
		// CAPA not supported, return empty capabilities
		c.caps = protocol.NewCapabilities(nil)
		return c.caps, nil
	}

	c.caps = protocol.NewCapabilities(resp.Lines)
	return c.caps, nil
}

// GetCapabilities returns cached capabilities or fetches them.
func (c *POP3Client) GetCapabilities() *protocol.Capabilities {
	return c.caps
}

// Auth authenticates with the server using the specified method.
func (c *POP3Client) Auth(ctx context.Context, username, password, accessToken string) error {
	if c.limiter != nil {
		if err := c.limiter.Wait(ctx); err != nil {
			return fmt.Errorf("rate limit wait: %w", err)
		}
	}

	method := c.config.AuthMethod

	// Auto-select auth method
	if strings.EqualFold(method, "auto") {
		if accessToken != "" && c.caps != nil && c.caps.SupportsXOAUTH2() {
			method = "XOAUTH2"
		} else if c.caps != nil && c.caps.SupportsUSER() {
			method = "USER"
		} else {
			method = "USER" // Fallback
		}
	}

	switch strings.ToUpper(method) {
	case "XOAUTH2":
		return c.authXOAUTH2(username, accessToken)
	case "APOP":
		return c.authAPOP(username, password)
	case "USER", "":
		return c.authUSER(username, password)
	default:
		return fmt.Errorf("unsupported auth method: %s", method)
	}
}

// authUSER performs USER/PASS authentication.
func (c *POP3Client) authUSER(username, password string) error {
	// Send USER command
	if _, err := c.conn.Write([]byte(protocol.USER(username))); err != nil {
		return fmt.Errorf("failed to send USER: %w", err)
	}

	resp, err := protocol.ReadResponse(c.reader)
	if err != nil {
		return fmt.Errorf("failed to read USER response: %w", err)
	}
	if !resp.Success {
		return fmt.Errorf("USER failed: %s", resp.Message)
	}

	// Send PASS command
	if _, err := c.conn.Write([]byte(protocol.PASS(password))); err != nil {
		return fmt.Errorf("failed to send PASS: %w", err)
	}

	resp, err = protocol.ReadResponse(c.reader)
	if err != nil {
		return fmt.Errorf("failed to read PASS response: %w", err)
	}
	if !resp.Success {
		return fmt.Errorf("PASS failed: %s", resp.Message)
	}

	return nil
}

// authAPOP performs APOP authentication.
func (c *POP3Client) authAPOP(username, password string) error {
	return fmt.Errorf("APOP authentication is disabled: protocol requires insecure MD5 challenge-response; use USER/PASS over TLS")
}

// authXOAUTH2 performs XOAUTH2 authentication.
func (c *POP3Client) authXOAUTH2(username, accessToken string) error {
	// Build XOAUTH2 token
	token := protocol.XOAUTH2Token(username, accessToken)
	encoded := base64.StdEncoding.EncodeToString([]byte(token))

	// Send AUTH XOAUTH2 command
	if _, err := c.conn.Write([]byte(protocol.AUTH("XOAUTH2", encoded))); err != nil {
		return fmt.Errorf("failed to send AUTH XOAUTH2: %w", err)
	}

	resp, err := protocol.ReadResponse(c.reader)
	if err != nil {
		return fmt.Errorf("failed to read AUTH response: %w", err)
	}
	if resp.Continuation {
		// A refused token: the server sends the reason as a challenge and its
		// final reply only after an empty answer.
		reason := resp.Message
		if decoded, err := base64.StdEncoding.DecodeString(reason); err == nil {
			reason = string(decoded)
		}
		if _, err := c.conn.Write([]byte("\r\n")); err != nil {
			return fmt.Errorf("XOAUTH2 authentication failed: %q", reason)
		}
		if resp, err = protocol.ReadResponse(c.reader); err != nil {
			return fmt.Errorf("XOAUTH2 authentication failed: %q", reason)
		}
		if !resp.Success {
			return fmt.Errorf("XOAUTH2 authentication failed: %s (%q)", resp.Message, reason)
		}
	}
	if !resp.Success {
		return fmt.Errorf("XOAUTH2 authentication failed: %s", resp.Message)
	}

	return nil
}

// Stat returns mailbox statistics.
func (c *POP3Client) Stat(ctx context.Context) (count int, size int64, err error) {
	if c.limiter != nil {
		if err := c.limiter.Wait(ctx); err != nil {
			return 0, 0, fmt.Errorf("rate limit wait: %w", err)
		}
	}

	if _, err := c.conn.Write([]byte(protocol.STAT())); err != nil {
		return 0, 0, fmt.Errorf("failed to send STAT: %w", err)
	}

	resp, err := protocol.ReadResponse(c.reader)
	if err != nil {
		return 0, 0, fmt.Errorf("failed to read STAT response: %w", err)
	}

	return protocol.ParseStatResponse(resp)
}

// List returns information about all messages.
func (c *POP3Client) List(ctx context.Context) ([]protocol.MessageInfo, error) {
	if c.limiter != nil {
		if err := c.limiter.Wait(ctx); err != nil {
			return nil, fmt.Errorf("rate limit wait: %w", err)
		}
	}

	if _, err := c.conn.Write([]byte(protocol.LIST(0))); err != nil {
		return nil, fmt.Errorf("failed to send LIST: %w", err)
	}

	resp, err := protocol.ReadMultilineResponse(c.reader)
	if err != nil {
		return nil, fmt.Errorf("failed to read LIST response: %w", err)
	}

	return protocol.ParseListResponse(resp)
}

// UIDL returns unique IDs for all messages.
func (c *POP3Client) UIDL(ctx context.Context) ([]protocol.MessageInfo, error) {
	if c.limiter != nil {
		if err := c.limiter.Wait(ctx); err != nil {
			return nil, fmt.Errorf("rate limit wait: %w", err)
		}
	}

	if _, err := c.conn.Write([]byte(protocol.UIDL(0))); err != nil {
		return nil, fmt.Errorf("failed to send UIDL: %w", err)
	}

	resp, err := protocol.ReadMultilineResponse(c.reader)
	if err != nil {
		return nil, fmt.Errorf("failed to read UIDL response: %w", err)
	}

	return protocol.ParseUIDLResponse(resp)
}

// Top retrieves the headers and the first `lines` lines of the body for the
// given message number. Pass lines=0 to retrieve only the headers.
func (c *POP3Client) Top(ctx context.Context, msgNum, lines int) ([]byte, error) {
	if c.limiter != nil {
		if err := c.limiter.Wait(ctx); err != nil {
			return nil, fmt.Errorf("rate limit wait: %w", err)
		}
	}

	if _, err := c.conn.Write([]byte(protocol.TOP(msgNum, lines))); err != nil {
		return nil, fmt.Errorf("failed to send TOP: %w", err)
	}

	resp, err := protocol.ReadMultilineResponse(c.reader)
	if err != nil {
		return nil, fmt.Errorf("failed to read TOP response: %w", err)
	}
	if !resp.Success {
		return nil, fmt.Errorf("TOP failed: %s", resp.Message)
	}

	return []byte(strings.Join(resp.Lines, "\r\n")), nil
}

// Retr retrieves the full content of the given message number.
func (c *POP3Client) Retr(ctx context.Context, msgNum int) ([]byte, error) {
	if c.limiter != nil {
		if err := c.limiter.Wait(ctx); err != nil {
			return nil, fmt.Errorf("rate limit wait: %w", err)
		}
	}

	if _, err := c.conn.Write([]byte(protocol.RETR(msgNum))); err != nil {
		return nil, fmt.Errorf("failed to send RETR: %w", err)
	}

	resp, err := protocol.ReadMultilineResponse(c.reader)
	if err != nil {
		return nil, fmt.Errorf("failed to read RETR response: %w", err)
	}
	if !resp.Success {
		return nil, fmt.Errorf("RETR failed: %s", resp.Message)
	}

	return []byte(strings.Join(resp.Lines, "\r\n")), nil
}

// Delete marks a message for deletion, which POP3 commits on a successful QUIT.
func (c *POP3Client) Delete(ctx context.Context, msgNum int) error {
	if c.limiter != nil {
		if err := c.limiter.Wait(ctx); err != nil {
			return fmt.Errorf("rate limit wait: %w", err)
		}
	}
	if _, err := c.conn.Write([]byte(protocol.DELE(msgNum))); err != nil {
		return fmt.Errorf("failed to send DELE: %w", err)
	}
	resp, err := protocol.ReadResponse(c.reader)
	if err != nil {
		return fmt.Errorf("failed to read DELE response: %w", err)
	}
	if !resp.Success {
		return fmt.Errorf("DELE failed: %s", resp.Message)
	}
	return nil
}

// Quit sends the QUIT command and closes the connection.
func (c *POP3Client) Quit() error {
	if c.conn == nil {
		return nil
	}

	_, writeErr := c.conn.Write([]byte(protocol.QUIT()))
	_ = c.conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	resp, readErr := protocol.ReadResponse(c.reader)
	closeErr := c.conn.Close()
	if writeErr != nil {
		return fmt.Errorf("failed to send QUIT: %w", writeErr)
	}
	if readErr != nil {
		return fmt.Errorf("failed to read QUIT response: %w", readErr)
	}
	if !resp.Success {
		return fmt.Errorf("QUIT failed: %s", resp.Message)
	}
	return closeErr
}

// Close closes the connection without sending QUIT.
func (c *POP3Client) Close() error {
	if c.conn != nil {
		return c.conn.Close()
	}
	return nil
}
