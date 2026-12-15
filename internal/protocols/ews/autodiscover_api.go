package ews

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Autodiscover result codes of a user response that are not errors but
// point elsewhere: an address (hybrid: the user's targetAddress, typically
// user@tenant.mail.onmicrosoft.com) or a URL.
const (
	AutodiscoverRedirectAddress = "RedirectAddress"
	AutodiscoverRedirectURL     = "RedirectUrl"
)

// DefaultCloudAutodiscoverHost answers the anonymous Autodiscover v2 (JSON)
// requests used to follow a redirect into Exchange Online.
const DefaultCloudAutodiscoverHost = "outlook.office365.com"

// AutodiscoverResult is the parsed answer of a SOAP GetUserSettings request.
type AutodiscoverResult struct {
	Email          string            `json:"email"`
	Endpoint       string            `json:"endpoint"`
	ErrorCode      string            `json:"error_code,omitempty"` // response or user error code; NoError on success
	ErrorMessage   string            `json:"error_message,omitempty"`
	RedirectTarget string            `json:"redirect_target,omitempty"`
	Settings       map[string]string `json:"settings,omitempty"`
	Elapsed        time.Duration     `json:"elapsed"`
}

// OK reports a NoError answer.
func (r *AutodiscoverResult) OK() bool { return r.ErrorCode == "" || r.ErrorCode == "NoError" }

// Redirected reports a RedirectAddress or RedirectUrl answer.
func (r *AutodiscoverResult) Redirected() bool {
	return r.ErrorCode == AutodiscoverRedirectAddress || r.ErrorCode == AutodiscoverRedirectURL
}

// EWSURL returns the external EWS URL, or the internal one.
func (r *AutodiscoverResult) EWSURL() string {
	if v := r.Settings["ExternalEwsUrl"]; v != "" {
		return v
	}
	return r.Settings["InternalEwsUrl"]
}

// autodiscoverSOAPResponse maps GetUserSettingsResponseMessage:
// Response > (ErrorCode, ErrorMessage, UserResponses > UserResponse > (ErrorCode,
// ErrorMessage, RedirectTarget, UserSettings > UserSetting > (Name, Value))).
type autodiscoverSOAPResponse struct {
	Body struct {
		Message struct {
			Response struct {
				ErrorCode     string `xml:"ErrorCode"`
				ErrorMessage  string `xml:"ErrorMessage"`
				UserResponses []struct {
					ErrorCode      string `xml:"ErrorCode"`
					ErrorMessage   string `xml:"ErrorMessage"`
					RedirectTarget string `xml:"RedirectTarget"`
					Settings       []struct {
						Name  string `xml:"Name"`
						Value string `xml:"Value"`
					} `xml:"UserSettings>UserSetting"`
				} `xml:"UserResponses>UserResponse"`
			} `xml:"Response"`
		} `xml:"GetUserSettingsResponseMessage"`
	} `xml:"Body"`
}

// parseAutodiscover fills a result from a GetUserSettings response body.
func parseAutodiscover(body []byte, res *AutodiscoverResult) error {
	var env autodiscoverSOAPResponse
	if err := xml.Unmarshal(body, &env); err != nil {
		return fmt.Errorf("autodiscover: parse response: %w", err)
	}
	r := env.Body.Message.Response
	if r.ErrorCode != "" && r.ErrorCode != "NoError" {
		res.ErrorCode, res.ErrorMessage = r.ErrorCode, strings.TrimSpace(r.ErrorMessage)
		return nil
	}
	if len(r.UserResponses) == 0 {
		return errors.New("autodiscover: no user response in reply")
	}
	u := r.UserResponses[0]
	res.ErrorCode = u.ErrorCode
	if res.ErrorCode == "" {
		res.ErrorCode = "NoError"
	}
	if !res.OK() {
		res.ErrorMessage = strings.TrimSpace(u.ErrorMessage)
	}
	res.RedirectTarget = strings.TrimSpace(u.RedirectTarget)
	res.Settings = map[string]string{}
	for _, s := range u.Settings {
		res.Settings[s.Name] = s.Value
	}
	return nil
}

