package smtp

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/smtp"
	"net/textproto"
	"strings"
	"time"

	"github.com/Azure/go-ntlmssp"
	"github.com/ehlo-pl/gomailtesttool/internal/common/network"
	"github.com/ehlo-pl/gomailtesttool/internal/common/ratelimit"
	tlsutil "github.com/ehlo-pl/gomailtesttool/internal/common/tls"
	"github.com/ehlo-pl/gomailtesttool/internal/smtp/protocol"
	krb5client "github.com/jcmturner/gokrb5/v8/client"
	krb5config "github.com/jcmturner/gokrb5/v8/config"
	"github.com/jcmturner/gokrb5/v8/gssapi"
	"github.com/jcmturner/gokrb5/v8/spnego"
	"github.com/jcmturner/gokrb5/v8/types"
)

// SMTPClient wraps SMTP connection with enhanced diagnostics.
type SMTPClient struct {
	conn         net.Conn
	netConn      net.Conn // TCP connection below conn
	reader       *bufio.Reader
	host         string
	port         int
	config       *Config
	banner       string
	capabilities protocol.Capabilities
	limiter      *ratelimit.Limiter
	smtpClient   *smtp.Client         // Reusable stdlib client after STARTTLS or SMTPS
	heloName     string               // name given to the last EHLO call
	heloDone     bool                 // smtpClient has sent its own EHLO
	tlsState     *tls.ConnectionState // Stored TLS state for SMTPS connections
	ctx          context.Context      // Context for cancellation propagation
}

// debugLogCommand logs an SMTP command being sent to the server.
func (c *SMTPClient) debugLogCommand(command string) {
	if c.config != nil && c.config.VerboseMode {
		// Remove trailing CRLF for display
		cmd := strings.TrimRight(command, "\r\n")
		fmt.Printf(">>> %s\n", cmd)
	}
}

// debugLogResponse logs an SMTP response received from the server.
func (c *SMTPClient) debugLogResponse(resp *protocol.SMTPResponse) {
	if c.config != nil && c.config.VerboseMode && resp != nil {
		if len(resp.Lines) == 1 {
			fmt.Printf("<<< %d %s\n", resp.Code, resp.Message)
		} else {
			// Multiline response
			for i, line := range resp.Lines {
				if i < len(resp.Lines)-1 {
					fmt.Printf("<<< %d-%s\n", resp.Code, line)
				} else {
					fmt.Printf("<<< %d %s\n", resp.Code, line)
				}
			}
		}
	}
}

// debugLogMessage logs a debug message.
func (c *SMTPClient) debugLogMessage(message string) {
	if c.config != nil && c.config.VerboseMode {
		fmt.Printf("... %s\n", message)
	}
}

// NewSMTPClient creates a new SMTP client.
func NewSMTPClient(host string, port int, config *Config) *SMTPClient {
	return &SMTPClient{
		host:    host,
		port:    port,
		config:  config,
		limiter: ratelimit.New(config.RateLimit),
	}
}

