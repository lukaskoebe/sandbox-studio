package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
)

// secretNote is the note of a secret Studio made for a server's field or extra setting.
// Deleting the server deletes the secrets with this note, and only those.
func secretNote(slug, field string) string {
	d := describeField(field)
	return strings.ToUpper(d[:1]) + d[1:] + " of MCP server " + slug
}

// setupError is why a setup or a change couldn't connect, as the user reads it. Secret values
// are masked: a URL can hold them too.
func setupError(u string, err error, secrets [][]byte) error {
	if errors.Is(err, ErrUnauthorized) {
		return invalid("%v; check the values given", maskErr(err, secrets))
	}
	return invalid("Studio couldn't connect to %s and list its tools: %v", mask([]byte(u), secrets), maskErr(err, secrets))
}

// RemoteOf returns the server.json entry a server uses.
func RemoteOf(m store.MCPServer) (Remote, error) {
	var sj ServerJSON
	if err := json.Unmarshal(m.ServerJSON, &sj); err != nil {
		return Remote{}, fmt.Errorf("server %s: %w", m.Slug, err)
	}
	return remoteOf(sj, m.Target)
}

// DisplayURL is a server's URL with its field values filled in, a secret one as asterisks.
func DisplayURL(m store.MCPServer) string {
	r, err := RemoteOf(m)
	if err != nil {
		return ""
	}
	return variable.ReplaceAllStringFunc(r.URL, func(v string) string {
		name := v[1 : len(v)-1]
		if _, ok := m.Secrets[name]; ok {
			return "****"
		}
		return url.PathEscape(m.FieldValues[name])
	})
}

// Change is what PATCH changes of a server; nil and empty leave a part as it is.
type Change struct {
	Title *string
	// Off turns the server off: its computers lose it, and it is no longer called.
	Off *bool
	// Values are new field values; a secret field's replaces its secret's value, and an empty
	// one clears a field that isn't required.
	Values map[string]string
	// SecretIDs point secret fields at other secrets of the environment.
	SecretIDs map[string]string
	// Placeholders put a package server's secret fields in placeholder mode with these hosts,
	// or back in value mode with none, by field.
	Placeholders map[string][]string
	// Companions replace a package server's companion programs. A new one, or one whose source
	// changed, runs after a reinstall; a change of its arguments, environment or mode applies at
	// once.
	Companions *[]store.MCPCompanion
	// Extras replace the server's extra settings. A new one's value, or a changed one's, is in
	// Values, SecretIDs and Placeholders under its field.
	Extras *[]store.MCPExtra
	// SecretFields switch fields of an environment variable or a header of the server.json
	// between a secret (true) and a plain value (false). A field keeps its value, unless Values
	// or SecretIDs give another: a plain one goes into a secret Studio makes, and the value of
	// a secret Studio made becomes plain, while the secret goes.
	SecretFields map[string]bool
}

// serverFields lists what a server's setup takes, of its remote or its package, and its extra
// settings.
func serverFields(m store.MCPServer) ([]SetupField, error) {
	var fields []SetupField
	if IsPackage(m) {
		p, err := PackageOf(m)
		if err != nil {
			return nil, err
		}
		fields = p.Fields()
	} else {
		r, err := RemoteOf(m)
		if err != nil {
			return nil, err
		}
		fields = r.Fields()
	}
	return append(fields, ExtraFields(m.Extras)...), nil
}

