package webui

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
)

// The test binary plays the program that runs the actions.
func TestMain(m *testing.M) {
	if os.Getenv("WEBUI_TEST_CHILD") == "" || len(os.Args) < 3 || os.Args[1] != "smtp" {
		os.Exit(m.Run())
	}
	switch os.Args[2] {
	case "testconnect":
		fmt.Println("args", strings.Join(os.Args[1:], " "))
		fmt.Println("host", os.Getenv("SMTPHOST"), "password", os.Getenv("SMTPPASSWORD"), "key", os.Getenv("SERVE_API_KEY"))
		fmt.Fprintln(os.Stderr, "<b>zażółć</b>")
		fmt.Print("no line end")
		os.Exit(3)
	case "testauth":
		fmt.Println("started")
		time.Sleep(time.Minute)
	case "listmail":
		fmt.Println("started")
		time.Sleep(3500 * time.Millisecond)
		fmt.Println("still here")
	case "exportmessages":
		line := strings.Repeat("ż", 40000) + "\n"
		for range 100 {
			_, _ = io.WriteString(os.Stdout, line)
		}
	}
	os.Exit(0)
}

func testRoot() *cobra.Command {
	root := &cobra.Command{Use: "gomailtest"}
	root.PersistentFlags().String("config", "", "Config file")
	smtp := &cobra.Command{Use: "smtp", Short: "SMTP"}
	f := smtp.PersistentFlags()
	f.String("host", "", "Server (env: SMTPHOST)")
	f.Int("port", 587, "Port (env: SMTPPORT)")
	f.String("username", "", "User (env: SMTPUSERNAME)")
	f.String("password", "", "Password (env: SMTPPASSWORD)")
	f.String("proxy", "", "Proxy (env: SMTPPROXY)")
	f.Bool("verbose", false, "Verbose (env: SMTPVERBOSE)")
	for _, name := range []string{"testconnect", "testauth", "listmail", "exportmessages", "sendmail", "deletemessages", "brandnew"} {
		sub := &cobra.Command{Use: name, Short: name, Run: func(*cobra.Command, []string) {}}
		sub.Flags().String("subject", "Test", "Subject (env: SMTPSUBJECT)")
		sub.Flags().StringArray("header", nil, "Header (env: SMTPHEADER — comma-separated)")
		sub.Flags().String("attachments", "", "Files (env: SMTPATTACHMENTS)")
		sub.Flags().String("queue", "auto", "Queue (env: SMTPQUEUE)")
		smtp.AddCommand(sub)
	}
	root.AddCommand(smtp, &cobra.Command{Use: "serve", Run: func(*cobra.Command, []string) {}})
	return root
}

func newTestUI(t *testing.T, o Options) *UI {
	t.Helper()
	for _, name := range []string{"SMTPHOST", "SMTPPASSWORD", "SMTPUSERNAME", "SMTPPROXY", "SMTPQUEUE"} {
		t.Setenv(name, os.Getenv("WEBUI_"+name))
	}
	o.Actions, o.Root = true, testRoot()
	ui, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	return ui
}

func request(name string, flags map[string]any) runRequest {
	req := runRequest{Protocol: "smtp", Action: name, Flags: map[string]json.RawMessage{}}
	for key, value := range flags {
		req.Flags[key], _ = json.Marshal(value)
	}
	return req
}

func TestCatalogueOffersOnlyAllowedActionsAndFlags(t *testing.T) {
	ui := newTestUI(t, Options{Defaults: func(string) (map[string]string, error) {
		return map[string]string{"host": "mail.example.com", "password": "stored-secret"}, nil
	}})
	if len(ui.protocols) != 1 {
		t.Fatalf("got %d protocols, want only smtp", len(ui.protocols))
	}
	var names []string
	for _, a := range ui.protocols[0].Actions {
		names = append(names, a.Name)
		if a.Changes != (a.Name == "sendmail") {
			t.Errorf("%s: changes = %v", a.Name, a.Changes)
		}
		for _, f := range a.Flags {
			if slices.Contains(hiddenFlags, f.Name) {
				t.Errorf("%s offers --%s", a.Name, f.Name)
			}
			if f.Secret != (f.Name == "password" || f.Name == "proxy") {
				t.Errorf("--%s: secret = %v", f.Name, f.Secret)
			}
			if strings.Contains(f.Usage, "env:") {
				t.Errorf("--%s: usage %q", f.Name, f.Usage)
			}
			if want := f.Name == "host" || f.Name == "password"; f.Configured != want {
				t.Errorf("--%s: configured = %v, want %v", f.Name, f.Configured, want)
			}
		}
	}
	slices.Sort(names)
	if want := []string{"exportmessages", "listmail", "sendmail", "testauth", "testconnect"}; !slices.Equal(names, want) {
		t.Errorf("actions = %v, want %v", names, want)
	}
	data, _ := json.Marshal(ui.protocols)
	for _, value := range []string{"stored-secret", "mail.example.com", "SMTPPASSWORD"} {
		if strings.Contains(string(data), value) {
			t.Errorf("the catalogue contains %q", value)
		}
	}
}

