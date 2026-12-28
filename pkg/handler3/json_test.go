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
	"errors"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"weak"

	"k8s.io/kube-openapi/pkg/cached"
	"k8s.io/kube-openapi/pkg/compressed"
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

// The gzip forms of this spec take some kilobytes, the plain ones 32 MB each.
func TestServiceHoldsNothingPlain(t *testing.T) {
	o := NewOpenAPIService()
	inUse := func() uint64 {
		var stats runtime.MemStats
		for range 3 {
			runtime.GC()
		}
		runtime.ReadMemStats(&stats)
		return stats.HeapAlloc
	}

	before := inUse()
	o.UpdateGroupVersionLazy(groupVersion, cached.Func(func() (*spec3.OpenAPI, string, error) {
		info := &spec.Info{InfoProps: spec.InfoProps{Title: strings.Repeat("a", 32<<20), Version: "v"}}
		return &spec3.OpenAPI{Version: "3.0.0", Info: info, Paths: &spec3.Paths{}}, "large", nil
	}))
	for _, accept := range []string{"application/json", "application/" + subTypeProtobuf} {
		w, r := httptest.NewRecorder(), httptest.NewRequest("GET", "/openapi/v3/"+groupVersion, nil)
		r.Header.Set("Accept", accept)
		o.HandleGroupVersion(w, r)
		if w.Body.Len() < 32<<20 {
			t.Fatalf("%s: unexpected body of %d bytes", accept, w.Body.Len())
		}
	}
	if after := inUse(); after > before+8<<20 {
		t.Errorf("the service holds %d bytes", after-before)
	}
	runtime.KeepAlive(o)
}

func TestErrorKeepsTheLastDocument(t *testing.T) {
	o := NewOpenAPIService()
	for _, title := range []string{"first", "second"} {
		o.UpdateGroupVersion(groupVersion, &spec3.OpenAPI{Version: "3.0.0", Info: &spec.Info{InfoProps: spec.InfoProps{Title: title}}})
		if body, _ := get(t, o); !strings.Contains(body, title) {
			t.Fatalf("expected the %s document, got %s", title, body)
		}
	}
	o.UpdateGroupVersionDocumentLazy(groupVersion, cached.Result[compressed.Document]{Err: errors.New("no spec")})
	if body, _ := get(t, o); !strings.Contains(body, "second") {
		t.Errorf("expected the second document after an error, got %s", body)
	}
}

// Each response has to be one whole document with its own etag.
func TestConcurrentUpdates(t *testing.T) {
	o := NewOpenAPIService()
	update := func(i int) {
		o.UpdateGroupVersion(groupVersion, &spec3.OpenAPI{Version: "3.0.0", Info: &spec.Info{InfoProps: spec.InfoProps{Title: strconv.Itoa(i), Version: "v"}}, Paths: &spec3.Paths{}})
	}
	update(0)
	const updates = 200
	var group sync.WaitGroup
	group.Go(func() {
		for i := range updates {
			update(i)
		}
	})
	for _, accept := range []string{"application/json", "application/json", "application/" + subTypeProtobuf} {
		group.Go(func() {
			for range updates {
				w, r := httptest.NewRecorder(), httptest.NewRequest("GET", "/openapi/v3/"+groupVersion, nil)
				r.Header.Set("Accept", accept)
				o.HandleGroupVersion(w, r)
				if w.Body.Len() == 0 {
					t.Errorf("%s: empty body", accept)
				}
				if etag := strconv.Quote(computeETag(w.Body.Bytes())); accept == "application/json" && w.Header().Get("Etag") != etag {
					t.Errorf("etag %s for a body with %s", w.Header().Get("Etag"), etag)
				}
			}
		})
	}
	group.Wait()
	if body, _ := get(t, o); !strings.Contains(body, strconv.Itoa(updates-1)) {
		t.Errorf("expected the last document, got %s", body)
	}
}
