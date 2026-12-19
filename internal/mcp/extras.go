package mcp

import (
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"golang.org/x/net/http/httpguts"

	"github.com/lukaskoebe/sandbox-studio/internal/agentproto"
	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// Extra settings (docs/mcp.md#extra-settings) are what a server's server.json doesn't
// declare but its docs name: an environment variable of a package server's processes, such
// as a URL or a token, or a header Studio sends a remote server. The user adds them; agents
// can't. Each one's value is a field of its own, named <kind>:<name>, so it is kept, checked,
// masked and put in placeholder mode as a declared field is. A colon is in no declared field's
// name: those are {variable} names, environment variable names and header names.

// MaxExtras is how many extra settings a server takes at most.
const MaxExtras = 32

// extraEnvName is what an extra variable may be called.
var extraEnvName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)

// refusedExtraEnv are variables, beyond those agentproto.CheckMCPEnv refuses, that would
// change how a server's program runs: its runtimes' code paths and TLS checks. Names compare
// in upper case, so path is refused as PATH is.
var refusedExtraEnv = []string{"NODE_TLS_REJECT_UNAUTHORIZED", "JAVA_TOOL_OPTIONS", "_JAVA_OPTIONS", "PERL5OPT", "PERL5LIB", "RUBYOPT", "RUBYLIB"}

// refusedExtraEnvPrefixes are prefixes of such variables: Python reads every PYTHON* variable,
// and bash imports BASH_FUNC_* as functions.
var refusedExtraEnvPrefixes = []string{"PYTHON", "BASH_FUNC_"}

// managedHeaders are headers Studio's MCP client sets or its transport manages, beyond
// reservedHeaders: an extra header can't be one.
var managedHeaders = []string{"User-Agent", "Proxy-Authenticate", "Accept-Encoding"}

// IsExtraField tells whether a field holds an extra setting's value.
func IsExtraField(name string) bool { return strings.Contains(name, ":") }

// describeField names a field for the user: an extra one as its variable or header.
func describeField(name string) string {
	switch kind, n, _ := strings.Cut(name, ":"); kind {
	case store.MCPExtraEnv:
		return "environment variable " + n
	case store.MCPExtraHeader:
		return "header " + n
	}
	return "field " + name
}

// ExtraFields are a server's extra settings as fields, all required: an extra without a value
// is removed instead.
func ExtraFields(list []store.MCPExtra) []SetupField {
	out := make([]SetupField, 0, len(list))
	for _, e := range list {
		out = append(out, SetupField{Name: e.Field(), Required: true, Secret: e.Secret, In: e.Kind})
	}
	return out
}

// CheckExtraEnv reports why name can't be an extra variable of a server's processes, or nil.
func CheckExtraEnv(name string) error {
	if !extraEnvName.MatchString(name) {
		return fmt.Errorf("%q isn't a variable name: letters, digits and underscores, not starting with a digit, at most 128", name)
	}
	up := strings.ToUpper(name)
	refused := agentproto.CheckMCPEnv(up) != nil || slices.Contains(refusedExtraEnv, up) ||
		slices.ContainsFunc(refusedExtraEnvPrefixes, func(p string) bool { return strings.HasPrefix(up, p) })
	if refused {
		return fmt.Errorf("Studio sets %s itself, or it would change how the server's program runs", name)
	}
	return nil
}

// CheckExtraHeader reports why name can't be an extra header of a server, or nil. With oauth,
// Studio's own sign-in sends Authorization.
func CheckExtraHeader(name string, oauth bool) error {
	if !httpguts.ValidHeaderFieldName(name) {
		return fmt.Errorf("%q isn't a header name: letters, digits and !#$%%&'*+-.^_`|~, without spaces", name)
	}
	if slices.ContainsFunc(append(slices.Clone(reservedHeaders), managedHeaders...), func(n string) bool { return strings.EqualFold(n, name) }) {
		return fmt.Errorf("Studio sets %s itself, or it never goes to a server", name)
	}
	if oauth && strings.EqualFold(name, "Authorization") {
		return fmt.Errorf("Studio sends Authorization itself, with its sign-in to the server")
	}
	return nil
}