// Connect establishes a TCP connection and reads the banner.
// For SMTPS mode, performs immediate TLS handshake before reading banner.
func (c *SMTPClient) Connect(ctx context.Context) error {
	// Apply rate limiting
	if err := c.limiter.Wait(ctx); err != nil {
		return fmt.Errorf("rate limit wait failed: %w", err)
	}

	// If --use-mx is set, treat c.host as a domain and connect to its MX
	// record instead. The resolved MX hostname also becomes the SNI/TLS
	// ServerName, since that's the certificate the MX server will present.
	if c.config.UseMX {
		mxHost, err := network.LookupMX(ctx, c.host)
		if err != nil {
			return fmt.Errorf("MX lookup failed: %w", err)
		}
		c.debugLogMessage(fmt.Sprintf("Using MX record %s for domain %s", mxHost, c.host))
		c.host = mxHost
	}

	// Determine connection address (override or default to host)
	connectHost := c.host
	if c.config.ConnectAddress != "" {
		connectHost = c.config.ConnectAddress
		c.debugLogMessage(fmt.Sprintf("Using override connection address: %s (SNI will use: %s)", connectHost, c.host))
	}

	// Resolve to a specific address family if --ipv4/--ipv6 was requested
	connectHost, err := network.ResolveForDial(ctx, connectHost, c.config.IPv4Only, c.config.IPv6Only)
	if err != nil {
		return err
	}
	addr := net.JoinHostPort(connectHost, fmt.Sprintf("%d", c.port))

	conn, err := network.Dial(ctx, addr, c.config.ProxyURL, c.config.Timeout)
	if err != nil {
		return fmt.Errorf("failed to connect: %w", err)
	}

	netConn := conn

	// SMTPS mode: perform immediate TLS handshake before any SMTP protocol
	if c.config.SMTPS {
		c.debugLogMessage("SMTPS mode: Performing immediate TLS handshake...")

		tlsVersion := tlsutil.ParseTLSVersion(c.config.TLSVersion)
		tlsConfig := &tls.Config{
			ServerName:         c.host,
			InsecureSkipVerify: c.config.SkipVerify,
			MinVersion:         tlsVersion,
			MaxVersion:         tlsVersion, // Force exact TLS version
		}

		tlsConn := tls.Client(conn, tlsConfig)
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			// Close the underlying connection; log any close error in verbose mode
			// but return the TLS error as it's more relevant for diagnostics
			if closeErr := conn.Close(); closeErr != nil {
				c.debugLogMessage(fmt.Sprintf("Warning: close error after TLS failure: %v", closeErr))
			}
			return fmt.Errorf("SMTPS TLS handshake failed: %w", err)
		}

		c.debugLogMessage("SMTPS TLS handshake completed successfully")

		conn = tlsConn
		state := tlsConn.ConnectionState()
		c.tlsState = &state

		// Create smtp.Client for later Auth/SendMail operations
		wrapper := &connWrapper{reader: bufio.NewReader(conn), conn: conn}
		c.smtpClient = &smtp.Client{Text: textproto.NewConn(wrapper)}
	}

	c.conn = conn
	c.netConn = netConn
	c.reader = bufio.NewReader(conn)

	// Read banner (220 response) with timeout
	resp, err := protocol.ReadResponseWithTimeout(c.conn, c.reader, protocol.DefaultResponseTimeout)
	if err != nil {
		_ = c.conn.Close()
		return fmt.Errorf("failed to read banner: %w", err)
	}

	// Log banner response in debug mode
	c.debugLogResponse(resp)

	if !resp.IsSuccess() {
		_ = c.conn.Close()
		return fmt.Errorf("unexpected banner response: %w", &textproto.Error{Code: resp.Code, Msg: resp.Message})
	}

	c.banner = resp.Message

	// Store context for use in subsequent operations
	c.ctx = ctx

	return nil
}

// EHLO sends EHLO command and parses capabilities.
func (c *SMTPClient) EHLO(hostname string) (protocol.Capabilities, error) {
	// Apply rate limiting using stored context
	ctx := c.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	if err := c.limiter.Wait(ctx); err != nil {
		return nil, fmt.Errorf("rate limit wait failed: %w", err)
	}

	c.heloName = hostname

	// Send EHLO command
	cmd := protocol.EHLO(hostname)
	c.debugLogCommand(cmd)
	if _, err := c.conn.Write([]byte(cmd)); err != nil {
		return nil, fmt.Errorf("failed to send EHLO: %w", err)
	}

	// Read response with timeout
	resp, err := protocol.ReadResponseWithTimeout(c.conn, c.reader, protocol.DefaultResponseTimeout)
	if err != nil {
		return nil, fmt.Errorf("failed to read EHLO response: %w", err)
	}

	c.debugLogResponse(resp)

	if !resp.IsSuccess() {
		return nil, fmt.Errorf("EHLO failed: %w", &textproto.Error{Code: resp.Code, Msg: resp.Message})
	}

	// Parse capabilities
	c.capabilities = protocol.ParseCapabilities(resp.Lines)

	return c.capabilities, nil
}