// Update changes a server. New field values, secrets or extra settings of a remote server are
// tried first: Studio connects with them and lists the tools, and changes nothing if that
// fails. A package server's processes start again with them at the next call.
func (s *Service) Update(ctx context.Context, secrets SecretStore, m store.MCPServer, c Change) (store.MCPServer, error) {
	next := m
	next.FieldValues = maps.Clone(m.FieldValues)
	next.Secrets = maps.Clone(m.Secrets)
	next.PlaceholderHosts = maps.Clone(m.PlaceholderHosts)
	next.Placeholders = maps.Clone(m.Placeholders)
	if next.FieldValues == nil {
		next.FieldValues = map[string]string{}
	}
	if next.Secrets == nil {
		next.Secrets = map[string]string{}
	}
	if next.PlaceholderHosts == nil {
		next.PlaceholderHosts, next.Placeholders = map[string][]string{}, map[string]string{}
	}
	if (c.Off != nil || c.Companions != nil) && s.Installing(m.ID) {
		return m, ErrInstalling
	}
	if c.Companions != nil {
		if !IsPackage(m) {
			return m, invalid("companion programs run next to a package server's processes: a remote server has none")
		}
		list, err := s.checkCompanions(ctx, m, *c.Companions)
		if err != nil {
			return m, err
		}
		next.Companions = list
	}
	if c.Extras != nil {
		if err := checkExtras(m, *c.Extras); err != nil {
			return m, err
		}
		applyExtras(&next, *c.Extras)
	}
	values := c.Values
	if len(c.SecretFields) > 0 {
		var err error
		if values, err = s.switchFields(ctx, &next, c); err != nil {
			return m, err
		}
	}
	if len(c.Placeholders) > 0 {
		if !IsPackage(m) {
			return m, invalid("placeholder mode is for a package's secret fields: a remote server's secrets never leave Studio")
		}
		fields, err := serverFields(next)
		if err != nil {
			return m, err
		}
		if err := setPlaceholders(&next, fields, c.Placeholders); err != nil {
			return m, err
		}
	}
	if c.Title != nil {
		if *c.Title == "" {
			return m, invalid("a server needs a title")
		}
		next.Title = *c.Title
	}
	if c.Off != nil {
		switch {
		case *c.Off:
			next.Status, next.StatusNote = "off", ""
		case m.Status == "off" && IsPackage(m) && (m.Install == nil || m.Install.Path == ""):
			next.Status, next.StatusNote = "failed", "Not installed: reinstall the server"
		case m.Status == "off":
			next.Status, next.StatusNote = "ready", ""
		}
	}
	reconnect := len(values) > 0 || len(c.SecretIDs) > 0 || c.Extras != nil || len(c.SecretFields) > 0
	newValues := map[string]string{} // secret fields' new values
	if reconnect {
		fields, err := serverFields(next)
		if err != nil {
			return m, err
		}
		field := func(name string) (SetupField, error) {
			i := slices.IndexFunc(fields, func(f SetupField) bool { return f.Name == name })
			if i < 0 && IsExtraField(name) {
				return SetupField{}, invalid("the server has no %s: add it to its extra settings first", describeField(name))
			}
			if i < 0 {
				return SetupField{}, invalid("the server has no field %s", name)
			}
			return fields[i], nil
		}
		for name, v := range values {
			f, err := field(name)
			if err != nil {
				return m, err
			}
			switch {
			case f.Secret && v != "":
				newValues[name] = v
			case f.Secret:
				delete(next.Secrets, name)
			case v == "":
				delete(next.FieldValues, name)
			default:
				next.FieldValues[name] = v
			}
		}
		for name, id := range c.SecretIDs {
			f, err := field(name)
			if err != nil {
				return m, err
			}
			if !f.Secret {
				return m, invalid("%s is not a secret field", describeField(name))
			}
			if err := s.fieldSecret(ctx, m.EnvironmentID, name, id); err != nil {
				return m, err
			}
			next.Secrets[name] = id
			delete(newValues, name)
		}
		// The values as Studio will send them, to check and to connect with.
		given := maps.Clone(next.FieldValues)
		var secretValues [][]byte
		for name, id := range next.Secrets {
			v, err := s.Vault.Value(ctx, m.EnvironmentID, id)
			if err != nil {
				return m, fmt.Errorf("the secret of field %s: %w", name, err)
			}
			given[name] = v
		}
		for name, v := range newValues {
			given[name] = v
		}
		for _, f := range fields {
			if f.Secret && given[f.Name] != "" {
				secretValues = append(secretValues, []byte(given[f.Name]))
			}
		}
		values, err := checkFields(fields, given)
		if err != nil {
			return m, err
		}
		// A remote server is tried with the new values; a package server would need its
		// broker VM, so its next call tries them. Studio's sign-in stays the server's unless a
		// field of its server.json now takes a secret: extra headers go along with it.
		oauth := m.Auth == "oauth" && declaredSecrets(next.Secrets)+declaredSecrets(newValues) == 0
		var tools []*sdk.Tool
		if !IsPackage(m) {
			r, err := RemoteOf(m)
			if err != nil {
				return m, err
			}
			u, h, err := resolveServer(r, next.Extras, values, oauth)
			if err != nil {
				return m, err
			}
			e := endpoint{Kind: r.Type, URL: u, Headers: h, Secrets: secretValues, envID: m.EnvironmentID}
			if oauth {
				e.login = &loginSource{s: s, m: m}
			}
			if tools, err = s.listEndpoint(ctx, e); err != nil {
				return m, setupError(u, err, secretValues)
			}
		}
		// New secret values replace the value of a secret Studio made for the field, or go
		// into a new one.
		for name, v := range newValues {
			if id := m.Secrets[name]; id != "" && s.ownSecret(ctx, m, name, id) {
				if _, err := secrets.Update(ctx, m.EnvironmentID, id, &v, nil, secretNote(m.Slug, name), nil); err != nil {
					return m, fmt.Errorf("storing field %s: %w", name, err)
				}
				next.Secrets[name] = id
				continue
			}
			sec, err := secrets.Create(ctx, store.Secret{EnvironmentID: m.EnvironmentID, Name: uniqueSecretName(ctx, s.Store, m.EnvironmentID, secretName(m.Slug, name)),
				StudioOnly: true, Note: secretNote(m.Slug, name)}, v)
			if err != nil {
				return m, fmt.Errorf("storing field %s: %w", name, err)
			}
			next.Secrets[name] = sec.ID
		}
		if !IsPackage(m) {
			switch {
			case oauth:
			case headerAuth(next):
				next.Auth = "header"
			default:
				next.Auth = "none"
			}
			if next.Status != "off" {
				next.Status, next.StatusNote = "ready", ""
			}
			defer func() {
				// The tools as the new credentials list them: a difference raises the card.
				if fresh, err := s.Store.MCPServer(context.WithoutCancel(ctx), m.EnvironmentID, m.ID); err == nil {
					_, _ = s.Sync(context.WithoutCancel(ctx), fresh, tools)
				}
			}()
		}
	}
	var made []string
	if c.Companions != nil {
		var err error
		if next.Companions, made, err = s.keepCompanionValues(ctx, secrets, m, next.Companions, nil); err != nil {
			s.forget(ctx, secrets, m.EnvironmentID, made)
			return m, err
		}
	}
	out, err := s.Store.UpdateMCPServer(ctx, next)
	if err != nil {
		s.forget(ctx, secrets, m.EnvironmentID, made)
		return m, err
	}
	if c.Companions != nil || c.Off != nil {
		s.syncCompanions(ctx, out)
	}
	// Secrets Studio kept for companions' variables that no longer use them go.
	if c.Companions != nil {
		for _, id := range s.ownCompanionSecrets(ctx, m, next.Companions) {
			if err := secrets.Delete(ctx, m.EnvironmentID, id); err != nil {
				s.log().Warn("removing a companion's old secret", "mcp", m.Slug, "secret", id, "err", err)
			}
		}
	}
	// Secrets Studio made for fields that now use another, or none, go.
	for name, id := range m.Secrets {
		if next.Secrets[name] != id && s.ownSecret(ctx, m, name, id) {
			if err := secrets.Delete(ctx, m.EnvironmentID, id); err != nil {
				s.log().Warn("removing an MCP server's old secret", "mcp", m.Slug, "secret", id, "err", err)
			}
		}
	}
	s.Changed(m.EnvironmentID, m.ID)
	return out, nil
}

