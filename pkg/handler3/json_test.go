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

package handler3

import (
	"net/http"
	"net/http/httptest"
	"runtime"
	"testing"
	"weak"

	"k8s.io/kube-openapi/pkg/cached"
	"k8s.io/kube-openapi/pkg/spec3"
	"k8s.io/kube-openapi/pkg/validation/spec"
)

const groupVersion = "apis/apps/v1"

func get(t *testing.T, o *OpenAPIService) (string, string) {
	t.Helper()
	w := httptest.NewRecorder()
	o.HandleGroupVersion(w, httptest.NewRequest("GET", "/openapi/v3/"+groupVersion, nil))
	if w.Code != http.StatusOK {
		t.Fatalf("unexpected status %d", w.Code)
	}
	return w.Body.String(), w.Header().Get("Etag")
}

func TestUpdateGroupVersionJSONLazy(t *testing.T) {
	o := NewOpenAPIService()
	o.UpdateGroupVersion(groupVersion, &spec3.OpenAPI{Version: "3.0", Info: &spec.Info{InfoProps: spec.InfoProps{Title: "a < b"}}})
	body, etag := get(t, o)

	o.UpdateGroupVersionJSONLazy(groupVersion, cached.Static([]byte(body), "same content"))
	if jsonBody, jsonEtag := get(t, o); jsonBody != body || jsonEtag != etag {
		t.Errorf("expected %q with etag %s, got %q with etag %s", body, etag, jsonBody, jsonEtag)
	}

	const updated = `{"openapi":"3.0","info":{"title":"updated","version":""}}`
	o.UpdateGroupVersionJSONLazy(groupVersion, cached.Static([]byte(updated), "updated"))
	if updatedBody, updatedEtag := get(t, o); updatedBody != updated || updatedEtag == etag {
		t.Errorf("expected %q with a new etag, got %q with etag %s", updated, updatedBody, updatedEtag)
	}
}

func TestServiceReleasesParsedSpec(t *testing.T) {
	parsed := &spec3.OpenAPI{Version: "3.0"}
	released := weak.Make(parsed)
	o := NewOpenAPIService()
	o.UpdateGroupVersion(groupVersion, parsed)
	get(t, o)

	for range 3 {
		runtime.GC()
	}
	if released.Value() != nil {
		t.Error("the service keeps the parsed spec in memory")
	}
	runtime.KeepAlive(o)
}
