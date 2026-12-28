/*
Copyright The Kubernetes Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package internal

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"reflect"
	"strings"
	"testing"

	yaml "go.yaml.in/yaml/v3"
)

// parseYAML returns the node of yaml.Unmarshal without positions and styles.
func parseYAML(document []byte) (*yaml.Node, error) {
	parsed := yaml.Node{}
	if err := yaml.Unmarshal(document, &parsed); err != nil {
		return nil, err
	}
	var clean func(node *yaml.Node)
	clean = func(node *yaml.Node) {
		node.Line, node.Column, node.Style = 0, 0, 0
		for _, child := range node.Content {
			clean(child)
		}
	}
	clean(parsed.Content[0])
	return parsed.Content[0], nil
}

func checkNode(t *testing.T, document []byte) {
	t.Helper()
	want, err := parseYAML(document)
	if err != nil {
		t.Fatalf("%.200s: %v", document, err)
	}
	got, err := JSONToYAMLNode(document)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("%.200s: the node differs, error %v", document, err)
	}
}

func TestJSONToYAMLNode(t *testing.T) {
	for _, document := range []string{
		`null`, `true`, `false`, `""`, `[]`, `{}`, ` { "a" : [ 1 , null ] } `, "\n[1]\r\n",
		`0`, `-0`, `1`, `-1`, `1.0`, `1.50`, `0.1`, `1e3`, `1E+3`, `1e-3`, `-0.0`, `1e400`,
		`2147483648`, `9007199254740993`, `9223372036854775807`, `9223372036854775808`, `18446744073709551616`, `-9223372036854775809`,
		`"true"`, `"null"`, `"~"`, `"1"`, `"1e3"`, `"0x10"`, `"2020-01-01"`, `"yes"`, `"<<"`, `"a: b"`, `"# a"`, `"- a"`, `"&a"`, `"*a"`, `"!!int"`,
		`"\n\t\"\\"`, `"\u00e9\u2028"`, "\"\u00e9 \U0001f600\"", `"  "`,
		`{"a":1,"a":2}`, `{"":{"":[]}}`, `{"<<":{"a":1}}`, `[[[],{}],[{"a":{}}]]`,
	} {
		checkNode(t, []byte(document))
	}
	for _, file := range []string{"aggregator/openapi.json", "golden.v3.json"} {
		document, err := os.ReadFile("../../test/integration/testdata/" + file)
		if err != nil {
			t.Fatal(err)
		}
		checkNode(t, document)
	}
}

func TestJSONToYAMLNodeKeepsLineBreaks(t *testing.T) {
	for _, want := range []string{"a\u0085b", "a \u2028 b", "\u2029"} {
		if node, err := JSONToYAMLNode([]byte(`"` + want + `"`)); err != nil || node.Value != want {
			t.Errorf("expected %q, got %v, error %v", want, node, err)
		}
	}
}

func TestJSONToYAMLNodeRandom(t *testing.T) {
	var value func(r *rand.Rand, depth int) interface{}
	text := func(r *rand.Rand) string {
		const parts = "a1-:#~.<>&*!|%@'{}[], \"\\\n\t\u00e9"
		s, runes := strings.Builder{}, []rune(parts)
		for range r.Intn(6) {
			s.WriteRune(runes[r.Intn(len(runes))])
		}
		return s.String()
	}
	value = func(r *rand.Rand, depth int) interface{} {
		kind := r.Intn(8)
		if depth == 0 {
			kind = r.Intn(6)
		}
		switch kind {
		case 0:
			return nil
		case 1:
			return r.Intn(2) == 0
		case 2:
			return r.Int63() >> r.Intn(63) * int64(1-2*r.Intn(2))
		case 3:
			return r.NormFloat64()
		case 4, 5:
			return text(r)
		case 6:
			list := make([]interface{}, r.Intn(4))
			for i := range list {
				list[i] = value(r, depth-1)
			}
			return list
		default:
			object := map[string]interface{}{}
			for range r.Intn(4) {
				object[text(r)] = value(r, depth-1)
			}
			return object
		}
	}
	for seed := range int64(2000) {
		document, err := json.Marshal(value(rand.New(rand.NewSource(seed)), 4))
		if err != nil {
			t.Fatal(err)
		}
		checkNode(t, document)
		if t.Failed() {
			t.Fatalf("seed %d", seed)
		}
	}
}

func TestJSONToYAMLNodeErrors(t *testing.T) {
	for _, document := range []string{``, ` `, `{`, `[1`, `[1,]`, `{"a"}`, `{"a":}`, `[}`, `{"a":1]`, `1 2`, `{}:`, "{}\x00", `a: 1`, "\"\xff\""} {
		if node, err := JSONToYAMLNode([]byte(document)); err == nil {
			t.Errorf("%q: no error, but %v", document, fmt.Sprint(node))
		}
	}
}
