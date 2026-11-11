package workflow

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// DecodeStored upgrades persisted project definitions to the current contract.
// New API/YAML submissions remain strict and must use the current shape.
func DecodeStored(data []byte) (Config, error) {
	var root map[string]any
	if err := json.Unmarshal(data, &root); err != nil {
		return Config{}, err
	}
	spec, _ := root["spec"].(map[string]any)
	workflows, _ := spec["workflows"].(map[string]any)
	var legacyAgent map[string]any
	runtime, _ := spec["agentRuntime"].(map[string]any)
	paseo, _ := runtime["paseo"].(map[string]any)
	for _, raw := range workflows {
		w, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if stages, ok := w["stages"].(map[string]any); ok {
			names := make([]string, 0, len(stages))
			for name := range stages {
				names = append(names, name)
			}
			sort.Strings(names)
			list := make([]any, 0, len(names))
			for _, name := range names {
				stage, ok := stages[name].(map[string]any)
				if !ok {
					return Config{}, fmt.Errorf("invalid stored stage %q", name)
				}
				stage["name"] = name
				if paseo != nil && stage["terminal"] != true && name != "backlog" {
					stage["agent"] = "developer"
					legacyAgent = paseo
				}
				list = append(list, stage)
			}
			w["stages"] = list
		}
		transitions, _ := w["transitions"].([]any)
		for _, raw := range transitions {
			t, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			if v, ok := t["verification"].(map[string]any); ok {
				for k, val := range v {
					t[k] = val
				}
				delete(t, "verification")
			}
			checks, _ := t["checks"].([]any)
			kept := make([]any, 0, len(checks))
			for _, raw := range checks {
				c, ok := raw.(map[string]any)
				if !ok {
					continue
				}
				if c["kind"] == "human-approval" {
					gates, _ := t["gates"].([]any)
					t["gates"] = append(gates, map[string]any{"name": c["name"]})
				} else {
					kept = append(kept, c)
				}
			}
			if len(checks) > 0 {
				t["checks"] = kept
			}
		}
	}
	if legacyAgent != nil {
		kind, _ := legacyAgent["provider"].(string)
		if kind == "" {
			kind = "codex"
		}
		settings := map[string]any{}
		for _, key := range []string{"model", "thinking", "mode"} {
			if value, ok := legacyAgent[key]; ok {
				settings[key] = value
			}
		}
		spec["agents"] = []any{map[string]any{"name": "developer", "provider": map[string]any{"kind": kind, kind: settings}}}
	}
	for _, key := range []string{"provider", "model", "thinking", "mode"} {
		delete(paseo, key)
	}
	// Projects stored before spec.repository existed keep the repository their
	// Paseo project key names.
	if repository, _ := spec["repository"].(string); repository == "" {
		if key, _ := paseo["projectKey"].(string); strings.HasPrefix(key, "remote:") {
			if _, err := ParseRepository(strings.TrimPrefix(key, "remote:")); err == nil {
				spec["repository"] = strings.TrimPrefix(key, "remote:")
			}
		}
	}
	upgraded, err := json.Marshal(root)
	if err != nil {
		return Config{}, err
	}
	var c Config
	if err := json.Unmarshal(upgraded, &c); err != nil {
		return Config{}, err
	}
	return c.Normalized(), nil
}
