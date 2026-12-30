package validate

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"k8s.io/kube-openapi/pkg/validation/spec"
	"k8s.io/kube-openapi/pkg/validation/strfmt"
)

// The match count decides which alternative of anyOf and oneOf gives the errors,
// so it must not depend on which validators are built for a value.
func TestSchemaValidator_MatchCount(t *testing.T) {
	str := func(p spec.SchemaProps) *spec.Schema {
		p.Type = []string{"string"}
		return &spec.Schema{SchemaProps: p}
	}
	typed := func(name string) *spec.Schema {
		return &spec.Schema{SchemaProps: spec.SchemaProps{Type: []string{name}}}
	}
	three := int64(3)
	enum := []interface{}{"b"}

	for _, test := range []struct {
		name       string
		schema     *spec.Schema
		value      interface{}
		matchCount int
		errors     []string
	}{
		{name: "no type", schema: &spec.Schema{}, value: "a", matchCount: 5},
		{name: "format without type", schema: &spec.Schema{SchemaProps: spec.SchemaProps{Format: "date"}}, value: true, matchCount: 5, errors: []string{`path in body must be of type date: ""`}},
		{name: "string", schema: typed("string"), value: "a", matchCount: 7},
		{name: "integer", schema: typed("integer"), value: int64(1), matchCount: 8},
		{name: "unsigned integer", schema: typed("integer"), value: uint64(1), matchCount: 8},
		{name: "number", schema: typed("number"), value: 1.5, matchCount: 8},
		{name: "boolean", schema: typed("boolean"), value: true, matchCount: 6},
		{name: "array", schema: typed("array"), value: []interface{}{"a"}, matchCount: 8},
		{name: "object", schema: typed("object"), value: map[string]interface{}{"a": "b"}, matchCount: 7},
		{name: "null", schema: typed("string"), value: nil, errors: []string{`path in body must be of type string: "null"`}},
		{name: "wrong type", schema: typed("integer"), value: "a", matchCount: 6, errors: []string{`path in body must be of type integer: "string"`}},
		{name: "enum", schema: str(spec.SchemaProps{Enum: enum}), value: "b", matchCount: 7},
		{name: "wrong enum and length", schema: str(spec.SchemaProps{Enum: enum, MinLength: &three}), value: "a", matchCount: 7, errors: []string{"path in body should be at least 3 chars long", "path in body should be one of [b]"}},
		{name: "format", schema: str(spec.SchemaProps{Format: "date"}), value: "2026-01-01", matchCount: 8},
		{name: "wrong format and pattern", schema: str(spec.SchemaProps{Format: "date", Pattern: "^b"}), value: "a", matchCount: 8, errors: []string{"path in body should match '^b'", `path in body must be of type date: "a"`}},
		{name: "anyOf", schema: str(spec.SchemaProps{AnyOf: []spec.Schema{*typed("string")}}), value: "a", matchCount: 14},
		{name: "not", schema: str(spec.SchemaProps{Not: typed("integer")}), value: "a", matchCount: 7},
	} {
		t.Run(test.name, func(t *testing.T) {
			result := NewSchemaValidator(test.schema, nil, "path", strfmt.Default).Validate(test.value)
			var errors []string
			for _, err := range result.Errors {
				errors = append(errors, err.Error())
			}
			assert.Equal(t, test.matchCount, result.MatchCount)
			assert.Equal(t, test.errors, errors)
		})
	}
}
