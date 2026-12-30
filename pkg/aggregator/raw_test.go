/*
Copyright 2026 The Kubernetes Authors.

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

package aggregator

import (
	"bytes"
	"fmt"
	"maps"
	"math/rand"
	"strings"
	"testing"

	"k8s.io/kube-openapi/pkg/validation/spec"
)

func marshalOrDie(t testing.TB, s interface{ MarshalJSON() ([]byte, error) }) []byte {
	t.Helper()
	data, err := s.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func parseOrDie(t testing.TB, data []byte) *spec.Swagger {
	t.Helper()
	s := &spec.Swagger{}
	if err := s.UnmarshalJSON(data); err != nil {
		t.Fatalf("%v in %s", err, data)
	}
	return s
}

func parseRawOrDie(t testing.TB, data []byte) *RawSpec {
	t.Helper()
	s, err := ParseRawSpec(data)
	if err != nil {
		t.Fatalf("%v in %s", err, data)
	}
	return s
}

// expectSameMerge merges documents with and without parsing them, and expects
// the same bytes.
func expectSameMerge(t *testing.T, docs [][]byte) []byte {
	t.Helper()
	parsed, raw := parseOrDie(t, docs[0]), parseRawOrDie(t, docs[0])
	sources := []*RawSpec{}
	for _, doc := range docs[1:] {
		source := parseRawOrDie(t, doc)
		sources = append(sources, source)
		if err := MergeSpecsIgnorePathConflictRenamingDefinitionsAndParameters(parsed, parseOrDie(t, doc)); err != nil {
			t.Fatal(err)
		}
		if err := MergeRawSpecsIgnorePathConflictRenamingDefinitionsAndParameters(raw, source); err != nil {
			t.Fatal(err)
		}
	}
	for i, source := range sources {
		if !bytes.Equal(marshalOrDie(t, source), docs[i+1]) {
			t.Fatalf("a merge mutated document %d", i+1)
		}
	}
	expected, got := marshalOrDie(t, parsed), marshalOrDie(t, raw)
	if !bytes.Equal(expected, got) {
		for i := range min(len(expected), len(got)) {
			if expected[i] != got[i] {
				from := max(0, i-200)
				t.Fatalf("documents differ at byte %d:\nparsed ...%s\nraw    ...%s", i, expected[from:min(len(expected), i+200)], got[from:min(len(got), i+200)])
			}
		}
		t.Fatalf("lengths differ: %d and %d", len(expected), len(got))
	}
	return got
}

func TestRawSpecRoundTrip(t *testing.T) {
	for _, doc := range []string{
		`{"paths":null}`,
		`{"swagger":"2.0","paths":{}}`,
		`{"swagger":"2.0","paths":null,"definitions":{"A":{"type":"string"}}}`,
		`{"id":"i","swagger":"2.0","info":{"title":"\"paths\":null","version":"v1","x-paths":{"paths":null}},"host":"h","basePath":"/","paths":{"/a":{},"/b\"\u0001é<&> ":{}},"definitions":{"A":{"description":"\"$ref\":\"#/definitions/B\""},"B":{}},"parameters":{"p":{"name":"p","in":"query"}},"responses":{"r":{"description":"d"}},"security":[{"k":[]}],"tags":[{"name":"t"}],"x-extension":{"paths":null}}`,
	} {
		expected := marshalOrDie(t, parseOrDie(t, []byte(doc)))
		if got := marshalOrDie(t, parseRawOrDie(t, []byte(doc))); !bytes.Equal(got, expected) {
			t.Errorf("expected %s\ngot      %s", expected, got)
		}
	}
	for _, doc := range []string{``, `[]`, `{`, `{"paths":[]}`, `{"paths":{}} {}`, `{"definitions":{"A":}}`} {
		if _, err := ParseRawSpec([]byte(doc)); err == nil {
			t.Errorf("expected an error for %q", doc)
		}
	}
}

func TestMergeRawSpecsWithKubeSpec(t *testing.T) {
	specs, _ := loadTestData()
	docs := [][]byte{}
	for _, s := range specs {
		docs = append(docs, marshalOrDie(t, s))
	}
	expectSameMerge(t, docs)
}

// randomDocument has few names and few variants of each member, so that
// documents often have the same member, or a different one with its name.
func randomDocument(r *rand.Rand) []byte {
	names := []string{"A", "B", "C", "D"}
	ref := func() string { return fmt.Sprintf(`{"$ref":"#/definitions/%s"}`, names[r.Intn(len(names))]) }
	s := &bytes.Buffer{}
	object := func(name string, n int, member func(i int)) {
		fmt.Fprintf(s, `%q:{`, name)
		first := true
		for i := range n {
			if r.Intn(3) == 0 {
				continue
			}
			if !first {
				s.WriteString(",")
			}
			first = false
			member(i)
		}
		s.WriteString("}")
	}
	fmt.Fprintf(s, `{"swagger":"2.0","host":"h%d",`, r.Intn(5))
	object("paths", 6, func(i int) {
		fmt.Fprintf(s, `"/p%d":{"get":{"parameters":[{"$ref":"#/parameters/q%d"}],"responses":{"200":{"description":"d","schema":%s}}}}`, i, r.Intn(3), ref())
	})
	s.WriteString(",")
	object("definitions", len(names), func(i int) {
		fmt.Fprintf(s, `%q:{"description":"\"$ref\":\"#/definitions/A\" %d","properties":{"f":%s}`, names[i], r.Intn(2), ref())
		if r.Intn(2) == 0 {
			fmt.Fprintf(s, `,"x-kubernetes-group-version-kind":[{"group":"g","kind":"K%d","version":"v1"}]`, r.Intn(3))
		}
		s.WriteString("}")
	})
	s.WriteString(",")
	object("parameters", 3, func(i int) {
		fmt.Fprintf(s, `"q%d":{"in":"body","name":"n%d","schema":%s}`, i, r.Intn(2), ref())
	})
	s.WriteString("}")
	return s.Bytes()
}

func TestMergeRawSpecsRandom(t *testing.T) {
	renamed, gvks, omitted := 0, 0, 0
	for seed := range int64(1000) {
		r := rand.New(rand.NewSource(seed))
		docs := [][]byte{}
		for range 2 + r.Intn(3) {
			docs = append(docs, marshalOrDie(t, parseOrDie(t, randomDocument(r))))
		}
		merged := expectSameMerge(t, docs)
		if fromEmpty := expectSameMerge(t, append([][]byte{[]byte(`{"paths":null}`)}, docs...)); len(fromEmpty) == 0 {
			t.Fatal("expected a document")
		}
		if bytes.Contains(merged, []byte("_v2")) {
			renamed++
		}
		if bytes.Contains(merged, []byte(`"version":"v1"},{"group"`)) {
			gvks++
		}

		base, source := parseRawOrDie(t, docs[0]), parseRawOrDie(t, docs[1])
		reduced := source.WithoutMembersOf(base)
		omitted += len(source.Definitions) + len(source.Parameters) - len(reduced.Definitions) - len(reduced.Parameters)
		expected := expectSameMerge(t, docs[:2])
		if err := MergeRawSpecsIgnorePathConflictRenamingDefinitionsAndParameters(base, reduced); err != nil {
			t.Fatal(err)
		}
		if got := marshalOrDie(t, base); !bytes.Equal(got, expected) {
			t.Fatalf("a merge without shared members gives another document:\nexpected %s\ngot      %s", expected, got)
		}
	}
	if renamed < 20 || gvks < 20 || omitted < 20 {
		t.Errorf("the documents do not cover enough: %d with a rename, %d with merged kinds, %d shared members left out", renamed, gvks, omitted)
	}
}

func TestMergeRawSpecsPathIsPrefixOfConflict(t *testing.T) {
	dest := parseRawOrDie(t, []byte(`{"paths":{"/a/b":{"get":{"operationId":"dest"}}}}`))
	source := parseRawOrDie(t, []byte(`{"paths":{"/a/":{},"/a/b":{"get":{"operationId":"source"}}}}`))
	if err := MergeRawSpecsIgnorePathConflictRenamingDefinitionsAndParameters(dest, source); err != nil {
		t.Fatal(err)
	}
	const expected = `{"paths":{"/a/":{},"/a/b":{"get":{"operationId":"dest"}}}}`
	if got := marshalOrDie(t, dest); string(got) != expected {
		t.Errorf("expected %s, got %s", expected, got)
	}
}

func TestParseRawSpecDoesNotShareMaps(t *testing.T) {
	doc := []byte(`{"paths":{"/a":{}},"definitions":{"A":{}}}`)
	a := parseRawOrDie(t, doc)
	b := &RawSpec{Paths: maps.Clone(a.Paths)}
	if err := MergeRawSpecsIgnorePathConflictRenamingDefinitionsAndParameters(b, parseRawOrDie(t, []byte(`{"paths":{"/b":{}},"definitions":{"B":{}}}`))); err != nil {
		t.Fatal(err)
	}
	if got := marshalOrDie(t, a); !bytes.Equal(got, doc) {
		t.Errorf("expected %s, got %s", doc, got)
	}
}

// Both benchmarks go from serialized documents to a serialized document.
func BenchmarkMergeSerialized(b *testing.B) {
	specs, _ := loadTestData()
	docs := [][]byte{}
	for _, s := range specs {
		docs = append(docs, marshalOrDie(b, s))
	}
	b.Run("parsed", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			dest := parseOrDie(b, docs[0])
			for _, doc := range docs[1:] {
				if err := MergeSpecsIgnorePathConflictRenamingDefinitionsAndParameters(dest, parseOrDie(b, doc)); err != nil {
					b.Fatal(err)
				}
			}
			marshalOrDie(b, dest)
		}
	})
	b.Run("raw", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			dest := parseRawOrDie(b, docs[0])
			for _, doc := range docs[1:] {
				if err := MergeRawSpecsIgnorePathConflictRenamingDefinitionsAndParameters(dest, parseRawOrDie(b, doc)); err != nil {
					b.Fatal(err)
				}
			}
			marshalOrDie(b, dest)
		}
	})
}

func TestMergeRawSpecsRenamesEscapedRef(t *testing.T) {
	const dest = `{"swagger":"2.0","paths":{"/a":{}},"definitions":{"A":{"type":"string"}}}`
	for _, key := range []string{`"$ref":`, `"$ref" :`, `"\u0024ref":`, `"$\u0072ef":`, `"$r\u0065\u0066":`} {
		source := `{"swagger":"2.0","paths":{"/b":{"get":{"description":"\u003c","responses":{"200":{"description":"OK","schema":{` + key + `"#/definitions/A"}}}}}},"definitions":{"A":{"type":"integer"}}}`
		d, err := ParseRawSpec([]byte(dest))
		if err != nil {
			t.Fatal(err)
		}
		s, err := ParseRawSpec([]byte(source))
		if err != nil {
			t.Fatal(err)
		}
		if err := MergeRawSpecsIgnorePathConflictRenamingDefinitionsAndParameters(d, s); err != nil {
			t.Fatal(err)
		}
		if got := string(d.Paths["/b"]); !strings.Contains(got, `"$ref":"#/definitions/A_v2"`) {
			t.Errorf("%s: the reference is not renamed: %s", key, got)
		}
	}
}

func TestMergeRawSpecsKeepsDefinitionAtError(t *testing.T) {
	const valid = `{"type":"string","x-kubernetes-group-version-kind":[{"group":"g","kind":"A","version":"v1"}]}`
	d, err := ParseRawSpec([]byte(`{"swagger":"2.0","paths":{"/a":{}},"definitions":{"A":` + valid + `}}`))
	if err != nil {
		t.Fatal(err)
	}
	s, err := ParseRawSpec([]byte(`{"swagger":"2.0","paths":{"/b":{}},"definitions":{"A":{"type":"string","x-kubernetes-group-version-kind":"invalid"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := MergeRawSpecsIgnorePathConflictRenamingDefinitionsAndParameters(d, s); err == nil {
		t.Fatal("expected an error")
	}
	if got := string(d.Definitions["A"]); got != valid {
		t.Errorf("the definition is %q after the error", got)
	}
}

func mergeRaw(t testing.TB, dest, source string) (*RawSpec, error) {
	t.Helper()
	d := parseRawOrDie(t, []byte(dest))
	return d, MergeRawSpecsIgnorePathConflictRenamingDefinitionsAndParameters(d, parseRawOrDie(t, []byte(source)))
}

// [] is not a schema, so parsing it fails.
func TestMergeRawSpecsParsesOnlyDifferentMembers(t *testing.T) {
	d, err := mergeRaw(t,
		`{"paths":{"/a":{}},"definitions":{"A":[],"B":{}},"parameters":{"P":[]}}`,
		`{"paths":{"/b":{}},"definitions":{"A":[],"B":{},"C":[]},"parameters":{"P":[]}}`)
	if err != nil {
		t.Fatal(err)
	}
	const expected = `{"paths":{"/a":{},"/b":{}},"definitions":{"A":[],"B":{},"C":[]},"parameters":{"P":[]}}`
	if got := marshalOrDie(t, d); string(got) != expected {
		t.Errorf("expected %s, got %s", expected, got)
	}

	for _, members := range []string{`"definitions":{"A":%s}`, `"parameters":{"A":%s}`} {
		for _, values := range [][2]string{{`[]`, `{}`}, {`{}`, `[]`}} {
			if _, err := mergeRaw(t,
				fmt.Sprintf(`{"paths":{"/a":{}},`+members+`}`, values[0]),
				fmt.Sprintf(`{"paths":{"/b":{}},`+members+`}`, values[1])); err == nil {
				t.Errorf("%s: expected an error for %v", members, values)
			}
		}
	}
}

func TestMergeRawSpecsWithoutPaths(t *testing.T) {
	const dest = `{"paths":null,"definitions":{"A":{}}}`
	d, err := mergeRaw(t, dest, `{"definitions":{"B":{}}}`)
	if err != nil {
		t.Fatal(err)
	}
	if got := marshalOrDie(t, d); string(got) != dest {
		t.Errorf("expected %s, got %s", dest, got)
	}
}

func TestParseRawSpecDropsExtensionsOfPaths(t *testing.T) {
	s := parseRawOrDie(t, []byte(`{"paths":{"/a":{},"x-extension":1}}`))
	if got := marshalOrDie(t, s); string(got) != `{"paths":{"/a":{}}}` {
		t.Errorf("unexpected document %s", got)
	}
}

// chain returns a document with definitions that each reference the next one.
func chain(n int, last string) []byte {
	s := &bytes.Buffer{}
	s.WriteString(`{"paths":{"/a":{}},"definitions":{`)
	for i := range n {
		fmt.Fprintf(s, `"D%06d":{"$ref":"#/definitions/D%06d"},`, i, i+1)
	}
	fmt.Fprintf(s, `"D%06d":{"type":%q}}}`, n, last)
	return s.Bytes()
}

func TestWithoutMembersOfFollowsChains(t *testing.T) {
	const n = 50
	source := parseRawOrDie(t, chain(n, "string"))
	if got := len(source.WithoutMembersOf(parseRawOrDie(t, chain(n, "integer"))).Definitions); got != n+1 {
		t.Errorf("expected all %d definitions, got %d", n+1, got)
	}
	if got := len(source.WithoutMembersOf(source).Definitions); got != 0 {
		t.Errorf("expected no definitions, got %d", got)
	}
}

func BenchmarkWithoutMembersOf(b *testing.B) {
	for _, n := range []int{1000, 4000} {
		source, base := parseRawOrDie(b, chain(n, "string")), parseRawOrDie(b, chain(n, "integer"))
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			for b.Loop() {
				source.WithoutMembersOf(base)
			}
		})
	}
}

// The destination has many members that the new name of A must not collide with.
func BenchmarkMergeRawSpecsManyRenames(b *testing.B) {
	for _, n := range []int{100, 400} {
		dest := &bytes.Buffer{}
		dest.WriteString(`{"paths":{"/a":{}},"definitions":{"A":{}`)
		for i := range n {
			fmt.Fprintf(dest, `,"A_v%d":{"title":"%d"}`, i+2, i)
		}
		dest.WriteString(`}}`)
		source := &bytes.Buffer{}
		source.WriteString(`{"paths":{"/b":{}},"definitions":{"A":{"properties":{"p":{}`)
		for i := range 2000 {
			fmt.Fprintf(source, `,"p%d":{"type":"string"}`, i)
		}
		source.WriteString(`}}}}`)
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			for b.Loop() {
				if _, err := mergeRaw(b, dest.String(), source.String()); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
