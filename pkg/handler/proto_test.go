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

package handler

import (
	"bytes"
	"fmt"
	"os"
	"testing"

	openapi_v2 "github.com/google/gnostic-models/openapiv2"
	"google.golang.org/protobuf/proto"
)

func readTestDocument(tb testing.TB) []byte {
	tb.Helper()
	json, err := os.ReadFile("../../test/integration/testdata/aggregator/openapi.json")
	if err != nil {
		tb.Fatal(err)
	}
	return json
}

func TestToProtoBinaryEqualsGnostic(t *testing.T) {
	for _, json := range [][]byte{
		readTestDocument(t),
		[]byte(`{"swagger":"2.0","info":{"title":"t","version":"v"},"paths":null}`),
		[]byte(`{"swagger":"2.0","info":{"title":"t","version":"v"},"paths":{}}`),
		[]byte(`{"swagger":"2.0","info":{"title":"t","version":"v"},"\u0070aths":{"/a":{},"x-a":1},"\u0064efinitions":{"/a":{},"b":{"type":"string"}}}`),
		[]byte(`{"swagger":"2.0","info":{"title":"t","version":"v"},"host":"h","basePath":"/b","schemes":["https"],"consumes":["a"],"produces":["b"],"paths":{},` +
			`"definitions":{"a":{"type":"string","default":"yes","example":{"n":1,"f":1.50,"e":1e3,"b":true,"z":null,"s":"1","y":"yes","m":"a\nb: c","u":"\u00e9 #x","d":"2020-01-01","l":[1,"on",{},[]],"big":12345678901234567890,"neg":-0,"<<":{"a":1}},"enum":["y","",null,"~",1,1.0],"maximum":1e3,"minimum":0.1,"minLength":3}},` +
			`"parameters":{"p":{"name":"p","in":"query","type":"string"}},"responses":{"r":{"description":"d"}},` +
			`"securityDefinitions":{"s":{"type":"apiKey","in":"header","name":"n"}},"security":[{"s":[]}],"tags":[{"name":"t"}],"externalDocs":{"url":"u"},"x-e":["null",{"k":[]}]}`),
	} {
		document, err := openapi_v2.ParseDocument(json)
		if err != nil {
			t.Fatalf("%.100s: %v", json, err)
		}
		want, err := proto.Marshal(document)
		if err != nil {
			t.Fatal(err)
		}
		// parseDocument, because ToProtoBinary hides its errors.
		if document, err = parseDocument(json); err != nil {
			t.Fatalf("%.100s: %v", json, err)
		}
		if got, err := proto.Marshal(document); err != nil || !bytes.Equal(got, want) {
			t.Errorf("%.100s: %d bytes differ from the %d of gnostic, error %v", json, len(got), len(want), err)
		}
		if got, err := ToProtoBinary(json); err != nil || !bytes.Equal(got, want) {
			t.Errorf("%.100s: %d bytes differ from the %d of gnostic, error %v", json, len(got), len(want), err)
		}
	}
}

func TestToProtoBinaryAcceptsYAML(t *testing.T) {
	want, err := ToProtoBinary([]byte(`{"swagger":"2.0","info":{"title":"t","version":"v"},"paths":{}}`))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := ToProtoBinary([]byte("swagger: '2.0'\ninfo: {title: t, version: v}\npaths: {}\n")); err != nil || !bytes.Equal(got, want) {
		t.Errorf("expected %q, got %q, error %v", want, got, err)
	}
}

func TestToProtoBinaryErrors(t *testing.T) {
	for _, json := range []string{
		`[]`, `{}`, `{"swagger":"2.0"`,
		`{"swagger":"2.0","info":{"title":"t","version":"v"},"paths":{"/a":{"unknown":1}}}`,
		`{"swagger":"2.0","info":{"title":"t","version":"v"},"paths":{},"definitions":{"a":{"type":{}}}}`,
		`{"swagger":"2.0","info":{"title":"t","version":"v"},"paths":{}}:`,
	} {
		_, want := openapi_v2.ParseDocument([]byte(json))
		if _, got := ToProtoBinary([]byte(json)); got == nil || fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("%s: expected error %v, got %v", json, want, got)
		}
	}
}

func BenchmarkToProtoBinary(b *testing.B) {
	json := readTestDocument(b)
	b.Run("ToProtoBinary", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, err := ToProtoBinary(json); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("gnostic parses YAML", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			document, err := openapi_v2.ParseDocument(json)
			if err != nil {
				b.Fatal(err)
			}
			if _, err := proto.Marshal(document); err != nil {
				b.Fatal(err)
			}
		}
	})
}
