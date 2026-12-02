// Copyright Red Hat
// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strconv"
	"strings"
)

// MatchRequest compares a recorded request against an expectation. JSON uses
// subset semantics: keys present in the expectation must match, extra keys in
// the actual body are ignored.
func MatchRequest(req Request, want RequestAssert) error {
	if want.Method != "" && !strings.EqualFold(want.Method, req.Method) {
		return fmt.Errorf("method %s, want %s", req.Method, want.Method)
	}
	if want.Path != "" && req.Path != want.Path && !samePattern(want.Path, req.Path) {
		return fmt.Errorf("path %s, want %s", req.Path, want.Path)
	}
	if len(want.JSON) == 0 {
		return nil
	}
	var actual map[string]any
	if err := json.Unmarshal(req.Body, &actual); err != nil {
		return fmt.Errorf("request body is not JSON: %v (body: %s)", err, string(req.Body))
	}
	return subset(actual, want.JSON, "")
}

// FindRequests returns the recorded requests matching method and path.
func FindRequests(reqs []Request, want RequestAssert) []Request {
	var out []Request
	for _, req := range reqs {
		if want.Method != "" && !strings.EqualFold(want.Method, req.Method) {
			continue
		}
		if want.Path != "" && req.Path != want.Path && !samePattern(want.Path, req.Path) {
			continue
		}
		out = append(out, req)
	}
	return out
}

// StateGet resolves a path of the form resource.<type>.<name>[.<attr>...]
// against `terraform show -json` output, searching child modules too.
func StateGet(state map[string]any, path string) (any, bool) {
	parts := strings.Split(path, ".")
	if len(parts) < 3 || parts[0] != "resource" {
		return nil, false
	}
	resource, ok := findResource(state, parts[1], parts[2])
	if !ok {
		return nil, false
	}
	var current any = resource
	for _, step := range parts[3:] {
		switch typed := current.(type) {
		case map[string]any:
			next, ok := typed[step]
			if !ok {
				return nil, false
			}
			current = next
		case []any:
			index, err := strconv.Atoi(step)
			if err != nil || index < 0 || index >= len(typed) {
				return nil, false
			}
			current = typed[index]
		default:
			return nil, false
		}
	}
	return current, true
}

// MatchState compares a state value against an expectation.
func MatchState(state map[string]any, want StateAssert) error {
	got, ok := StateGet(state, want.Path)
	if want.Absent {
		if ok {
			return fmt.Errorf("%s must be absent, got %v", want.Path, got)
		}
		return nil
	}
	if !ok {
		return fmt.Errorf("%s not found in state", want.Path)
	}
	if !equalJSON(got, want.Equals) {
		return fmt.Errorf("%s = %v, want %v", want.Path, got, want.Equals)
	}
	return nil
}

func samePattern(pattern, actual string) bool {
	return route{segments: splitPath(pattern)}.matches("", actual)
}

func subset(actual, want map[string]any, prefix string) error {
	for key, wantValue := range want {
		path := strings.TrimPrefix(prefix+"."+key, ".")
		gotValue, ok := actual[key]
		if !ok {
			return fmt.Errorf("missing %s (body: %s)", path, mustJSON(actual))
		}
		wantMap, wantIsMap := wantValue.(map[string]any)
		gotMap, gotIsMap := gotValue.(map[string]any)
		if wantIsMap && gotIsMap {
			if err := subset(gotMap, wantMap, path); err != nil {
				return err
			}
			continue
		}
		if !equalJSON(gotValue, wantValue) {
			return fmt.Errorf("%s = %v, want %v", path, gotValue, wantValue)
		}
	}
	return nil
}

// equalJSON compares values after a JSON round trip so int/float64 differences
// from YAML and encoding/json do not matter.
func equalJSON(a, b any) bool {
	return reflect.DeepEqual(normalizeJSON(a), normalizeJSON(b))
}

func normalizeJSON(v any) any {
	data, err := json.Marshal(v)
	if err != nil {
		return v
	}
	var out any
	if err := json.Unmarshal(data, &out); err != nil {
		return v
	}
	return out
}

func mustJSON(v any) string {
	data, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprintf("%v", v)
	}
	return string(data)
}

func findResource(state map[string]any, resourceType, name string) (map[string]any, bool) {
	values, ok := state["values"].(map[string]any)
	if !ok {
		return nil, false
	}
	root, ok := values["root_module"].(map[string]any)
	if !ok {
		return nil, false
	}
	return findInModule(root, resourceType, name)
}

func findInModule(module map[string]any, resourceType, name string) (map[string]any, bool) {
	if resources, ok := module["resources"].([]any); ok {
		for _, item := range resources {
			resource, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if resource["type"] == resourceType && resource["name"] == name {
				values, _ := resource["values"].(map[string]any)
				return values, true
			}
		}
	}
	if children, ok := module["child_modules"].([]any); ok {
		for _, item := range children {
			child, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if found, ok := findInModule(child, resourceType, name); ok {
				return found, true
			}
		}
	}
	return nil, false
}
