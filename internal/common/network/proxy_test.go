package network

import (
	"bufio"
	"encoding/base64"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

// fakeProxy answers every CONNECT with answer and returns its address and the
// requests.
func fakeProxy(t *testing.T, answer string) (string, <-chan *http.Request) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	requests := make(chan *http.Request, 10)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			if r, err := http.ReadRequest(bufio.NewReader(conn)); err == nil {
				requests <- r
				_, _ = io.WriteString(conn, answer)
			}
			_ = conn.Close()
		}
	}()
	return ln.Addr().String(), requests
}

func TestDial_HTTPProxy(t *testing.T) {
	// The greeting of the mail server arrives together with the proxy's answer.
	proxy, requests := fakeProxy(t, "HTTP/1.1 200 OK\r\n\r\n220 mail.test ready\r\n")
	conn, err := Dial(t.Context(), "mail.test:25", "http://user:p%40ss@"+proxy, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if line, err := bufio.NewReader(conn).ReadString('\n'); err != nil || line != "220 mail.test ready\r\n" {
		t.Errorf("greeting %q, %v", line, err)
	}
	r := <-requests
	want := "Basic " + base64.StdEncoding.EncodeToString([]byte("user:p@ss"))
	if r.Method != http.MethodConnect || r.Host != "mail.test:25" || r.Header.Get("Proxy-Authorization") != want {
		t.Errorf("request %s %s %v", r.Method, r.Host, r.Header)
	}
}

func TestDial_ProxyFailures(t *testing.T) {
	refusing, _ := fakeProxy(t, "HTTP/1.1 407 Proxy Authentication Required\r\nContent-Length: 0\r\n\r\n")
	failing, _ := fakeProxy(t, "HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\n\r\n")
	closed, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_ = closed.Close()
	for name, tt := range map[string]struct {
		url     string
		network bool // a failure of the connection, which may pass
	}{
		"refused":      {"http://u:secret@" + refusing, false},
		"cannot reach": {"http://u:secret@" + failing, true},
		"no proxy":     {"http://u:secret@" + closed.Addr().String(), true},
		"no socks":     {"socks5://u:secret@" + closed.Addr().String(), true},
		"malformed":    {"http://u:sec%zzret@proxy:1", false},
		"scheme":       {"ftp://u:secret@proxy:1", false},
	} {
		_, err := Dial(t.Context(), "mail.test:25", tt.url, 5*time.Second)
		var op *net.OpError
		if err == nil || errors.As(err, &op) != tt.network || strings.Contains(err.Error(), "sec") {
			t.Errorf("%s: %v", name, err)
		}
	}
}
