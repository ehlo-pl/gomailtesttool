package webui

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	maxRuns       = 4                // actions at the same time
	maxArguments  = 30000            // bytes; Windows allows 32767 characters
	maxOutput     = 4 << 20          // bytes of output passed on
	maxLine       = 8 << 10          // longer lines are passed on in parts
	runTimeout    = 15 * time.Minute // for one action
	writeDeadline = 30 * time.Second // for one line, if the browser does not read
)

type runRequest struct {
	Protocol string                     `json:"protocol"`
	Action   string                     `json:"action"`
	Flags    map[string]json.RawMessage `json:"flags"` // string or, for lists, []string
}

// event is one line of the answer to a run request.
type event struct {
	Type   string `json:"type"`             // "output", "error" or "exit"
	Stream string `json:"stream,omitempty"` // of output: "stdout" or "stderr"
	Text   string `json:"text,omitempty"`
	Code   *int   `json:"code,omitempty"` // of exit
}

type runner struct {
	exe     string
	context context.Context
	logger  *slog.Logger
	slots   chan struct{}
}

func newRunner(o Options) *runner {
	return &runner{exe: o.Exe, context: o.Context, logger: o.Logger, slots: make(chan struct{}, maxRuns)}
}

// invocation returns the arguments and the environment for a request. environ
// is the environment of the server.
func (ui *UI) invocation(req runRequest, environ []string) (args, env []string, err error) {
	var p *protocol
	var a *action
	for _, p = range ui.protocols {
		if p.Name != req.Protocol {
			continue
		}
		if i := slices.IndexFunc(p.Actions, func(a *action) bool { return a.Name == req.Action }); i >= 0 {
			a = p.Actions[i]
		}
		break
	}
	if a == nil {
		return nil, nil, fmt.Errorf("the action %q of %q is not available", req.Action, req.Protocol)
	}

	args = []string{p.Name, a.Name}
	given := map[string]string{} // variables for secrets of the request
	elsewhere := false
	size := 0
	for _, f := range a.Flags { // in this order, so that the result does not vary
		raw, ok := req.Flags[f.Name]
		if !ok {
			continue
		}
		delete(req.Flags, f.Name)
		var values []string
		if f.list() {
			err = json.Unmarshal(raw, &values)
		} else {
			values = []string{""}
			err = json.Unmarshal(raw, &values[0])
		}
		if err != nil {
			return nil, nil, fmt.Errorf("invalid value for %q", f.Name)
		}
		for _, value := range values {
			if strings.ContainsRune(value, 0) {
				return nil, nil, fmt.Errorf("invalid value for %q", f.Name)
			}
			if f.Secret {
				if value != "" {
					given[f.env] = value
				}
			} else {
				args = append(args, "--"+f.Name+"="+value)
			}
			size += len(f.Name) + len(value) + 8
			elsewhere = elsewhere || slices.Contains(destinationFlags, f.Name)
		}
	}
	for name := range req.Flags {
		return nil, nil, fmt.Errorf("the option %q is not available", name)
	}
	if size > maxArguments {
		return nil, nil, fmt.Errorf("the values are too long; the limit is %d bytes in total", maxArguments)
	}

	remove := []string{"SERVE_API_KEY"}
	if elsewhere {
		remove = append(remove, p.credentials...)
	}
	for _, entry := range environ {
		name, _, _ := strings.Cut(entry, "=")
		name = strings.ToUpper(name)
		_, replaced := given[name]
		_, set := p.env[name]
		if !replaced && !set && !slices.Contains(remove, name) {
			env = append(env, entry)
		}
	}
	for name, value := range p.env {
		if _, replaced := given[name]; !replaced && !slices.Contains(remove, name) {
			env = append(env, name+"="+value)
		}
	}
	for name, value := range given {
		env = append(env, name+"="+value)
	}
	return args, env, nil
}

func (ui *UI) handleRun(w http.ResponseWriter, r *http.Request) {
	if !ui.enabled {
		writeError(w, http.StatusForbidden, "running actions is not enabled; start the server with --ui-actions")
		return
	}
	var req runRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON")
		return
	}
	args, env, err := ui.invocation(req, os.Environ())
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	select {
	case ui.runner.slots <- struct{}{}:
		defer func() { <-ui.runner.slots }()
	default:
		writeError(w, http.StatusTooManyRequests, fmt.Sprintf("%d actions are already running", maxRuns))
		return
	}
	ui.runner.run(w, r, args, env)
}

