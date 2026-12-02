// Copyright Red Hat
// SPDX-License-Identifier: Apache-2.0

package conformance

import (
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
)

// Attribute is one normalised schema attribute or block.
type Attribute struct {
	Type       string
	Required   bool
	Optional   bool
	Computed   bool
	HasDefault bool
	Default    any
	IsBlock    bool
}

func (a Attribute) String() string {
	parts := []string{a.Type}
	if a.IsBlock {
		parts = append(parts, "block")
	}
	if a.Required {
		parts = append(parts, "required")
	}
	if a.Optional {
		parts = append(parts, "optional")
	}
	if a.Computed {
		parts = append(parts, "computed")
	}
	if a.HasDefault {
		parts = append(parts, "default="+mustJSON(a.Default))
	}
	return strings.Join(parts, " ")
}

// NormalizedSchema maps resource type -> dotted attribute path -> attribute.
type NormalizedSchema struct {
	Resources map[string]map[string]Attribute
}

// SchemaChange is one difference between two normalised schemas.
type SchemaChange struct {
	Resource string
	Path     string
	Kind     string
	Before   Attribute
	After    Attribute
}

// Breaking reports whether a consumer's existing configuration would stop
// working or silently change meaning.
func (c SchemaChange) Breaking() bool {
	switch c.Kind {
	case "removed", "type_changed", "block_to_attribute":
		return true
	case "required_changed":
		return !c.Before.Required && c.After.Required
	}
	return false
}

// NormalizeSchema flattens `terraform providers schema -json` into comparable
// attribute paths, dropping descriptions and key order.
func NormalizeSchema(raw map[string]any) NormalizedSchema {
	out := NormalizedSchema{Resources: map[string]map[string]Attribute{}}
	providers, _ := raw["provider_schemas"].(map[string]any)
	for _, providerValue := range providers {
		provider, _ := providerValue.(map[string]any)
		resources, _ := provider["resource_schemas"].(map[string]any)
		for resourceType, resourceValue := range resources {
			resource, _ := resourceValue.(map[string]any)
			block, _ := resource["block"].(map[string]any)
			attrs := map[string]Attribute{}
			flattenBlock(block, "", attrs)
			out.Resources[resourceType] = attrs
		}
	}
	return out
}

func flattenBlock(block map[string]any, prefix string, out map[string]Attribute) {
	if block == nil {
		return
	}
	if attributes, ok := block["attributes"].(map[string]any); ok {
		for name, attrValue := range attributes {
			attr, _ := attrValue.(map[string]any)
			out[prefix+name] = newAttribute(attr, false)
		}
	}
	if blockTypes, ok := block["block_types"].(map[string]any); ok {
		for name, blockValue := range blockTypes {
			bt, _ := blockValue.(map[string]any)
			nested, _ := bt["block"].(map[string]any)
			nesting, _ := bt["nesting_mode"].(string)
			path := prefix + name
			out[path] = Attribute{Type: nesting, IsBlock: true,
				Required: boolOf(bt, "min_items") && intOf(bt, "min_items") > 0}
			flattenBlock(nested, path+".", out)
		}
	}
}

func newAttribute(raw map[string]any, isBlock bool) Attribute {
	attr := Attribute{
		Type:     normalizeType(raw["type"]),
		Required: boolValue(raw["required"]),
		Optional: boolValue(raw["optional"]),
		Computed: boolValue(raw["computed"]),
		IsBlock:  isBlock,
	}
	if value, ok := raw["default"]; ok {
		attr.HasDefault = true
		attr.Default = normalizeJSON(value)
	}
	return attr
}

func normalizeType(value any) string {
	switch typed := value.(type) {
	case string:
		return typed
	case nil:
		return ""
	default:
		data, err := json.Marshal(typed)
		if err != nil {
			return fmt.Sprintf("%v", typed)
		}
		return string(data)
	}
}

func boolValue(value any) bool {
	b, _ := value.(bool)
	return b
}

func boolOf(raw map[string]any, key string) bool {
	_, ok := raw[key]
	return ok
}

func intOf(raw map[string]any, key string) int {
	if f, ok := raw[key].(float64); ok {
		return int(f)
	}
	return 0
}