// StartTLS upgrades the connection to TLS.
func (c *SMTPClient) StartTLS(tlsConfig *tls.Config) (*tls.ConnectionState, error) {
	// Apply rate limiting using stored context
	ctx := c.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	if err := c.limiter.Wait(ctx); err != nil {
		return nil, fmt.Errorf("rate limit wait failed: %w", err)
	}

	// Send STARTTLS command
	cmd := protocol.STARTTLS()
	c.debugLogCommand(cmd)
	if _, err := c.conn.Write([]byte(cmd)); err != nil {
		return nil, fmt.Errorf("failed to send STARTTLS: %w", err)
	}

	// Read response (expect 220) with timeout
	resp, err := protocol.ReadResponseWithTimeout(c.conn, c.reader, protocol.DefaultResponseTimeout)
	if err != nil {
		return nil, fmt.Errorf("failed to read STARTTLS response: %w", err)
	}

	c.debugLogResponse(resp)

	if resp.Code != 220 {
		return nil, fmt.Errorf("STARTTLS failed: %w", &textproto.Error{Code: resp.Code, Msg: resp.Message})
	}

	// Perform TLS handshake
	c.debugLogMessage("Performing TLS handshake...")
	tlsConn := tls.Client(c.conn, tlsConfig)
	if err := tlsConn.HandshakeContext(ctx); err != nil {
		return nil, fmt.Errorf("TLS handshake failed: %w", err)
	}

	c.debugLogMessage("TLS handshake completed successfully")

	// Update connection and reader
	c.conn = tlsConn
	c.reader = bufio.NewReader(tlsConn)

	// Create a reusable stdlib smtp.Client for Auth and SendMail
	// We do this here to avoid creating multiple clients with conflicting buffered readers
	wrapper := &connWrapper{
		reader: c.reader,
		conn:   c.conn,
	}
	c.smtpClient = &smtp.Client{Text: textproto.NewConn(wrapper)}

	// Get connection state and store it
	state := tlsConn.ConnectionState()
	c.tlsState = &state

	return &state, nil
}

// replyTimeout limits one read or write during AUTH and the mail transaction,
// so a server that stops answering cannot block the caller forever. It is long
// because a server may scan the content before it confirms the message.
const replyTimeout = 5 * time.Minute

// abortOnDone closes the connection when ctx ends, which interrupts a read or
// write in progress. The returned function ends the watch.
func (c *SMTPClient) abortOnDone(ctx context.Context) func() bool {
	conn := c.netConn
	return context.AfterFunc(ctx, func() { _ = conn.Close() })
}

// connWrapper wraps our existing buffered reader and connection into an io.ReadWriteCloser
// This allows us to reuse the existing buffer while creating a proper textproto.Conn
type connWrapper struct {
	reader *bufio.Reader
	conn   net.Conn
}

func (cw *connWrapper) Read(p []byte) (n int, err error) {
	_ = cw.conn.SetReadDeadline(time.Now().Add(replyTimeout))
	return cw.reader.Read(p)
}

func (cw *connWrapper) Write(p []byte) (n int, err error) {
	_ = cw.conn.SetWriteDeadline(time.Now().Add(replyTimeout))
	return cw.conn.Write(p)
}

func (cw *connWrapper) Close() error {
	return nil // Don't close the underlying connection, we'll manage it ourselves
}