// switchFields switches fields of next's server.json between a secret and a plain value
// (Change.SecretFields), and returns the values c gives with those a switched field keeps: a
// plain value that turns secret, for a new secret to hold. One turning plain takes the value of
// the secret Studio made for it; a secret of the user's own stays theirs, and its value isn't
// copied out of the vault: the field then needs a value in c.Values.
func (s *Service) switchFields(ctx context.Context, next *store.MCPServer, c Change) (map[string]string, error) {
	before, err := serverFields(*next)
	if err != nil {
		return nil, err
	}
	raw, err := switchSecret(next.ServerJSON, next.Target, c.SecretFields)
	if err != nil {
		return nil, err
	}
	next.ServerJSON = raw
	values := maps.Clone(c.Values)
	if values == nil {
		values = map[string]string{}
	}
	for _, name := range slices.Sorted(maps.Keys(c.SecretFields)) {
		secret := c.SecretFields[name]
		f, _ := findField(before, name)
		if f.Secret == secret {
			continue
		}
		_, given := values[name]
		if secret {
			if v := next.FieldValues[name]; v != "" && !given && c.SecretIDs[name] == "" {
				values[name] = v
			}
			delete(next.FieldValues, name)
			continue
		}
		id := next.Secrets[name]
		delete(next.Secrets, name)
		delete(next.Placeholders, name)
		delete(next.PlaceholderHosts, name)
		if given || id == "" {
			continue
		}
		if !s.ownSecret(ctx, *next, name, id) {
			return nil, invalid("%s takes a secret of your own, whose value Studio doesn't copy out of the vault: give the field's value to make it a plain one", name)
		}
		v, err := s.Vault.Value(ctx, next.EnvironmentID, id)
		if err != nil {
			return nil, fmt.Errorf("the secret of field %s: %w", name, err)
		}
		next.FieldValues[name] = v
	}
	return values, nil
}