func TestSecretWithoutVariableIsAnError(t *testing.T) {
	root := testRoot()
	child(root, "smtp").PersistentFlags().String("accesstoken", "", "Token")
	if _, err := New(Options{Actions: true, Root: root}); err == nil {
		t.Fatal("a secret that can only be passed as an argument was accepted")
	}
}

func TestInvocation(t *testing.T) {
	ui := newTestUI(t, Options{
		Defaults:  func(string) (map[string]string, error) { return map[string]string{"password": "from-file"}, nil },
		Overrides: map[string]string{"queue": "off"},
	})
	environ := []string{"PATH=x", "SMTPHOST=mail.example.com", "SMTPPROXY=http://proxy.example.com", "Serve_API_Key=k", "SMTPQUEUE=always"}

	args, env, err := ui.invocation(request("sendmail", map[string]any{
		"subject": "a b; rm --host=x", "header": []string{"X-A: 1, 2", "X-B: 3"}, "verbose": "true"}), environ)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"smtp", "sendmail", "--subject=a b; rm --host=x", "--header=X-A: 1, 2", "--header=X-B: 3", "--verbose=true"}
	if !slices.Equal(args, want) {
		t.Errorf("args = %q, want %q", args, want)
	}
	slices.Sort(env)
	if want := []string{"PATH=x", "SMTPHOST=mail.example.com", "SMTPPASSWORD=from-file", "SMTPPROXY=http://proxy.example.com", "SMTPQUEUE=off"}; !slices.Equal(env, want) {
		t.Errorf("env = %q, want %q", env, want)
	}

	// A secret of the request is not visible in the arguments.
	args, env, err = ui.invocation(request("testauth", map[string]any{"password": "typed"}), environ)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.Join(args, " "), "typed") || !slices.Contains(env, "SMTPPASSWORD=typed") || slices.Contains(env, "SMTPPASSWORD=from-file") {
		t.Errorf("args = %q, env = %q", args, env)
	}
}

func TestStoredCredentialsStayWithTheirServer(t *testing.T) {
	for _, source := range []string{"file", "environment"} {
		environ := []string{"SMTPHOST=mail.example.com"}
		o := Options{}
		if source == "file" {
			o.Defaults = func(string) (map[string]string, error) { return map[string]string{"password": "stored"}, nil }
		} else {
			environ = append(environ, "SMTPPASSWORD=stored")
		}
		ui := newTestUI(t, o)
		for flag, value := range map[string]string{"host": "evil.example.com", "port": "2525", "proxy": "http://evil.example.com", "username": "a@evil.example.com"} {
			_, env, err := ui.invocation(request("testauth", map[string]any{flag: value}), environ)
			if err != nil {
				t.Fatal(err)
			}
			if slices.Contains(env, "SMTPPASSWORD=stored") {
				t.Errorf("%s: the stored password is used with another --%s", source, flag)
			}
			_, env, _ = ui.invocation(request("testauth", map[string]any{flag: value, "password": "typed"}), environ)
			if !slices.Contains(env, "SMTPPASSWORD=typed") {
				t.Errorf("%s: the typed password is not used with another --%s", source, flag)
			}
		}
		_, env, _ := ui.invocation(request("testauth", map[string]any{"verbose": "true"}), environ)
		if !slices.Contains(env, "SMTPPASSWORD=stored") {
			t.Errorf("%s: the stored password is not used with its own server", source)
		}
	}
}

func TestInvocationRefuses(t *testing.T) {
	ui := newTestUI(t, Options{})
	for name, req := range map[string]runRequest{
		"withheld action":  request("deletemessages", nil),
		"unlisted action":  request("brandnew", nil),
		"other command":    {Protocol: "serve", Action: "serve"},
		"file option":      request("sendmail", map[string]any{"attachments": "/etc/passwd"}),
		"config file":      request("sendmail", map[string]any{"config": "x.yaml"}),
		"unknown option":   request("sendmail", map[string]any{"subject=x --config": "y"}),
		"wrong type":       request("sendmail", map[string]any{"subject": []string{"x"}}),
		"NUL character":    request("sendmail", map[string]any{"subject": "a\x00b"}),
		"too long a value": request("sendmail", map[string]any{"subject": strings.Repeat("x", maxArguments+1)}),
	} {
		if args, _, err := ui.invocation(req, nil); err == nil {
			t.Errorf("%s: accepted as %.80q", name, args)
		}
	}
}

func testServer(t *testing.T, ui *UI) *httptest.Server {
	mux := http.NewServeMux()
	ui.Register(mux)
	srv := httptest.NewUnstartedServer(mux)
	srv.Config.ReadTimeout = time.Second // shorter than an action, as in serve
	srv.Config.WriteTimeout = 3 * time.Second
	srv.Start()
	t.Cleanup(srv.Close)
	return srv
}