// Auth performs SMTP authentication.
// For XOAUTH2, pass the OAuth2 access token in the accessToken parameter.
func (c *SMTPClient) Auth(username, password, accessToken string, mechanisms []string) error {
	// Apply rate limiting using stored context
	ctx := c.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	if err := c.limiter.Wait(ctx); err != nil {
		return fmt.Errorf("rate limit wait failed: %w", err)
	}

	// Determine which mechanism to use
	mechanism := selectAuthMechanism(mechanisms, c.capabilities.GetAuthMechanisms(), accessToken != "")
	if mechanism == "" {
		return fmt.Errorf("no compatible authentication mechanism found")
	}

	c.debugLogMessage(fmt.Sprintf("Starting authentication with mechanism: %s", mechanism))

	// Create appropriate auth
	var auth smtp.Auth
	switch mechanism {
	case "PLAIN":
		// Use our custom plainAuth instead of smtp.PlainAuth because
		// we manage TLS ourselves and smtp.PlainAuth would reject the
		// connection thinking it's unencrypted
		auth = &plainAuth{username, password}
	case "LOGIN":
		auth = &loginAuth{username: username, password: password}
	case "CRAM-MD5":
		auth = smtp.CRAMMD5Auth(username, password)
	case "XOAUTH2":
		auth = &xoauth2Auth{username, accessToken}
	case "OAUTHBEARER":
		auth = &oauthbearerAuth{username: username, accessToken: accessToken, host: c.host, port: c.port}
	case "NTLM":
		auth = &ntlmAuth{username: username, password: password}
	case "GSSAPI":
		auth = &gssapiAuth{
			username:   username,
			password:   password,
			realm:      c.config.Realm,
			kdcAddress: c.config.KDCAddress,
			target:     c.host,
		}
	default:
		return fmt.Errorf("unsupported authentication mechanism: %s", mechanism)
	}

	// Use the reusable smtp.Client created after STARTTLS
	// If not available (no STARTTLS), create one now
	if c.smtpClient == nil {
		wrapper := &connWrapper{
			reader: c.reader,
			conn:   c.conn,
		}
		c.smtpClient = &smtp.Client{Text: textproto.NewConn(wrapper)}
	}

	c.debugLogMessage(fmt.Sprintf(">>> AUTH %s (credentials exchanged via SASL)", mechanism))

	// Call Hello to initialize the client state properly
	// This sends EHLO again, which is required by smtp.Client.Auth()
	helo := c.host
	if c.config.EHLOName != "" {
		helo = c.config.EHLOName
	}
	c.heloDone = true
	if err := c.smtpClient.Hello(helo); err != nil {
		c.debugLogMessage("<<< EHLO for auth failed")
		return fmt.Errorf("EHLO for auth failed: %w", err)
	}

	if err := c.smtpClient.Auth(answerAll{auth}); err != nil {
		c.debugLogMessage("<<< Authentication failed")
		return fmt.Errorf("authentication failed: %w", err)
	}

	c.debugLogMessage("<<< 235 Authentication successful")

	return nil
}

// notSentError is a lost connection before the server asked for the content, so
// the message was certainly not accepted.
type notSentError struct{ error }

func (e *notSentError) Unwrap() error { return e.error }

func notSent(format string, args ...any) error {
	err := fmt.Errorf(format, args...)
	var reply *textproto.Error
	if errors.As(err, &reply) { // a refusal, not a lost connection
		return err
	}
	return &notSentError{err}
}