// DiffSchema compares two normalised schemas, sorted by resource and path.
func DiffSchema(base, next NormalizedSchema) []SchemaChange {
	var changes []SchemaChange
	for resourceType, baseAttrs := range base.Resources {
		nextAttrs, ok := next.Resources[resourceType]
		if !ok {
			for path, attr := range baseAttrs {
				changes = append(changes, SchemaChange{Resource: resourceType, Path: path, Kind: "removed", Before: attr})
			}
			continue
		}
		for path, before := range baseAttrs {
			after, exists := nextAttrs[path]
			if !exists {
				changes = append(changes, SchemaChange{Resource: resourceType, Path: path, Kind: "removed", Before: before})
				continue
			}
			if before.IsBlock != after.IsBlock {
				changes = append(changes, SchemaChange{Resource: resourceType, Path: path, Kind: "block_to_attribute", Before: before, After: after})
				continue
			}
			if before.Type != after.Type {
				changes = append(changes, SchemaChange{Resource: resourceType, Path: path, Kind: "type_changed", Before: before, After: after})
				continue
			}
			if before.Required != after.Required {
				changes = append(changes, SchemaChange{Resource: resourceType, Path: path, Kind: "required_changed", Before: before, After: after})
			}
			if before.HasDefault != after.HasDefault || !equalJSON(before.Default, after.Default) {
				changes = append(changes, SchemaChange{Resource: resourceType, Path: path, Kind: "default_changed", Before: before, After: after})
			}
		}
		for path, after := range nextAttrs {
			if _, exists := baseAttrs[path]; !exists {
				changes = append(changes, SchemaChange{Resource: resourceType, Path: path, Kind: "added", After: after})
			}
		}
	}
	for resourceType, nextAttrs := range next.Resources {
		if _, ok := base.Resources[resourceType]; ok {
			continue
		}
		for path, attr := range nextAttrs {
			changes = append(changes, SchemaChange{Resource: resourceType, Path: path, Kind: "added", After: attr})
		}
	}
	changes = dropChildrenOfRestructuredBlocks(changes)
	sort.Slice(changes, func(i, j int) bool {
		if changes[i].Resource != changes[j].Resource {
			return changes[i].Resource < changes[j].Resource
		}
		if changes[i].Path != changes[j].Path {
			return changes[i].Path < changes[j].Path
		}
		return changes[i].Kind < changes[j].Kind
	})
	return changes
}

// dropChildrenOfRestructuredBlocks removes the nested removals that come with a
// block-to-attribute change, so one restructure reads as one change.
func dropChildrenOfRestructuredBlocks(changes []SchemaChange) []SchemaChange {
	parents := map[string]bool{}
	for _, c := range changes {
		if c.Kind == "block_to_attribute" {
			parents[c.Resource+"."+c.Path+"."] = true
		}
	}
	if len(parents) == 0 {
		return changes
	}
	kept := changes[:0]
	for _, c := range changes {
		key := c.Resource + "." + c.Path
		skip := false
		if c.Kind == "removed" || c.Kind == "added" {
			for parent := range parents {
				if strings.HasPrefix(key, parent) {
					skip = true
					break
				}
			}
		}
		if !skip {
			kept = append(kept, c)
		}
	}
	return kept
}

// WriteSchemaDiff prints one line per change, marking breaking ones.
func WriteSchemaDiff(w io.Writer, changes []SchemaChange) error {
	// A same-type removal plus addition at the same level is probably a rename.
	addedByType := map[string]string{}
	for _, c := range changes {
		if c.Kind == "added" {
			addedByType[c.After.Type] = c.Resource + "." + c.Path
		}
	}
	for _, c := range changes {
		prefix := ""
		if c.Breaking() {
			prefix = "BREAKING "
		}
		hint := ""
		if c.Kind == "removed" {
			if _, ok := addedByType[c.Before.Type]; ok && c.Before.Type != "" {
				hint = "  # possible rename"
			}
		}
		if _, err := fmt.Fprintf(w, "%s%s %s.%s (%s -> %s)%s\n",
			prefix, c.Kind, c.Resource, c.Path, c.Before.String(), c.After.String(), hint); err != nil {
			return err
		}
	}
	return nil
}
