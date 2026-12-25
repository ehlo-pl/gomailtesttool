package webui

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// Protocols are the commands whose actions can be offered.
var Protocols = []string{"smtp", "imap", "pop3", "jmap", "ews", "msgraph", "gmail"}

// Allowed lists the actions that can be run, and whether they change something
// (send a message, create a draft): the page then asks before it runs them. An
// action that is not listed here is not offered, so a new one must be added on
// purpose.
var Allowed = map[string]bool{
	"testconnect":     false,
	"teststarttls":    false,
	"testauth":        false,
	"autodiscover":    false,
	"listfolders":     false,
	"listmail":        false,
	"getfolder":       false,
	"getinbox":        false,
	"getevents":       false,
	"getschedule":     false,
	"freebusy":        false,
	"findtimeslot":    false,
	"exportinbox":     false,
	"exportmessages":  false,
	"searchandexport": false,
	"sendmail":        true,
	"draft":           true,
	"sendinvite":      true,
	"respondmeeting":  true,
}

// Withheld lists the actions that are left out on purpose: they delete
// messages or print credentials.
var Withheld = []string{"deletemessages", "removemessages", "exportbearertoken"}

// hiddenFlags are not offered and are refused in requests.
var hiddenFlags = []string{
	// Files on the server: a caller could read any file, or write to any place.
	"config", "attachments", "inline-attachments", "template", "body-template", "template-vars",
	"mimebase64", "pfx", "credentials", "oauth-credentials", "token-cache", "exportdir", "queue-db",
	// Deleting messages.
	"delete", "confirmdelete", "permanent",
	// Need a browser or a terminal at the server.
	"oauth", "redirecturl", "authflow", "delegated",
	// The page shows the complete output.
	"quiet", "oneline", "help",
}

// secretFlags hold credentials, or may contain them. They are passed to the
// action in its environment, because other users can see its arguments.
var secretFlags = []string{"password", "accesstoken", "bearertoken", "secret", "pfxpass", "proxy"}

// storedCredentials are the settings of the server that are withheld if the
// request chooses where to connect to. Otherwise a caller could have the
// server's password sent to a server of their own.
var storedCredentials = []string{"password", "accesstoken", "bearertoken", "secret", "pfx", "pfxpass", "thumbprint",
	"credentials", "oauth-credentials", "token-cache"}

// destinationFlags choose where the action connects to, or who can listen. EWS
// Autodiscover takes the server from the user name or the mailbox.
var destinationFlags = []string{"username", "host", "port", "address", "use-mx", "proxy", "kdc", "realm", "domain",
	"ewspath", "autodiscoverpath", "skipverify", "allow-http", "allow-insecure-auth", "no-starttls", "no-smtps", "no-imaps", "no-pop3s"}

// commonFlags are shown at the top of the form; other shared flags are folded.
var commonFlags = []string{"host", "port", "username", "password", "accesstoken", "authmethod", "mailbox",
	"starttls", "smtps", "imaps", "pop3s", "tenantid", "clientid", "secret", "bearertoken"}

// firstFlags are the options of an action that come first in the form.
var firstFlags = []string{"from", "to", "cc", "bcc", "subject", "body", "bodyhtml", "start", "end", "duration"}

// byRank orders flags as in names, followed by the others.
func byRank(names []string) func(a, b *flag) int {
	rank := func(f *flag) int {
		if i := slices.Index(names, f.Name); i >= 0 {
			return i
		}
		return len(names)
	}
	return func(a, b *flag) int { return rank(a) - rank(b) }
}

type protocol struct {
	Name    string    `json:"name"`
	Short   string    `json:"short"`
	Actions []*action `json:"actions"`

	// env is the environment that carries the settings of the server, and
	// credentials the names of the variables in it that hold credentials.
	env         map[string]string
	credentials []string
}

type action struct {
	Name    string  `json:"name"`
	Short   string  `json:"short"`
	Long    string  `json:"long,omitempty"`
	Changes bool    `json:"changes"` // sends or creates something
	Flags   []*flag `json:"flags"`
}