// SendMail sends an email message. If the connection is lost before the content
// is sent, the error is a *notSentError.
func (c *SMTPClient) SendMail(from string, to []string, data []byte) (string, error) {
	// Apply rate limiting using stored context
	ctx := c.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	if err := c.limiter.Wait(ctx); err != nil {
		return "", fmt.Errorf("rate limit wait failed: %w", err)
	}

	// Use the reusable smtp.Client created after STARTTLS (or Auth)
	// If not available, create one now
	if c.smtpClient == nil {
		wrapper := &connWrapper{
			reader: c.reader,
			conn:   c.conn,
		}
		c.smtpClient = &smtp.Client{Text: textproto.NewConn(wrapper)}
	}
	smtpClient := c.smtpClient

	// Without this the stdlib client would greet with an empty name before
	// MAIL FROM when no authentication took place.
	if !c.heloDone && c.heloName != "" {
		c.heloDone = true
		if err := smtpClient.Hello(c.heloName); err != nil {
			return "", notSent("EHLO failed: %w", err)
		}
	}

	// MAIL FROM
	c.debugLogMessage(fmt.Sprintf(">>> MAIL FROM:<%s>", from))
	if err := smtpClient.Mail(from); err != nil {
		c.debugLogMessage(fmt.Sprintf("<<< MAIL FROM failed: %v", err))
		return "", notSent("MAIL FROM failed: %w", err)
	}
	c.debugLogMessage("<<< 250 Sender OK")

	// RCPT TO
	for _, recipient := range to {
		c.debugLogMessage(fmt.Sprintf(">>> RCPT TO:<%s>", recipient))
		if err := smtpClient.Rcpt(recipient); err != nil {
			c.debugLogMessage(fmt.Sprintf("<<< RCPT TO failed: %v", err))
			return "", notSent("RCPT TO failed for %s: %w", recipient, err)
		}
		c.debugLogMessage("<<< 250 Recipient OK")
	}

	// DATA
	c.debugLogMessage(">>> DATA")
	commandID, err := smtpClient.Text.Cmd("DATA")
	if err != nil {
		c.debugLogMessage(fmt.Sprintf("<<< DATA failed: %v", err))
		return "", notSent("DATA command failed: %w", err)
	}
	smtpClient.Text.StartResponse(commandID)
	_, _, err = smtpClient.Text.ReadResponse(354)
	smtpClient.Text.EndResponse(commandID)
	if err != nil {
		c.debugLogMessage(fmt.Sprintf("<<< DATA failed: %v", err))
		return "", notSent("DATA command failed: %w", err)
	}
	c.debugLogMessage("<<< 354 Start mail input; end with <CRLF>.<CRLF>")

	// Send message body
	if c.config.VerboseMode {
		// Show first few lines of message in debug mode
		lines := strings.Split(string(data), "\n")
		if len(lines) > 5 {
			c.debugLogMessage(fmt.Sprintf("... Sending message (%d bytes, %d lines):", len(data), len(lines)))
			for i := 0; i < 3; i++ {
				c.debugLogMessage(fmt.Sprintf("    %s", strings.TrimRight(lines[i], "\r")))
			}
			c.debugLogMessage("    ...")
		}
	}

	w := smtpClient.Text.DotWriter()
	if _, err := w.Write(data); err != nil {
		return "", fmt.Errorf("failed to write message: %w", err)
	}

	c.debugLogMessage(">>> . (end of message)")
	if err := w.Close(); err != nil {
		c.debugLogMessage(fmt.Sprintf("<<< Message send failed: %v", err))
		return "", fmt.Errorf("failed to close DATA: %w", err)
	}
	_, response, err := smtpClient.Text.ReadResponse(250)
	if err != nil {
		c.debugLogMessage(fmt.Sprintf("<<< Message send failed: %v", err))
		return "", fmt.Errorf("failed to close DATA: %w", err)
	}
	c.debugLogMessage(fmt.Sprintf("<<< 250 %s", response))

	return response, nil
}

// Close closes the connection.
func (c *SMTPClient) Close() error {
	if c.conn != nil {
		// Send QUIT
		cmd := protocol.QUIT()
		c.debugLogCommand(cmd)
		_, _ = c.conn.Write([]byte(cmd))
		// Note: We don't wait for the response as the connection is being closed
		c.debugLogMessage("<<< 221 Closing connection")
		return c.conn.Close()
	}
	return nil
}

// GetBanner returns the server banner.
func (c *SMTPClient) GetBanner() string {
	return c.banner
}