// run runs the action and passes its output on, line by line. The action ends
// when the browser closes the connection.
func (rn *runner) run(w http.ResponseWriter, r *http.Request, args, env []string) {
	ctx, cancel := context.WithTimeout(r.Context(), runTimeout)
	defer cancel()
	defer context.AfterFunc(rn.context, cancel)()

	// The server's time limits are meant for short requests.
	control := http.NewResponseController(w)
	_ = control.SetReadDeadline(time.Time{})
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no") // nginx would hold back the output

	var mu sync.Mutex
	send := func(e event) {
		mu.Lock()
		defer mu.Unlock()
		data, err := json.Marshal(e)
		if err != nil {
			return
		}
		_ = control.SetWriteDeadline(time.Now().Add(writeDeadline))
		if _, err := w.Write(append(data, '\n')); err != nil {
			cancel()
			return
		}
		_ = control.Flush()
	}
	limit := &budget{left: maxOutput, exceeded: func() {
		send(event{Type: "error", Text: "The output is too long; the rest is not shown."})
	}}
	stdout := &lines{stream: "stdout", send: send, limit: limit}
	stderr := &lines{stream: "stderr", send: send, limit: limit}

	cmd := exec.CommandContext(ctx, rn.exe, args...)
	cmd.Env = env
	cmd.Stdout, cmd.Stderr = stdout, stderr
	cmd.WaitDelay = 5 * time.Second

	// Without the options: they can hold addresses and message texts.
	log := rn.logger.With("protocol", args[0], "action", args[1])
	log.Info("Action started from the web interface")
	err := cmd.Run()
	stdout.flush()
	stderr.flush()

	code := -1
	if cmd.ProcessState != nil {
		code = cmd.ProcessState.ExitCode()
	}
	var exit *exec.ExitError
	switch {
	case ctx.Err() == context.DeadlineExceeded:
		send(event{Type: "error", Text: fmt.Sprintf("Stopped: the action took longer than %s.", runTimeout)})
	case ctx.Err() != nil:
		send(event{Type: "error", Text: "Stopped."})
	case err != nil && !errors.As(err, &exit):
		log.Error("Could not run the action", "error", err)
		send(event{Type: "error", Text: "The action could not be run; see the log of the server."})
	}
	log.Info("Action finished", "exitCode", code)
	send(event{Type: "exit", Code: &code})
}

// budget limits the output of an action.
type budget struct {
	mu       sync.Mutex
	left     int
	exceeded func()
}

func (b *budget) take(n int) bool {
	b.mu.Lock()
	before := b.left
	b.left -= n
	if b.left < 0 {
		b.left = -1
	}
	after := b.left
	b.mu.Unlock()
	if before >= 0 && after < 0 {
		b.exceeded()
	}
	return after >= 0
}

// lines passes on what is written to it, one line at a time.
type lines struct {
	stream string
	send   func(event)
	limit  *budget
	buf    []byte
}

func (l *lines) Write(p []byte) (int, error) {
	l.buf = append(l.buf, p...)
	for {
		if i := bytes.IndexByte(l.buf, '\n'); i >= 0 && i < maxLine {
			l.emit(strings.TrimSuffix(string(l.buf[:i]), "\r"))
			l.buf = l.buf[i+1:]
			continue
		}
		if len(l.buf) < maxLine {
			return len(p), nil
		}
		n := maxLine
		for n > maxLine-utf8.UTFMax && !utf8.RuneStart(l.buf[n-1]) {
			n--
		}
		n-- // the last character may be incomplete
		l.emit(string(l.buf[:n]))
		l.buf = l.buf[n:]
	}
}

func (l *lines) flush() {
	if len(l.buf) > 0 {
		l.emit(string(l.buf))
		l.buf = nil
	}
}

func (l *lines) emit(text string) {
	if l.limit.take(len(text) + 1) {
		l.send(event{Type: "output", Stream: l.stream, Text: text})
	}
}