// checkExtras accepts extra settings for server m: variables of a package server or headers of
// a remote one, each named as its kind allows, once, and none the server.json declares (its
// field takes the value instead).
func checkExtras(m store.MCPServer, list []store.MCPExtra) error {
	if len(list) > MaxExtras {
		return invalid("a server takes at most %d extra settings", MaxExtras)
	}
	pkg := IsPackage(m)
	var declared []string
	if pkg {
		p, err := PackageOf(m)
		if err != nil {
			return err
		}
		for _, e := range p.env() {
			declared = append(declared, e.Name)
		}
	} else {
		r, err := RemoteOf(m)
		if err != nil {
			return err
		}
		for _, h := range r.Headers {
			declared = append(declared, h.Name)
		}
	}
	envs := len(declared)
	for i, e := range list {
		switch {
		case e.Kind == store.MCPExtraEnv && !pkg:
			return invalid("variable %s: a remote server runs no process of Studio's; give it a header instead", e.Name)
		case e.Kind == store.MCPExtraHeader && pkg:
			return invalid("header %s: Studio speaks to a package server over stdio; give it an environment variable instead", e.Name)
		case e.Kind == store.MCPExtraEnv:
			if err := CheckExtraEnv(e.Name); err != nil {
				return invalid("variable %s: %v", e.Name, err)
			}
			if IsImage(m) && agentproto.CheckMCPImageEnv(e.Name) != nil {
				return invalid("variable %s: %v", e.Name, agentproto.CheckMCPImageEnv(e.Name))
			}
			if slices.Contains(declared, e.Name) {
				return invalid("variable %s: the server.json declares it, so its field above takes the value", e.Name)
			}
			if slices.ContainsFunc(list[:i], func(o store.MCPExtra) bool { return o.Name == e.Name }) {
				return invalid("variable %s is there twice", e.Name)
			}
			if envs++; envs > agentproto.MaxMCPEnv {
				return invalid("a server's process takes at most %d environment variables", agentproto.MaxMCPEnv)
			}
		case e.Kind == store.MCPExtraHeader:
			if err := CheckExtraHeader(e.Name, m.Auth == "oauth"); err != nil {
				return invalid("header %s: %v", e.Name, err)
			}
			same := func(o string) bool { return strings.EqualFold(o, e.Name) }
			if slices.ContainsFunc(declared, same) {
				return invalid("header %s: the server.json declares it, so its field above takes the value", e.Name)
			}
			if slices.ContainsFunc(list[:i], func(o store.MCPExtra) bool { return same(o.Name) }) {
				return invalid("header %s is there twice", e.Name)
			}
		default:
			return invalid("extra setting %s: kind %q, want env or header", e.Name, e.Kind)
		}
	}
	return nil
}

// withExtraEnv adds the extra variables with a value to a process's environment.
func withExtraEnv(env map[string]string, list []store.MCPExtra, values map[string]string) map[string]string {
	for _, e := range list {
		if v := values[e.Field()]; e.Kind == store.MCPExtraEnv && v != "" {
			env[e.Name] = v
		}
	}
	return env
}

// resolveServer fills a remote's URL and headers in with field values, and adds its extra
// headers. With a sign-in, Authorization is the sign-in's alone.
func resolveServer(r Remote, list []store.MCPExtra, values map[string]string, login bool) (string, http.Header, error) {
	u, h, err := resolve(r, values)
	if err != nil {
		return "", nil, err
	}
	for _, e := range list {
		v := values[e.Field()]
		if e.Kind != store.MCPExtraHeader || v == "" || login && strings.EqualFold(e.Name, "Authorization") {
			continue
		}
		if !httpguts.ValidHeaderFieldValue(v) {
			return "", nil, invalid("header %s: not a header value", e.Name)
		}
		h.Set(e.Name, v)
	}
	return u, h, nil
}

// declaredSecrets counts the secret fields of the server.json that take a secret, leaving the
// extra settings' out: those don't change how Studio signs in.
func declaredSecrets(secrets map[string]string) int {
	n := 0
	for name := range secrets {
		if !IsExtraField(name) {
			n++
		}
	}
	return n
}

// headerAuth tells whether a remote server signs in with what Studio sends it: a secret field
// its server.json declares, or an Authorization header among its extras. Another extra secret,
// such as an X-Api-Key or a tenant's header, goes along with whatever signs in: it leaves the
// server's sign-in to OAuth, so Sign in stays offered.
func headerAuth(m store.MCPServer) bool {
	return declaredSecrets(m.Secrets) > 0 || hasExtraHeader(m, "Authorization")
}

// hasExtraHeader tells whether a server sends an extra header of that name.
func hasExtraHeader(m store.MCPServer, name string) bool {
	return slices.ContainsFunc(m.Extras, func(e store.MCPExtra) bool { return e.Kind == store.MCPExtraHeader && strings.EqualFold(e.Name, name) })
}

// applyExtras gives next another list of extras. A setting that goes, or turns from a value
// into a secret or back, loses its value.
func applyExtras(next *store.MCPServer, list []store.MCPExtra) {
	for _, old := range next.Extras {
		i := slices.IndexFunc(list, func(e store.MCPExtra) bool { return e.Field() == old.Field() })
		if i >= 0 && list[i].Secret == old.Secret {
			continue
		}
		delete(next.FieldValues, old.Field())
		delete(next.Secrets, old.Field())
		delete(next.PlaceholderHosts, old.Field())
		delete(next.Placeholders, old.Field())
	}
	next.Extras = slices.Clone(list)
	if next.Extras == nil {
		next.Extras = []store.MCPExtra{}
	}
}