// GetHost returns the effective server hostname used for this connection —
// the resolved MX hostname if --use-mx was set, otherwise --host. This is
// the hostname that should be used for TLS SNI/certificate validation.
func (c *SMTPClient) GetHost() string {
	return c.host
}

// GetCapabilities returns the server capabilities.
func (c *SMTPClient) GetCapabilities() protocol.Capabilities {
	return c.capabilities
}

// IsEncrypted returns true if the connection is using TLS (either SMTPS or STARTTLS).
func (c *SMTPClient) IsEncrypted() bool {
	return c.tlsState != nil
}

// GetTLSState returns the stored TLS connection state (for SMTPS connections).
func (c *SMTPClient) GetTLSState() *tls.ConnectionState {
	return c.tlsState
}

// selectAuthMechanism selects the best authentication mechanism.
// If hasAccessToken is true, XOAUTH2 is preferred when available.
func selectAuthMechanism(requested []string, available []string, hasAccessToken bool) string {
	// If specific mechanism requested
	if len(requested) > 0 && requested[0] != "auto" {
		for _, req := range requested {
			for _, avail := range available {
				if strings.EqualFold(req, avail) {
					return strings.ToUpper(req)
				}
			}
		}
		return ""
	}

	// Auto-select: prefer XOAUTH2 if access token provided, otherwise prefer stronger mechanisms
	var preferenceOrder []string
	if hasAccessToken {
		preferenceOrder = []string{"XOAUTH2", "OAUTHBEARER", "GSSAPI", "CRAM-MD5", "NTLM", "PLAIN", "LOGIN"}
	} else {
		preferenceOrder = []string{"GSSAPI", "CRAM-MD5", "NTLM", "PLAIN", "LOGIN"}
	}

	for _, preferred := range preferenceOrder {
		for _, avail := range available {
			if strings.EqualFold(preferred, avail) {
				return preferred
			}
		}
	}

	return ""
}

// answerAll makes a challenge that the mechanism has no answer to an error. The
// stdlib client would otherwise end the exchange and report a success, although
// the server has not accepted the login.
type answerAll struct{ smtp.Auth }

func (a answerAll) Next(fromServer []byte, more bool) ([]byte, error) {
	resp, err := a.Auth.Next(fromServer, more)
	if err == nil && more && resp == nil {
		return nil, fmt.Errorf("unexpected challenge from the server: %q", fromServer)
	}
	return resp, err
}

// plainAuth implements PLAIN authentication without TLS requirement checks.
// We use this instead of smtp.PlainAuth because we manage TLS ourselves
// and the stdlib smtp.Client doesn't know we've already upgraded the connection.
type plainAuth struct {
	username string
	password string
}

func (a *plainAuth) Start(server *smtp.ServerInfo) (string, []byte, error) {
	// PLAIN auth sends: \0username\0password
	resp := []byte("\x00" + a.username + "\x00" + a.password)
	return "PLAIN", resp, nil
}

func (a *plainAuth) Next(fromServer []byte, more bool) ([]byte, error) {
	// PLAIN is a single-step authentication, no further responses needed
	return nil, nil
}

// loginAuth implements LOGIN authentication.
type loginAuth struct {
	username string
	password string
	step     int
}

func (a *loginAuth) Start(server *smtp.ServerInfo) (string, []byte, error) {
	return "LOGIN", nil, nil
}

func (a *loginAuth) Next(fromServer []byte, more bool) ([]byte, error) {
	if !more {
		return nil, nil
	}
	a.step++
	// Servers word the prompts differently, for example "User Name"; the order
	// is always the same.
	prompt := strings.ToLower(string(fromServer))
	switch {
	case strings.Contains(prompt, "user"):
		return []byte(a.username), nil
	case strings.Contains(prompt, "pass"), a.step == 2:
		return []byte(a.password), nil
	case a.step == 1:
		return []byte(a.username), nil
	}
	return nil, nil
}