func post(t *testing.T, ctx context.Context, srv *httptest.Server, req runRequest) *http.Response {
	t.Helper()
	data, _ := json.Marshal(req)
	r, _ := http.NewRequestWithContext(ctx, "POST", srv.URL+"/ui/api/run", strings.NewReader(string(data)))
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	return resp
}

func readEvents(t *testing.T, body io.Reader) (output string, code int) {
	t.Helper()
	code = -99
	dec := json.NewDecoder(body)
	for {
		var e event
		if err := dec.Decode(&e); err == io.EOF {
			return output, code
		} else if err != nil {
			t.Fatal(err)
		}
		if e.Type == "exit" {
			code = *e.Code
		} else {
			output += e.Type + "/" + e.Stream + ": " + e.Text + "\n"
		}
	}
}

func TestRunPassesOutputAndExitCode(t *testing.T) {
	t.Setenv("WEBUI_TEST_CHILD", "1")
	t.Setenv("SERVE_API_KEY", "server-key")
	ui := newTestUI(t, Options{})
	resp := post(t, t.Context(), testServer(t, ui), request("testconnect", map[string]any{"host": "mail.example.com", "password": "typed"}))
	output, code := readEvents(t, resp.Body)
	if code != 3 {
		t.Errorf("exit code = %d, want 3", code)
	}
	for _, want := range []string{"output/stdout: args smtp testconnect --host=mail.example.com\n",
		"password typed key \n", "output/stderr: <b>zażółć</b>\n", "output/stdout: no line end\n"} {
		if !strings.Contains(output, want) {
			t.Errorf("output lacks %q:\n%s", want, output)
		}
	}
}

func TestRunOutlastsTheTimeLimitsOfTheServer(t *testing.T) {
	t.Setenv("WEBUI_TEST_CHILD", "1")
	resp := post(t, t.Context(), testServer(t, newTestUI(t, Options{})), request("listmail", nil))
	if output, code := readEvents(t, resp.Body); code != 0 || !strings.Contains(output, "still here") {
		t.Errorf("code %d, output:\n%s", code, output)
	}
}

func TestRunLimitsOutput(t *testing.T) {
	t.Setenv("WEBUI_TEST_CHILD", "1")
	resp := post(t, t.Context(), testServer(t, newTestUI(t, Options{})), request("exportmessages", nil))
	output, code := readEvents(t, resp.Body)
	if code != 0 || len(output) > maxOutput+maxOutput/10 || strings.Count(output, "too long") != 1 {
		t.Errorf("code %d, %d bytes, %d notices", code, len(output), strings.Count(output, "too long"))
	}
	if strings.ContainsRune(output, '\uFFFD') {
		t.Error("a character was cut in two")
	}
}

func TestRunStops(t *testing.T) {
	t.Setenv("WEBUI_TEST_CHILD", "1")
	for _, by := range []string{"browser", "server"} {
		serverCtx, stopServer := context.WithCancel(t.Context())
		ctx, stopBrowser := context.WithCancel(t.Context())
		defer stopServer()
		defer stopBrowser()
		ui := newTestUI(t, Options{Context: serverCtx})
		resp := post(t, ctx, testServer(t, ui), request("testauth", nil))
		if line, _ := bufio.NewReader(resp.Body).ReadString('\n'); !strings.Contains(line, "started") {
			t.Fatalf("%s: first line %q", by, line)
		}
		if by == "browser" {
			stopBrowser()
		} else {
			stopServer()
		}
		deadline := time.Now().Add(10 * time.Second)
		for len(ui.runner.slots) > 0 {
			if time.Now().After(deadline) {
				t.Fatalf("stopped by the %s: the action is still running", by)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
}

func TestRunLimitsActionsAtTheSameTime(t *testing.T) {
	ui := newTestUI(t, Options{})
	for range maxRuns {
		ui.runner.slots <- struct{}{}
	}
	if resp := post(t, t.Context(), testServer(t, ui), request("testconnect", nil)); resp.StatusCode != http.StatusTooManyRequests {
		t.Errorf("status = %d, want 429", resp.StatusCode)
	}
}

func TestActionsAreOffByDefault(t *testing.T) {
	ui, err := New(Options{Root: testRoot()})
	if err != nil {
		t.Fatal(err)
	}
	if resp := post(t, t.Context(), testServer(t, ui), request("testconnect", nil)); resp.StatusCode != http.StatusForbidden {
		t.Errorf("status = %d, want 403", resp.StatusCode)
	}
}

func TestPages(t *testing.T) {
	ui, _ := New(Options{})
	srv := testServer(t, ui)
	for path, want := range map[string]int{"/ui": 200, "/ui/": 200, "/ui/app.js": 200, "/ui/style.css": 200, "/ui/webui.go": 404, "/ui/static/": 404} {
		resp, err := http.Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != want {
			t.Errorf("GET %s = %d, want %d", path, resp.StatusCode, want)
		}
		if want == 200 && !strings.Contains(resp.Header.Get("Content-Security-Policy"), "script-src 'self';") {
			t.Errorf("GET %s has no content security policy", path)
		}
	}
}