type flag struct {
	Name       string `json:"name"`
	Type       string `json:"type"` // bool, string, int, float64, duration, stringArray, stringSlice
	Default    string `json:"default,omitempty"`
	Usage      string `json:"usage"`
	Secret     bool   `json:"secret,omitempty"`
	Common     bool   `json:"common,omitempty"`     // shown without unfolding
	Configured bool   `json:"configured,omitempty"` // the server has a value for it

	env string
}

func (f *flag) list() bool { return f.Type == "stringArray" || f.Type == "stringSlice" }

var envHint = regexp.MustCompile(`\s*\(env: ([A-Z][A-Z0-9_]*)?[^)]*\)`)

// envOf returns the environment variable a flag's help text names.
func envOf(usage string) string {
	if m := envHint.FindStringSubmatch(usage); m != nil {
		return m[1]
	}
	return ""
}

// catalogue describes the actions of the command tree that may be run. environ
// is the environment of the server.
func catalogue(o Options, environ []string) ([]*protocol, error) {
	set := map[string]bool{}
	for _, entry := range environ {
		if name, value, _ := strings.Cut(entry, "="); value != "" {
			set[strings.ToUpper(name)] = true
		}
	}
	list := []*protocol{}
	for _, name := range Protocols {
		cmd := child(o.Root, name)
		if cmd == nil {
			continue // not part of this build
		}
		defaults := map[string]string{}
		if o.Defaults != nil {
			var err error
			if defaults, err = o.Defaults(name); err != nil {
				return nil, err
			}
		}
		p := &protocol{Name: name, Short: cmd.Short, env: map[string]string{}}
		configured := func(f *pflag.Flag) bool {
			env := envOf(f.Usage)
			if env == "" {
				return false
			}
			if slices.Contains(storedCredentials, f.Name) && !slices.Contains(p.credentials, env) {
				p.credentials = append(p.credentials, env)
			}
			if value, ok := o.Overrides[f.Name]; ok {
				p.env[env] = value
			} else if value := defaults[f.Name]; value != "" && !set[env] {
				p.env[env] = value
			}
			return set[env] || p.env[env] != ""
		}
		for _, sub := range cmd.Commands() {
			changes, ok := Allowed[sub.Name()]
			if !ok {
				continue
			}
			a := &action{Name: sub.Name(), Short: sub.Short, Long: sub.Long, Changes: changes, Flags: []*flag{}}
			inherited := sub.InheritedFlags()
			var err error
			add := func(f *pflag.Flag) {
				known := configured(f) // also for hidden flags: the action still gets them
				if slices.Contains(hiddenFlags, f.Name) || f.Hidden || f.Deprecated != "" {
					return
				}
				env := envOf(f.Usage)
				secret := slices.Contains(secretFlags, f.Name)
				if secret && env == "" {
					err = fmt.Errorf("%s %s: --%s has no environment variable", name, sub.Name(), f.Name)
				}
				a.Flags = append(a.Flags, &flag{
					Name: f.Name, Type: f.Value.Type(), Default: strings.Trim(f.DefValue, "[]"),
					Usage: envHint.ReplaceAllString(f.Usage, ""), Secret: secret, env: env, Configured: known,
					Common: inherited.Lookup(f.Name) == nil || slices.Contains(commonFlags, f.Name),
				})
			}
			sub.LocalFlags().VisitAll(func(f *pflag.Flag) {
				if inherited.Lookup(f.Name) == nil {
					add(f)
				}
			})
			own := len(a.Flags)
			inherited.VisitAll(add)
			slices.SortStableFunc(a.Flags[:own], byRank(firstFlags))
			slices.SortStableFunc(a.Flags[own:], byRank(commonFlags))
			if err != nil {
				return nil, err
			}
			p.Actions = append(p.Actions, a)
		}
		if len(p.Actions) > 0 {
			list = append(list, p)
		}
	}
	return list, nil
}

func child(cmd *cobra.Command, name string) *cobra.Command {
	if cmd == nil {
		return nil
	}
	for _, c := range cmd.Commands() {
		if c.Name() == name {
			return c
		}
	}
	return nil
}

// VisitFlags calls visit for every flag the web interface offers.
func (ui *UI) VisitFlags(visit func(action, name, usage string, secret bool)) {
	for _, p := range ui.protocols {
		for _, a := range p.Actions {
			for _, f := range a.Flags {
				visit(p.Name+" "+a.Name, f.Name, f.Usage, f.Secret)
			}
		}
	}
}