// xoauth2Auth implements XOAUTH2 authentication (OAuth 2.0 bearer token).
// Token format: user=<email>\x01auth=Bearer <token>\x01\x01
type xoauth2Auth struct {
	username    string
	accessToken string
}

func (a *xoauth2Auth) Start(server *smtp.ServerInfo) (string, []byte, error) {
	// XOAUTH2 token format: "user=" + email + "\x01" + "auth=Bearer " + token + "\x01\x01"
	token := fmt.Sprintf("user=%s\x01auth=Bearer %s\x01\x01", a.username, a.accessToken)
	return "XOAUTH2", []byte(token), nil
}

func (a *xoauth2Auth) Next(fromServer []byte, more bool) ([]byte, error) {
	if more {
		// A refused token: the server sends the reason as a challenge and its
		// final reply only after an empty answer.
		return []byte{}, nil
	}
	return nil, nil
}

// oauthbearerAuth implements SASL OAUTHBEARER (RFC 7628). It carries an OAuth 2.0/2.1
// bearer access token (the SASL layer is identical for both OAuth versions; only token
// acquisition differs, which is out of scope here). Initial response (full form):
//
//	n,a=<user>,\x01host=<host>\x01port=<port>\x01auth=Bearer <token>\x01\x01
//
// The host/port and authzid are included for maximum server compatibility.
type oauthbearerAuth struct {
	username    string
	accessToken string
	host        string
	port        int
}

func (a *oauthbearerAuth) Start(_ *smtp.ServerInfo) (string, []byte, error) {
	resp := fmt.Sprintf("n,a=%s,\x01host=%s\x01port=%d\x01auth=Bearer %s\x01\x01",
		a.username, a.host, a.port, a.accessToken)
	return "OAUTHBEARER", []byte(resp), nil
}

func (a *oauthbearerAuth) Next(_ []byte, more bool) ([]byte, error) {
	// On failure the server sends a base64 JSON error as a continuation (more=true).
	// RFC 7628 §3.2.3 requires the client to send a single kvsep (\x01) dummy response so
	// the server can finish the exchange with a clean SASL failure instead of leaving the
	// state machine hanging. (XOAUTH2 expects an empty response instead.)
	if more {
		return []byte("\x01"), nil
	}
	return nil, nil
}

// ntlmAuth implements NTLM (NTLMv2) authentication for SMTP.
// The three-step exchange: negotiate (type 1) → challenge (type 2) → authenticate (type 3).
// Username may be in DOMAIN\user format; the library handles domain extraction automatically.
type ntlmAuth struct {
	username string
	password string
}

func (a *ntlmAuth) Start(_ *smtp.ServerInfo) (string, []byte, error) {
	negotiate, err := ntlmssp.NewNegotiateMessage("", "")
	if err != nil {
		return "", nil, fmt.Errorf("NTLM negotiate: %w", err)
	}
	return "NTLM", negotiate, nil
}

func (a *ntlmAuth) Next(fromServer []byte, more bool) ([]byte, error) {
	if !more {
		return nil, nil
	}
	authenticate, err := ntlmssp.NewAuthenticateMessage(fromServer, a.username, a.password, nil)
	if err != nil {
		return nil, fmt.Errorf("NTLM authenticate: %w", err)
	}
	return authenticate, nil
}

// parseKerberosCredentials splits a Kerberos username into the user and realm parts.
// Supports user@REALM.COM and DOMAIN\user formats.
func parseKerberosCredentials(username string) (user, realm string) {
	if idx := strings.Index(username, "@"); idx >= 0 {
		return username[:idx], strings.ToUpper(username[idx+1:])
	}
	if idx := strings.Index(username, "\\"); idx >= 0 {
		return username[idx+1:], strings.ToUpper(username[:idx])
	}
	return username, ""
}

