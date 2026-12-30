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

package cached_test

import (
	"runtime"
	"testing"
	"weak"

	"k8s.io/kube-openapi/pkg/cached"
)

type document struct {
	name string
	body [1 << 16]byte
}

func collected(p weak.Pointer[document]) bool {
	for range 5 {
		runtime.GC()
		if p.Value() == nil {
			return true
		}
	}
	return false
}

func TestMergeReleasesInputs(t *testing.T) {
	var input weak.Pointer[document]
	merges := 0
	merger := cached.Transform(func(d *document, etag string, err error) (string, string, error) {
		merges++
		return d.name, etag, err
	}, cached.Func(func() (*document, string, error) {
		d := &document{name: "input"}
		input = weak.Make(d)
		return d, "etag", nil
	}))

	for range 2 {
		value, etag, err := merger.Get()
		if value != "input" || etag != "etag" || err != nil {
			t.Fatalf("unexpected result: %q, %q, %v", value, etag, err)
		}
		if !collected(input) {
			t.Fatal("the merger keeps its input in memory")
		}
	}
	if merges != 1 {
		t.Fatalf("expected one merge, got %d", merges)
	}
	runtime.KeepAlive(merger)
}

func TestOnceReleasesSource(t *testing.T) {
	d := &document{name: "source"}
	source := weak.Make(d)
	once := cached.Once(cached.Transform(func(d *document, etag string, err error) (string, string, error) {
		return d.name, etag, err
	}, cached.Static(d, "etag")))
	d = nil

	for range 2 {
		value, etag, err := once.Get()
		if value != "source" || etag != "etag" || err != nil {
			t.Fatalf("unexpected result: %q, %q, %v", value, etag, err)
		}
	}
	if !collected(source) {
		t.Fatal("Once keeps its source in memory")
	}
	runtime.KeepAlive(once)
}

// The server of a request recovers from a panic, but only in the goroutine of the
// request. The next request has to build the value again.
func TestTransformPanics(t *testing.T) {
	for _, place := range []string{"source", "transformation"} {
		t.Run(place, func(t *testing.T) {
			broken := true
			fail := func(where string) {
				if broken && where == place {
					panic(place)
				}
			}
			value := cached.Transform(func(s string, etag string, err error) (string, string, error) {
				fail("transformation")
				return s + "!", etag, err
			}, cached.Func(func() (string, string, error) {
				fail("source")
				return "value", "etag", nil
			}))

			func() {
				defer func() {
					if recover() == nil {
						t.Error("expected a panic")
					}
				}()
				value.Get()
			}()
			broken = false
			if got, etag, err := value.Get(); got != "value!" || etag != "etag" || err != nil {
				t.Errorf("unexpected result after a panic: %q, %q, %v", got, etag, err)
			}
		})
	}
}

func TestOncePanics(t *testing.T) {
	once := cached.Once(cached.Func(func() (string, string, error) { panic("source") }))
	for range 2 {
		func() {
			defer func() {
				if recover() == nil {
					t.Error("expected a panic")
				}
			}()
			once.Get()
		}()
	}
}
