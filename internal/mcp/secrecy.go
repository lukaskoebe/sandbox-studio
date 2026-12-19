package mcp

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
)

// switchSecret turns fields of a server.json into secret ones (true), which Studio keeps in its
// vault, or plain values (false), in the entry target names: an environment variable's field
// of a package, or a header's of a remote. The rest of the server.json stays as it was. A field
// that also goes on the command line or in the URL can't be secret, and is refused.
func switchSecret(raw json.RawMessage, target string, set map[string]bool) (json.RawMessage, error) {
	if len(set) == 0 {
		return raw, nil
	}
	var doc map[string]any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&doc); err != nil {
		return nil, fmt.Errorf("the server.json: %w", err)
	}
	kind, n, _ := strings.Cut(target, ":")
	list, entries := "remotes", "headers"
	if kind == "package" {
		list, entries = "packages", "environmentVariables"
	}
	items, _ := doc[list].([]any)
	i, err := strconv.Atoi(n)
	if err != nil || i < 0 || i >= len(items) {
		return nil, invalid("target %q: the server.json has %d %s", target, len(items), list)
	}
	item, _ := items[i].(map[string]any)
	ents, _ := item[entries].([]any)
	if kind == "package" {
		more, err := declareRuntimeEnv(raw, i, set)
		if err != nil {
			return nil, err
		}
		if len(more) > 0 {
			ents = append(ents, more...)
			item[entries] = ents
		}
	}
	for _, name := range slices.Sorted(maps.Keys(set)) {
		found := false
		for _, e := range ents {
			em, ok := e.(map[string]any)
			if !ok {
				continue
			}
			value, _ := em["value"].(string)
			if value == "" {
				if em["name"] == name {
					em["isSecret"] = set[name]
					found = true
				}
				continue
			}
			refs := variable.FindAllStringSubmatch(value, -1)
			if !slices.ContainsFunc(refs, func(m []string) bool { return m[1] == name }) {
				continue
			}
			vars, _ := em["variables"].(map[string]any)
			if vars == nil {
				vars = map[string]any{}
				em["variables"] = vars
			}
			// A secret header makes all its parts secret (Remote.Fields), and a registry entry
			// may leave a header's variable out, which then takes the header's: each part gets
			// its own instead, so switching one leaves the others as they were.
			header := kind != "package"
			headerSecret := header && em["isSecret"] == true
			for _, m := range refs {
				v, ok := vars[m[1]].(map[string]any)
				if !ok {
					v = map[string]any{}
					if header {
						for _, k := range []string{"description", "isRequired"} {
							if x, ok := em[k]; ok {
								v[k] = x
							}
						}
					}
					vars[m[1]] = v
				}
				if headerSecret {
					v["isSecret"] = true
				}
			}
			vars[name].(map[string]any)["isSecret"] = set[name]
			if header {
				em["isSecret"] = false // its parts say, each for itself
			}
			found = true
		}
		if !found {
			return nil, invalid("%s isn't a field of an environment variable or a header of the server.json, so it can't be switched between a value and a secret", name)
		}
	}
	out, err := json.Marshal(doc)
	if err != nil {
		return nil, err
	}
	var sj ServerJSON
	if err := json.Unmarshal(out, &sj); err != nil {
		return nil, err
	}
	var fields []SetupField
	if kind == "package" {
		if err := checkPackage(sj.Packages[i]); err != nil {
			return nil, invalid("%v", err)
		}
		fields = sj.Packages[i].Fields()
	} else {
		if err := checkRemote(sj.Remotes[i]); err != nil {
			return nil, invalid("%v", err)
		}
		fields = sj.Remotes[i].Fields()
	}
	for name, secret := range set {
		if f, ok := findField(fields, name); !ok || f.Secret != secret {
			return nil, invalid("%s also goes on the server's command line or in its URL, where Studio puts no secrets: it stays a value", name)
		}
	}
	return out, nil
}

// declareRuntimeEnv is package i's variables that only its docker options name and whose field
// set switches, as entries of environmentVariables, which win over the options.
func declareRuntimeEnv(raw json.RawMessage, i int, set map[string]bool) ([]any, error) {
	var sj ServerJSON
	if err := json.Unmarshal(raw, &sj); err != nil || i >= len(sj.Packages) {
		return nil, err
	}
	p := sj.Packages[i]
	var out []any
	for _, e := range p.env()[len(p.EnvironmentVariables):] {
		names := []string{e.Name}
		for _, m := range variable.FindAllStringSubmatch(e.Value, -1) {
			names = append(names, m[1])
		}
		if !slices.ContainsFunc(names, func(n string) bool { _, ok := set[n]; return ok }) {
			continue
		}
		b, err := json.Marshal(e)
		if err != nil {
			return nil, err
		}
		var m map[string]any
		if err := json.Unmarshal(b, &m); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, nil
}

// switchParsed switches fields of custom JSON's server.json for the setup of target
// (switchSecret).
func switchParsed(p *Parsed, target string, set map[string]bool) error {
	if len(set) == 0 {
		return nil
	}
	raw, err := switchSecret(p.ServerJSON, target, set)
	if err != nil {
		return err
	}
	var sj ServerJSON
	if err := json.Unmarshal(raw, &sj); err != nil {
		return err
	}
	p.ServerJSON, p.Server = raw, sj
	return nil
}