// Autodiscover posts a GetUserSettings request for email to the configured
// Autodiscover endpoint with the configured credentials. A redirect is
// returned as a result (Redirected), not as an error; errors are transport
// and parse failures.
func Autodiscover(ctx context.Context, config *Config, email string) (*AutodiscoverResult, error) {
	if err := PrepareConfig(config); err != nil {
		return nil, err
	}
	if email == "" {
		return nil, errors.New("autodiscover: email is required")
	}
	client, err := NewEWSClient(config)
	if err != nil {
		return nil, err
	}
	res := &AutodiscoverResult{Email: email, Endpoint: client.AutodiscoverUrl()}
	start := time.Now()
	body, err := client.SendAutodiscover(ctx, email)
	res.Elapsed = time.Since(start)
	if err != nil {
		return res, fmt.Errorf("autodiscover %s: %w", client.AutodiscoverUrl(), err)
	}
	if err := parseAutodiscover(body, res); err != nil {
		return res, err
	}
	return res, nil
}

// AutodiscoverV2Result is the answer of the anonymous JSON Autodiscover v2
// endpoint (/autodiscover/autodiscover.json/v1.0/{email}?Protocol=EWS).
type AutodiscoverV2Result struct {
	Email    string        `json:"email"`
	Endpoint string        `json:"endpoint"`
	Protocol string        `json:"protocol"`
	URL      string        `json:"url"`
	Elapsed  time.Duration `json:"elapsed"`
}

// autodiscoverV2Config is the TLS client config for the v2 request. The
// well-known Exchange Online host is always verified, even when the
// on-premises config set skipverify for a private certificate. ServerName
// follows the v2 host so the pinned name matches the dialed server.
func autodiscoverV2Config(config *Config, host string) *Config {
	cfg := *config
	cfg.AuthMethod = "Basic" // no NTLM negotiator: the request is anonymous
	name := host
	if h, _, err := net.SplitHostPort(host); err == nil {
		name = h
	}
	cfg.Host = name
	if strings.EqualFold(name, DefaultCloudAutodiscoverHost) {
		cfg.SkipVerify = false
	}
	return &cfg
}

// AutodiscoverV2 queries the anonymous JSON Autodiscover v2 endpoint of host
// (default outlook.office365.com) for the EWS URL of email. It uses the TLS,
// proxy and address-family settings of config, but no credentials.
func AutodiscoverV2(ctx context.Context, config *Config, host, email string) (*AutodiscoverV2Result, error) {
	if host == "" {
		host = DefaultCloudAutodiscoverHost
	}
	if email == "" {
		return nil, errors.New("autodiscover v2: email is required")
	}
	cfg := autodiscoverV2Config(config, host)
	client, err := NewEWSClient(cfg)
	if err != nil {
		return nil, err
	}
	endpoint := fmt.Sprintf("https://%s/autodiscover/autodiscover.json/v1.0/%s?Protocol=EWS", host, url.PathEscape(email))
	res := &AutodiscoverV2Result{Email: email, Endpoint: endpoint}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	start := time.Now()
	resp, err := client.httpClient.Do(req)
	res.Elapsed = time.Since(start)
	if err != nil {
		return res, fmt.Errorf("autodiscover v2 %s: %w", host, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return res, fmt.Errorf("autodiscover v2: read response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return res, fmt.Errorf("autodiscover v2 %s: HTTP %s", host, resp.Status)
	}
	var out struct {
		Protocol     string `json:"Protocol"`
		URL          string `json:"Url"`
		ErrorCode    string `json:"ErrorCode"`
		ErrorMessage string `json:"ErrorMessage"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return res, fmt.Errorf("autodiscover v2: parse response: %w", err)
	}
	if out.ErrorCode != "" {
		return res, fmt.Errorf("autodiscover v2: %s: %s", out.ErrorCode, out.ErrorMessage)
	}
	res.Protocol, res.URL = out.Protocol, out.URL
	if res.URL == "" {
		return res, errors.New("autodiscover v2: no URL in response")
	}
	return res, nil
}
