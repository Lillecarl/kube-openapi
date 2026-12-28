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
	"math"
	"net/http"
	"net/http/httptest"
	"runtime"
	"testing"
	"weak"

	"k8s.io/kube-openapi/pkg/cached"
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
