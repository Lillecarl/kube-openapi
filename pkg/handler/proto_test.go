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

package handler

import (
	"bytes"
	"fmt"
	"maps"
	"math/rand"
	"os"
	"slices"
	"strings"
	"testing"

	"k8s.io/kube-openapi/pkg/compressed"
)

func readTestDocument(tb testing.TB) []byte {
	tb.Helper()
	json, err := os.ReadFile("../../test/integration/testdata/aggregator/openapi.json")
	if err != nil {
		tb.Fatal(err)
	}
	return json
}

func checkConvert(t *testing.T, converter *protoConverter, json []byte) {
	t.Helper()
	want, err := ToProtoBinary(json)
	if err != nil {
		t.Fatal(err)
	}
	// Without the fallback of convert.
	got, _, err := converter.assemble(json)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("%d bytes differ from the %d bytes of ToProtoBinary", len(got), len(want))
	}
	document, err := converter.convert(compressed.New(json))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := document.Bytes(); err != nil || !bytes.Equal(got, want) {
		t.Errorf("the document differs from ToProtoBinary, error %v", err)
	}
}

func TestProtoConverterEqualsToProtoBinary(t *testing.T) {
	document := readTestDocument(t)
	path := `"/new/{name}":{"get":{"responses":{"200":{"description":"OK","schema":{"$ref":"#/definitions/new"}}}}}`
	definition := `"new":{"type":"object","x-kubernetes-group-version-kind":[{"group":"a","kind":"b","version":"c"}],"properties":{"a\u00e9\"":{"type":"string"}}}`
	insert := func(json []byte, member, value string) []byte {
		start := fmt.Sprintf("%q:{", member)
		if !bytes.Contains(json, []byte(start)) {
			t.Fatalf("no %s", start)
		}
		return bytes.Replace(json, []byte(start), []byte(start+value+","), 1)
	}

	converter := &protoConverter{}
	added := insert(insert(document, "paths", path), "definitions", definition)
	for _, step := range []struct {
		name string
		json []byte
	}{
		{"first", document},
		{"same", document},
		{"added", added},
		{"changed", bytes.Replace(added, []byte(`"description":"OK"`), []byte(`"description":"Fine"`), 1)},
		{"extension of paths", insert(document, "paths", `"x-a":{"b":[1]}`)},
		{"removed", document},
		{"minimal", []byte(`{"swagger":"2.0","info":{"title":"t","version":"v"},"paths":{}}`)},
		{"escaped names", []byte(`{"swagger":"2.0","info":{"title":"t","version":"v"},"\u0070aths":{"/a":{},"\u002fb":{},"\u0078-a":1},"\u0064efinitions":{"a":{"type":"string"}}}`)},
		{"the same path and definition", []byte(`{"swagger":"2.0","info":{"title":"t","version":"v"},"paths":{"/a":{}},"definitions":{"/a":{}}}`)},
		{"the same path and definition again", []byte(`{"swagger":"2.0","info":{"title":"t","version":"w"},"paths":{"/a":{}},"definitions":{"/a":{}}}`)},
		{"empty definitions", []byte(`{"definitions":{},"paths":{},"info":{"title":"t","version":"v"},"swagger":"2.0"}`)},
		{"other members", []byte(`{"swagger":"2.0","info":{"title":"t","version":"v"},"host":"h","basePath":"/b","schemes":["https"],"consumes":["a"],"produces":["b"],` +
			`"paths":{` + path + `},"definitions":{` + definition + `},"parameters":{"p":{"name":"p","in":"query","type":"string"}},` +
			`"responses":{"r":{"description":"d"}},"securityDefinitions":{"s":{"type":"apiKey","in":"header","name":"n"}},"security":[{"s":[]}],` +
			`"tags":[{"name":"t"}],"externalDocs":{"url":"u"},"x-e":1}`)},
	} {
		t.Run(step.name, func(t *testing.T) { checkConvert(t, converter, step.json) })
	}
}

