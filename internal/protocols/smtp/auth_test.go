//go:build !integration
// +build !integration

package smtp

import (
	"bytes"
	"encoding/base64"
	"errors"
	"net/textproto"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jcmturner/gokrb5/v8/types"
)

func b64(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

// authServer offers one mechanism and answers AUTH and the lines after it with
// answers, in order.
func authServer(t *testing.T, mechanism string, answers ...string) (*Config, *[]string) {
	t.Helper()
	var lines []string
	cfg, _ := scriptedSMTP(t, func(verb string, _ int) string {
		switch verb {
		case "EHLO":
			return "250-fake.test\r\n250 AUTH " + mechanism
		case "MAIL", "RCPT", "DATA", "RSET", "QUIT", ".":
			return ""
		}
		lines = append(lines, verb)
		if len(lines) > len(answers) {
			return "500 unexpected"
		}
		return answers[len(lines)-1]
	})
	cfg.Username, cfg.NoStartTLS = "u@example.com", true
	return cfg, &lines
}

func login(t *testing.T, cfg *Config) error {
	t.Helper()
	c := NewSMTPClient(cfg.Host, cfg.Port, cfg)
	if err := c.Connect(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	if _, err := c.EHLO("test"); err != nil {
		t.Fatal(err)
	}
	return c.Auth(cfg.Username, cfg.Password, cfg.AccessToken, []string{cfg.AuthMethod})
}

func TestAuth_RefusedTokenIsAnError(t *testing.T) {
	cfg, _ := authServer(t, "XOAUTH2", "334 "+b64(`{"status":"401"}`), "535 5.7.8 bad token")
	cfg.AccessToken = "bad"
	var reply *textproto.Error
	if err := login(t, cfg); !errors.As(err, &reply) || reply.Code != 535 {
		t.Fatalf("err = %v, want the 535 reply", err)
	}
}

func TestAuth_UnexpectedChallengeIsAnError(t *testing.T) {
	cfg, _ := authServer(t, "PLAIN", "334 "+b64("more?"))
	cfg.Password = "p"
	if err := login(t, cfg); err == nil {
		t.Fatal("a login that the server did not accept was reported as successful")
	}
}

func TestAuth_LoginPrompts(t *testing.T) {
	for _, prompts := range [][2]string{{"Username:", "Password:"}, {"User Name", "Password"}, {"login", "secret"}} {
		cfg, lines := authServer(t, "LOGIN", "334 "+b64(prompts[0]), "334 "+b64(prompts[1]), "235 ok")
		cfg.Password = "pw"
		if err := login(t, cfg); err != nil {
			t.Errorf("%v: %v", prompts, err)
		}
		// scriptedSMTP reports verbs in upper case
		if want := []string{"AUTH", strings.ToUpper(b64("u@example.com")), strings.ToUpper(b64("pw"))}; !slices.Equal(*lines, want) {
			t.Errorf("%v: client sent %v, want %v", prompts, *lines, want)
		}
	}
}

func TestGSSAPI_AnswersEveryChallenge(t *testing.T) {
	key := types.EncryptionKey{KeyType: 17, KeyValue: bytes.Repeat([]byte{1}, 16)}
	for name, challenges := range map[string][][]byte{
		"with AP_REP":    {{0x60, 0x01}, {0x05, 0x04, 0x01}},
		"without AP_REP": {{0x05, 0x04, 0x01}},
	} {
		a := &gssapiAuth{step: 1, sessionKey: key}
		for i, challenge := range challenges {
			resp, err := a.Next(challenge, true)
			if err != nil || resp == nil {
				t.Fatalf("%s: challenge %d: answer %v, %v", name, i, resp, err)
			}
			if last := i == len(challenges)-1; last != bytes.HasPrefix(resp, []byte{0x05, 0x04}) {
				t.Errorf("%s: challenge %d: answer %x", name, i, resp)
			}
		}
	}
}

// Opening the session must not use up tokens of the rate limit.
func TestSessionSender_LimitsMessagesNotCommands(t *testing.T) {
	cfg, _ := scriptedSMTP(t, func(string, int) string { return "" })
	cfg.RateLimit = 0.01 // a second token takes 100 s
	begun := time.Now()
	if _, err := newSession(t, cfg).Send(t.Context(), testMessage); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(begun); d > 10*time.Second {
		t.Fatalf("took %v", d)
	}
}

func TestSendOrQueue_TemplateIsSentUnchanged(t *testing.T) {
	const eml = "Subject: no id\r\n\r\nbody\r\n"
	cfg := NewConfig()
	cfg.Host, cfg.From, cfg.To, cfg.RawMessage = "mail.test", "a@test", []string{"b@test"}, []byte(eml)
	queued, err := BuildQueued(cfg, nil)
	if err != nil || queued.MessageID == "" || !strings.Contains(string(queued.Raw), queued.MessageID) {
		t.Fatalf("queued copy: %+v, %v", queued, err)
	}
	if got := directConfig(cfg, queued); got.Prepared != nil {
		t.Error("the direct send uses the changed copy")
	}
	if data, _, err := composeMessage(directConfig(cfg, queued), nil); err != nil || string(data) != eml {
		t.Errorf("direct send: %q, %v", data, err)
	}
	cfg.MessageIDSuffix = "example.com"
	if got := directConfig(cfg, queued); got.Prepared != queued {
		t.Error("with --messageidsuffix both copies need the same Message-ID")
	}
}