// gssapiAuth implements SASL GSSAPI (RFC 4752) for SMTP using Kerberos 5.
// Exchange: AP_REQ → [AP_REP] → security-layer negotiation (no-security-layer selected).
// Username may be in user@REALM or DOMAIN\user format; realm is extracted automatically
// or overridden via the Realm field. KDC is discovered via DNS SRV unless KDCAddress is set.
type gssapiAuth struct {
	username   string
	password   string
	realm      string // Kerberos realm override (e.g. CONTOSO.COM)
	kdcAddress string // optional KDC host:port override
	target     string // SMTP server hostname for SPN smtp/<target>

	krb5Client *krb5client.Client
	sessionKey types.EncryptionKey
	step       int
}

func (a *gssapiAuth) Start(_ *smtp.ServerInfo) (string, []byte, error) {
	user, realm := parseKerberosCredentials(a.username)
	if a.realm != "" {
		realm = a.realm
	}
	if realm == "" {
		return "", nil, fmt.Errorf("GSSAPI: Kerberos realm required (use user@REALM format or --realm)")
	}

	krb5Cfg := krb5config.New()
	krb5Cfg.LibDefaults.DefaultRealm = realm
	if a.kdcAddress != "" {
		krb5Cfg.Realms = []krb5config.Realm{{Realm: realm, KDC: []string{a.kdcAddress}}}
	} else {
		krb5Cfg.LibDefaults.DNSLookupKDC = true
	}

	a.krb5Client = krb5client.NewWithPassword(user, realm, a.password, krb5Cfg,
		krb5client.DisablePAFXFAST(true))
	if err := a.krb5Client.Login(); err != nil {
		return "", nil, fmt.Errorf("GSSAPI: Kerberos login failed: %w", err)
	}

	spn := fmt.Sprintf("smtp/%s", a.target)
	tkt, skey, err := a.krb5Client.GetServiceTicket(spn)
	if err != nil {
		a.krb5Client.Destroy()
		return "", nil, fmt.Errorf("GSSAPI: service ticket for %s failed: %w", spn, err)
	}
	a.sessionKey = skey

	gssToken, err := spnego.NewKRB5TokenAPREQ(a.krb5Client, tkt, skey,
		[]int{gssapi.ContextFlagMutual}, []int{})
	if err != nil {
		a.krb5Client.Destroy()
		return "", nil, fmt.Errorf("GSSAPI: AP_REQ token failed: %w", err)
	}

	b, err := gssToken.Marshal()
	if err != nil {
		a.krb5Client.Destroy()
		return "", nil, fmt.Errorf("GSSAPI: AP_REQ marshal failed: %w", err)
	}

	a.step = 1
	return "GSSAPI", b, nil
}

func (a *gssapiAuth) Next(fromServer []byte, more bool) ([]byte, error) {
	if !more {
		if a.krb5Client != nil {
			a.krb5Client.Destroy()
		}
		return nil, nil
	}

	// A GSS wrap token (RFC 4121) starts with 05 04. A server that sends no
	// AP_REP starts with it.
	if a.step == 1 && !bytes.HasPrefix(fromServer, []byte{0x05, 0x04}) {
		// AP_REP (mutual auth); skip verification (testing tool). The empty answer
		// asks for the next step (RFC 4752).
		a.step = 2
		return []byte{}, nil
	}

	switch a.step {
	case 1, 2:
		// Server sends GSS-wrapped security layer options: [flags, buf_hi, buf_mid, buf_lo]
		// Respond with no-security-layer: bitmask=1, max buf size=0
		secLayer := []byte{0x01, 0x00, 0x00, 0x00}
		wt, err := gssapi.NewInitiatorWrapToken(secLayer, a.sessionKey)
		if err != nil {
			return nil, fmt.Errorf("GSSAPI: security layer wrap failed: %w", err)
		}
		b, err := wt.Marshal()
		if err != nil {
			return nil, fmt.Errorf("GSSAPI: security layer marshal failed: %w", err)
		}
		a.step = 3
		return b, nil
	}

	return nil, nil
}