// A series of random changes, also with documents that are not valid between them.
func TestProtoConverterRandomChanges(t *testing.T) {
	join := func(r *rand.Rand, members map[string]string, start string) string {
		names := slices.Sorted(maps.Keys(members))
		r.Shuffle(len(names), func(i, j int) { names[i], names[j] = names[j], names[i] })
		out := make([]string, len(names))
		for i, name := range names {
			out[i] = fmt.Sprintf("%q:%s", start+name, members[name])
		}
		return strings.Join(out, ",")
	}
	for seed := range int64(20) {
		r := rand.New(rand.NewSource(seed))
		converter := &protoConverter{}
		paths, definitions := map[string]string{}, map[string]string{}
		for step := range 50 {
			for range 1 + r.Intn(3) {
				name := fmt.Sprint("m", r.Intn(8))
				// Few values, so that members with other names have equal content.
				value := fmt.Sprint(r.Intn(3))
				switch r.Intn(6) {
				case 0:
					delete(paths, name)
				case 1:
					delete(definitions, name)
				case 2, 3:
					paths[name] = `{"get":{"responses":{"200":{"description":"` + value + `"}}}}`
				default:
					definitions[name] = `{"type":"object","description":"` + value + `"}`
				}
			}
			json := fmt.Sprintf(`{"swagger":"2.0","info":{"title":"t","version":"%d"},"paths":{%s},"definitions":{%s}}`,
				step, join(r, paths, "/"), join(r, definitions, ""))
			if r.Intn(5) == 0 {
				broken := strings.Replace(json, `"swagger"`, `"unknown"`, 1)
				if _, err := converter.convert(compressed.New([]byte(broken))); err == nil {
					t.Fatal("expected an error")
				}
			}
			checkConvert(t, converter, []byte(json))
			if t.Failed() {
				t.Fatalf("seed %d, step %d: %s", seed, step, json)
			}
		}
	}
}

// Only new members may be parsed: that is the reason for the converter.
func TestProtoConverterReusesMembers(t *testing.T) {
	document := readTestDocument(t)
	converter := &protoConverter{}
	if _, err := converter.convert(compressed.New(document)); err != nil {
		t.Fatal(err)
	}
	parts, err := splitDocument(document)
	if err != nil {
		t.Fatal(err)
	}
	last, err := converter.last.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	broken := append(parts.definitions, []byte(`"broken":{"type":1,"unknown":2}`))
	if _, err := converter.membersToProto(last, definitionsSchema, broken); err == nil || strings.Contains(err.Error(), "io.k8s") {
		t.Errorf("expected an error for the new member, got %v", err)
	}
	converted, err := converter.membersToProto(last, definitionsSchema, parts.definitions)
	if err != nil {
		t.Fatal(err)
	}
	for i, member := range converted {
		place := converter.members[member.hash]
		if len(member.proto) != place.end-place.start || &member.proto[0] != &last[place.start] {
			t.Errorf("the bytes of definition %d do not come from the last document", i)
		}
	}
}

func TestProtoConverterErrors(t *testing.T) {
	converter := &protoConverter{}
	for _, json := range []string{
		`[]`, `{}`, `{"swagger":"2.0","info":{"title":"t","version":"v"},"paths":null}`,
		`{"swagger":"2.0","info":{"title":"t","version":"v"},"paths":{"/a":{"unknown":1}}}`,
		`{"swagger":"2.0","info":{"title":"t","version":"v"},"paths":{},"definitions":{"a":{"type":{}}}}`,
		`{"swagger":"2.0","info":{"title":"t","version":"v"},"paths":{}}:`,
		`{"swagger":"2.0","info":{"title":"t","version":"v"},"paths":{}}` + "\x00",
	} {
		_, want := ToProtoBinary([]byte(json))
		_, got := converter.convert(compressed.New([]byte(json)))
		if fmt.Sprint(want) != fmt.Sprint(got) {
			t.Errorf("%s: expected error %v, got %v", json, want, got)
		}
		// The same error value, so it did not try again.
		if _, again := converter.convert(compressed.New([]byte(json))); again != got {
			t.Errorf("%s: expected the same error again, got %v", json, again)
		}
	}
}

func BenchmarkProtoConverter(b *testing.B) {
	document := readTestDocument(b)
	b.Run("whole document", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, err := ToProtoBinary(document); err != nil {
				b.Fatal(err)
			}
		}
	})
	input := compressed.New(document)
	b.Run("first", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, err := (&protoConverter{}).convert(input); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("one change", func(b *testing.B) {
		b.ReportAllocs()
		converter := &protoConverter{}
		for i := 0; b.Loop(); i++ {
			b.StopTimer()
			member := fmt.Sprintf(`"definitions":{"new":{"description":"%d"},`, i)
			input := compressed.New(bytes.Replace(document, []byte(`"definitions":{`), []byte(member), 1))
			b.StartTimer()
			if _, err := converter.convert(input); err != nil {
				b.Fatal(err)
			}
		}
	})
}
