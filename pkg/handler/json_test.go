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
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"weak"

	"k8s.io/kube-openapi/pkg/cached"
	"k8s.io/kube-openapi/pkg/compressed"
	"k8s.io/kube-openapi/pkg/validation/spec"
)

func get(t *testing.T, mux *http.ServeMux) (string, string) {
	t.Helper()
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("GET", "/openapi/v2", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("unexpected status %d", w.Code)
	}
	return w.Body.String(), w.Header().Get("Etag")
}

func TestSpecThatCannotBeSerializedKeepsTheLast(t *testing.T) {
	mux := http.NewServeMux()
	o := NewOpenAPIService(&spec.Swagger{SwaggerProps: spec.SwaggerProps{Swagger: "2.0"}})
	o.RegisterOpenAPIVersionedService("/openapi/v2", mux)
	want, wantEtag := get(t, mux)

	invalid := &spec.Swagger{SwaggerProps: spec.SwaggerProps{Swagger: "2.0"}}
	invalid.AddExtension("x-number", math.NaN())
	if err := o.UpdateSpec(invalid); err != nil {
		t.Fatal(err)
	}
	if body, etag := get(t, mux); body != want || etag != wantEtag {
		t.Errorf("expected %q with etag %s, got %q with etag %s", want, wantEtag, body, etag)
	}
}

func TestSpecThatPanicsDoesNotEndTheProcess(t *testing.T) {
	mux := http.NewServeMux()
	NewOpenAPIService(nil).RegisterOpenAPIVersionedService("/openapi/v2", mux)
	for range 2 {
		func() {
			defer func() {
				if recover() == nil {
					t.Error("expected a panic in the goroutine of the request")
				}
			}()
			mux.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/openapi/v2", nil))
		}()
	}
}

func TestServiceReleasesParsedSpec(t *testing.T) {
	mux := http.NewServeMux()
	parsed := &spec.Swagger{SwaggerProps: spec.SwaggerProps{Swagger: "2.0"}}
	initial := weak.Make(parsed)
	o := NewOpenAPIService(parsed)
	o.RegisterOpenAPIVersionedService("/openapi/v2", mux)
	get(t, mux)
	for range 3 {
		runtime.GC()
	}
	if initial.Value() != nil {
		t.Error("the service keeps the initial parsed spec in memory")
	}

	var updated weak.Pointer[spec.Swagger]
	o.UpdateSpecLazy(cached.Func(func() (*spec.Swagger, string, error) {
		s := &spec.Swagger{SwaggerProps: spec.SwaggerProps{Swagger: "2.0", Host: "updated"}}
		updated = weak.Make(s)
		return s, "updated", nil
	}))
	get(t, mux)

	for range 3 {
		runtime.GC()
	}
	if updated.Value() != nil {
		t.Error("the service keeps the updated parsed spec in memory")
	}
	runtime.KeepAlive(o)
}

func TestUpdateDocumentLazy(t *testing.T) {
	const first, second = `{"swagger":"2.0","paths":{"/first":{}}}`, `{"swagger":"2.0","paths":{"/second":{}}}`
	mux := http.NewServeMux()
	o := NewOpenAPIServiceDocumentLazy(cached.Static(compressed.New([]byte(first)), "1"))
	o.RegisterOpenAPIVersionedService("/openapi/v2", mux)
	body, etag := get(t, mux)
	if body != first {
		t.Errorf("expected %q, got %q", first, body)
	}

	parsed := &spec.Swagger{}
	if err := parsed.UnmarshalJSON([]byte(first)); err != nil {
		t.Fatal(err)
	}
	if err := o.UpdateSpec(parsed); err != nil {
		t.Fatal(err)
	}
	if specBody, specEtag := get(t, mux); specBody != first || specEtag != etag {
		t.Errorf("the parsed spec is served as %q with etag %s, its JSON as %q with etag %s", specBody, specEtag, first, etag)
	}

	o.UpdateDocumentLazy(cached.Static(compressed.New([]byte(second)), "2"))
	secondBody, secondEtag := get(t, mux)
	if secondBody != second || secondEtag == etag {
		t.Errorf("expected %q with a new etag, got %q with etag %s", second, secondBody, secondEtag)
	}

	o.UpdateDocumentLazy(cached.Result[compressed.Document]{Err: errors.New("no spec")})
	if body, etag := get(t, mux); body != second || etag != secondEtag {
		t.Errorf("expected the last good spec %q after an error, got %q", second, body)
	}
}

// The gzip forms of this spec take some kilobytes, the plain ones 32 MB each.
func TestServiceHoldsNothingPlain(t *testing.T) {
	mux := http.NewServeMux()
	o := NewOpenAPIService(&spec.Swagger{SwaggerProps: spec.SwaggerProps{Swagger: "2.0"}})
	o.RegisterOpenAPIVersionedService("/openapi/v2", mux)
	inUse := func() uint64 {
		var stats runtime.MemStats
		for range 3 {
			runtime.GC()
		}
		runtime.ReadMemStats(&stats)
		return stats.HeapAlloc
	}

	before := inUse()
	o.UpdateSpecLazy(cached.Func(func() (*spec.Swagger, string, error) {
		return &spec.Swagger{SwaggerProps: spec.SwaggerProps{
			Swagger: "2.0", Info: &spec.Info{InfoProps: spec.InfoProps{Title: strings.Repeat("a", 32<<20), Version: "v"}}, Paths: &spec.Paths{},
		}}, "large", nil
	}))
	if body, _ := get(t, mux); len(body) < 32<<20 {
		t.Fatalf("unexpected body of %d bytes", len(body))
	}
	w, r := httptest.NewRecorder(), httptest.NewRequest("GET", "/openapi/v2", nil)
	r.Header.Set("Accept", "application/"+subTypeProtobuf)
	mux.ServeHTTP(w, r)
	if w.Body.Len() < 32<<20 {
		t.Fatalf("unexpected protobuf body of %d bytes", w.Body.Len())
	}
	w = nil
	if after := inUse(); after > before+8<<20 {
		t.Errorf("the service holds %d bytes", after-before)
	}
	runtime.KeepAlive(o)
}

// The two forms have one etag and one time, because they change together.
func TestProtobufHasTheEtagOfTheJSON(t *testing.T) {
	mux := http.NewServeMux()
	document := &spec.Swagger{SwaggerProps: spec.SwaggerProps{Swagger: "2.0", Info: &spec.Info{InfoProps: spec.InfoProps{Title: "t", Version: "v"}}, Paths: &spec.Paths{}}}
	NewOpenAPIService(document).RegisterOpenAPIVersionedService("/openapi/v2", mux)
	header := func(accept string) http.Header {
		w, r := httptest.NewRecorder(), httptest.NewRequest("GET", "/openapi/v2", nil)
		r.Header.Set("Accept", accept)
		mux.ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("%s: unexpected status %d", accept, w.Code)
		}
		return w.Header()
	}
	json, proto := header("application/json"), header("application/"+subTypeProtobuf)
	for _, name := range []string{"Etag", "Last-Modified"} {
		if json.Get(name) == "" || json.Get(name) != proto.Get(name) {
			t.Errorf("%s: %q for JSON, %q for protobuf", name, json.Get(name), proto.Get(name))
		}
	}
}
