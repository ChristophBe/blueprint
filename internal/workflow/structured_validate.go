package workflow

import (
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"slices"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// Schema is a small JSON-schema subset for validating a step's structured
// output (output_schema).
type Schema struct {
	Type       string            `yaml:"type" json:"type,omitempty"` // object, array, string, number, integer, boolean
	Required   []string          `yaml:"required" json:"required,omitempty"`
	Properties map[string]Schema `yaml:"properties" json:"properties,omitempty"`
	Items      *Schema           `yaml:"items" json:"items,omitempty"`
	Enum       []any             `yaml:"enum" json:"enum,omitempty"`
}

// UnmarshalYAML rejects unknown keys, so a typo such as "require" or an
// unsupported keyword such as "minItems" is an error instead of validating
// nothing.
func (s *Schema) UnmarshalYAML(n *yaml.Node) error {
	type plain Schema
	if n.Kind == yaml.MappingNode {
		for i := 0; i+1 < len(n.Content); i += 2 {
			k := n.Content[i].Value
			if !slices.Contains(schemaKeys, k) {
				return fmt.Errorf("line %d: unknown schema key %q (use %s)", n.Content[i].Line, k, strings.Join(schemaKeys, ", "))
			}
		}
	}
	return n.Decode((*plain)(s))
}

var schemaKeys = []string{"type", "required", "properties", "items", "enum"}

var schemaTypes = []string{"object", "array", "string", "number", "integer", "boolean"}

// Check reports whether the schema itself is well formed.
func (s Schema) Check() error { return s.check("") }

func (s Schema) check(path string) error {
	at := path
	if at == "" {
		at = "schema"
	}
	if s.Type != "" && !slices.Contains(schemaTypes, s.Type) {
		return fmt.Errorf("%s: unknown type %q (use %s)", at, s.Type, strings.Join(schemaTypes, ", "))
	}
	if (len(s.Required) > 0 || len(s.Properties) > 0) && s.Type != "" && s.Type != "object" {
		return fmt.Errorf("%s: required and properties only apply to type object", at)
	}
	if s.Items != nil && s.Type != "" && s.Type != "array" {
		return fmt.Errorf("%s: items only applies to type array", at)
	}
	for _, k := range s.Required {
		if _, ok := s.Properties[k]; !ok {
			return fmt.Errorf("%s: required key %q is not in properties", at, k)
		}
	}
	for i, e := range s.Enum {
		te := JSONType(e)
		if te == "object" || te == "array" || te == "unknown" {
			return fmt.Errorf("%s: enum entry %d is %s; only strings, numbers, booleans and null can match", at, i, te)
		}
		if s.Type != "" && te != s.Type && !(s.Type == "integer" && te == "number" && isInteger(e)) {
			return fmt.Errorf("%s: enum entry %d is %s, which contradicts type %s", at, i, te, s.Type)
		}
	}
	for _, k := range sortedSchemaKeys(s.Properties) {
		if err := s.Properties[k].check(joinPath(path, k)); err != nil {
			return err
		}
	}
	if s.Items != nil {
		return s.Items.check(path + "[]")
	}
	return nil
}

func sortedSchemaKeys(m map[string]Schema) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func joinPath(path, key string) string {
	if path == "" {
		return key
	}
	return path + "." + key
}

// JSONType names the JSON type of a parsed value: object, array, string,
// number, boolean or null.
func JSONType(v any) string {
	switch v.(type) {
	case nil:
		return "null"
	case map[string]any:
		return "object"
	case []any:
		return "array"
	case string:
		return "string"
	case bool:
		return "boolean"
	case json.Number, float64, float32, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
		return "number"
	}
	return "unknown"
}

// isInteger reports whether a number value has no fractional part.
func isInteger(v any) bool {
	switch n := v.(type) {
	case json.Number:
		if _, err := n.Int64(); err == nil {
			return true
		}
		s := n.String()
		if !strings.ContainsAny(s, ".eE") {
			return true // an integer beyond 64 bits
		}
		f, err := strconv.ParseFloat(s, 64)
		return err == nil && wholeFloat(f)
	case float64:
		return wholeFloat(n)
	case float32:
		return wholeFloat(float64(n))
	}
	return true
}

func wholeFloat(f float64) bool {
	return !math.IsInf(f, 0) && !math.IsNaN(f) && math.Trunc(f) == f
}

// ValidateStructured checks a parsed value against schema. Errors name the
// JSON path (items[2].id) and never quote values, which may hold secrets.
func ValidateStructured(schema Schema, v any) error { return validateAt(schema, v, "") }

func validateAt(s Schema, v any, path string) error {
	at := path
	if at == "" {
		at = "output"
	}
	got := JSONType(v)
	if s.Type != "" && got != s.Type && !(s.Type == "integer" && got == "number" && isInteger(v)) {
		if s.Type == "integer" && got == "number" {
			return fmt.Errorf("%s: expected integer, got non-integer number", at)
		}
		return fmt.Errorf("%s: expected %s, got %s", at, s.Type, got)
	}
	if len(s.Enum) > 0 {
		found := false
		for _, e := range s.Enum {
			if enumEqual(e, v) {
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("%s: not one of the allowed values", at)
		}
	}
	if (len(s.Required) > 0 || len(s.Properties) > 0) && got != "object" {
		return fmt.Errorf("%s: expected object, got %s", at, got)
	}
	if s.Items != nil && got != "array" {
		return fmt.Errorf("%s: expected array, got %s", at, got)
	}
	switch x := v.(type) {
	case map[string]any:
		for _, k := range s.Required {
			if _, ok := x[k]; !ok {
				return fmt.Errorf("%s: missing required key %q", at, k)
			}
		}
		for _, k := range sortedSchemaKeys(s.Properties) {
			if val, ok := x[k]; ok {
				if err := validateAt(s.Properties[k], val, joinPath(path, k)); err != nil {
					return err
				}
			}
		}
	case []any:
		if s.Items != nil {
			for i, e := range x {
				if err := validateAt(*s.Items, e, fmt.Sprintf("%s[%d]", path, i)); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// enumEqual compares an enum entry (decoded from YAML) with a parsed value.
func enumEqual(e, v any) bool {
	te, tv := JSONType(e), JSONType(v)
	if te != tv {
		return false
	}
	if te == "number" {
		a, aok := new(big.Rat).SetString(fmt.Sprint(e))
		b, bok := new(big.Rat).SetString(fmt.Sprint(v))
		return aok && bok && a.Cmp(b) == 0
	}
	if te == "object" || te == "array" {
		return false
	}
	return e == v
}
