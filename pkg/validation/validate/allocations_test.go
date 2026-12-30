package validate

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"k8s.io/kube-openapi/pkg/validation/spec"
	"k8s.io/kube-openapi/pkg/validation/strfmt"
)

func nested(depth int) (*spec.Schema, interface{}) {
	if depth == 0 {
		return spec.StringProperty(), "value"
	}
	schema := &spec.Schema{SchemaProps: spec.SchemaProps{Type: []string{"object"}, Properties: map[string]spec.Schema{}}}
	data := map[string]interface{}{}
	for i := 0; i < 4; i++ {
		name := fmt.Sprintf("f%d", i)
		s, d := nested(depth - 1)
		schema.Properties[name], data[name] = *s, d
	}
	return schema, data
}

func BenchmarkValidate(b *testing.B) {
	schema, data := nested(4)
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if r := NewSchemaValidator(schema, nil, "", strfmt.Default).Validate(data); r.HasErrors() {
			b.Fatal(r.Errors)
		}
	}
}

func TestSchemaValidator_Allocations(t *testing.T) {
	defer func(debug bool) { Debug = debug }(Debug)
	Debug = false // the arguments of the log are allocations
	allocations := func(schema *spec.Schema, data interface{}) float64 {
		return testing.AllocsPerRun(100, func() {
			NewSchemaValidator(schema, nil, "", strfmt.Default).Validate(data)
		})
	}

	assert.LessOrEqual(t, allocations(spec.StringProperty(), "value"), 4.0, "one string")

	object := func(properties int) *spec.Schema {
		schema := &spec.Schema{SchemaProps: spec.SchemaProps{Type: []string{"object"}, Properties: map[string]spec.Schema{}}}
		for i := 0; i < properties; i++ {
			schema.Properties[fmt.Sprintf("f%d", i)] = *spec.StringProperty()
		}
		return schema
	}
	empty := map[string]interface{}{}
	assert.Equal(t, allocations(object(0), empty), allocations(object(100), empty), "absent properties cost nothing")
}

func TestSchemaValidator_SetPath(t *testing.T) {
	number := spec.Schema{SchemaProps: spec.SchemaProps{Type: []string{"number"}}}
	values := []interface{}{"text", json.Number("text")}
	for name, schema := range map[string]*spec.Schema{
		"itself": &number,
		"allOf":  {SchemaProps: spec.SchemaProps{AllOf: []spec.Schema{number}}},
		"anyOf":  {SchemaProps: spec.SchemaProps{AnyOf: []spec.Schema{number}}},
		"oneOf":  {SchemaProps: spec.SchemaProps{OneOf: []spec.Schema{number}}},
	} {
		t.Run(name, func(t *testing.T) {
			validator := NewSchemaValidator(schema, nil, "first", strfmt.Default)
			validator.SetPath("second")
			for _, value := range values {
				result := validator.Validate(value)
				assert.True(t, result.HasErrors())
				for _, err := range result.Errors {
					assert.Contains(t, err.Error(), "second")
				}
			}
		})
	}
}