// ownSecret tells whether Studio made the secret for the server's field.
func (s *Service) ownSecret(ctx context.Context, m store.MCPServer, field, id string) bool {
	sec, err := s.Store.SecretByID(ctx, m.EnvironmentID, id)
	return err == nil && sec.StudioOnly && sec.Note == secretNote(m.Slug, field)
}

// uniqueSecretName is name, or name with a number when the environment has a secret of that
// name.
func uniqueSecretName(ctx context.Context, st *store.Store, envID, name string) string {
	list, err := st.Secrets(ctx, envID)
	if err != nil {
		return name
	}
	taken := func(n string) bool {
		return slices.ContainsFunc(list, func(sec store.Secret) bool { return sec.Name == n })
	}
	out := name
	for i := 2; taken(out) && i < 100; i++ {
		out = fmt.Sprintf("%s_%d", name, i)
	}
	return out
}

// Delete removes a server, the secrets Studio made for its fields and companions, and its
// sessions. Its computers lose it with their next config. A package server's install stops,
// and its broker VM goes with its disks and network rules.
func (s *Service) Delete(ctx context.Context, secrets SecretStore, m store.MCPServer) error {
	if IsPackage(m) {
		s.stopInstall(m.ID)
		s.closeServer(m.ID)
		s.dropCompanions(m.ID)
		if s.Brokers != nil {
			if err := s.Brokers.RemoveBroker(ctx, m.EnvironmentID, m.ID); err != nil {
				return fmt.Errorf("removing the broker VM: %w", err)
			}
		}
		s.mu.Lock()
		delete(s.brokers.used, m.ID)
		delete(s.brokers.locks, m.ID)
		s.mu.Unlock()
	}
	var own []string
	for name, id := range m.Secrets {
		if s.ownSecret(ctx, m, name, id) {
			own = append(own, id)
		}
	}
	own = append(own, s.loginSecretIDs(ctx, m)...)
	own = append(own, s.ownCompanionSecrets(ctx, m, nil)...)
	s.endWatchesOf(ctx, m, stopped(store.CauseDeleted, fmt.Sprintf("the user deleted %s", m.Slug)))
	if err := s.Store.DeleteMCPServer(ctx, m.EnvironmentID, m.ID); err != nil {
		return err
	}
	for _, id := range own {
		if err := secrets.Delete(ctx, m.EnvironmentID, id); err != nil {
			s.log().Warn("removing a deleted MCP server's secret", "mcp", m.Slug, "secret", id, "err", err)
		}
	}
	s.Changed(m.EnvironmentID, m.ID)
	return nil
}
