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

package compressed

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func content(size int) []byte {
	var b bytes.Buffer
	for i := 0; b.Len() < size; i++ {
		b.WriteString("line " + strconv.Itoa(i) + "\n")
	}
	return b.Bytes()[:size]
}

func TestBytes(t *testing.T) {
	for _, size := range []int{0, 1, 1000, 100000} {
		want := content(size)
		document := New(want)
		if document.IsZero() {
			t.Errorf("size %d: the document is absent", size)
		}
		got, err := document.Bytes()
		if err != nil || !bytes.Equal(got, want) {
			t.Errorf("size %d: got %d bytes, error %v", size, len(got), err)
		}
	}
	if got, err := (Document{}).Bytes(); got != nil || err != nil {
		t.Errorf("absent document: got %q, error %v", got, err)
	}
}

func TestFromGzip(t *testing.T) {
	original := New(content(100000))
	document, err := FromGzip(original.gzip)
	if err != nil || !reflect.DeepEqual(document, original) {
		t.Errorf("got %d bytes with hash %s, error %v", document.size, document.sum, err)
	}
	for name, data := range map[string][]byte{
		"empty":     nil,
		"not gzip":  content(100),
		"truncated": original.gzip[:len(original.gzip)-20],
		"wrong sum": append(slices.Clone(original.gzip[:len(original.gzip)-8]), make([]byte, 8)...),
		"more data": append(slices.Clone(original.gzip), 'a'),
	} {
		if document, err := FromGzip(data); err == nil || !document.IsZero() {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestServe(t *testing.T) {
	large, small := content(100000), content(100)
	for _, tc := range []struct {
		name    string
		content []byte
		method  string
		headers map[string]string

		wantStatus   int
		wantEncoding string
		wantBody     []byte
	}{
		{name: "plain", content: large, wantStatus: 200, wantBody: large},
		{name: "plain, no content type", content: large, headers: map[string]string{"Test-No-Type": "1"}, wantStatus: 200, wantBody: large},
		{name: "plain head", content: large, method: http.MethodHead, wantStatus: 200},
		{name: "gzip", content: large, headers: map[string]string{"Accept-Encoding": "gzip"}, wantStatus: 200, wantEncoding: "gzip", wantBody: large},
		{name: "gzip refused", content: large, headers: map[string]string{"Accept-Encoding": "gzip;q=0"}, wantStatus: 200, wantBody: large},
		{name: "small", content: small, headers: map[string]string{"Accept-Encoding": "gzip"}, wantStatus: 200, wantBody: small},
		{name: "not modified", content: large, headers: map[string]string{"Accept-Encoding": "gzip", "If-None-Match": `"tag"`}, wantStatus: 304},
		{name: "not modified, plain", content: large, headers: map[string]string{"If-None-Match": `"tag"`}, wantStatus: 304},
		{name: "head", content: large, method: http.MethodHead, headers: map[string]string{"Accept-Encoding": "gzip"}, wantStatus: 200, wantEncoding: "gzip"},
		{name: "range, gzip", content: large, headers: map[string]string{"Accept-Encoding": "gzip", "Range": "bytes=50000-50099", "If-Range": `"tag"`}, wantStatus: 200, wantEncoding: "gzip", wantBody: large},
		{name: "range, plain", content: large, headers: map[string]string{"Range": "bytes=50000-50099"}, wantStatus: 200, wantBody: large},
		{name: "ranges", content: large, headers: map[string]string{"Range": "bytes=99999-99999,99998-99998"}, wantStatus: 200, wantBody: large},
	} {
		t.Run(tc.name, func(t *testing.T) {
			document := New(tc.content)
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			if tc.method != "" {
				r.Method = tc.method
			}
			for name, value := range tc.headers {
				r.Header.Set(name, value)
			}
			w := httptest.NewRecorder()
			if r.Header.Get("Test-No-Type") == "" {
				w.Header().Set("Content-Type", "text/plain")
			}
			w.Header().Set("Etag", `"tag"`)
			document.Serve(w, r, time.Now())
			if got := r.Header.Get("Range"); got != tc.headers["Range"] {
				t.Errorf("the request of the caller has the range %q now", got)
			}

			if w.Code != tc.wantStatus {
				t.Errorf("status %d, want %d", w.Code, tc.wantStatus)
			}
			if got := w.Header().Get("Content-Encoding"); got != tc.wantEncoding {
				t.Errorf("encoding %q, want %q", got, tc.wantEncoding)
			}
			if got := w.Header().Get("Vary"); got != "Accept-Encoding" {
				t.Errorf("Vary is %q", got)
			}
			body := io.Reader(w.Body)
			if tc.wantEncoding == "gzip" && w.Body.Len() > 0 {
				var err error
				if body, err = gzip.NewReader(body); err != nil {
					t.Fatal(err)
				}
			}
			got, err := io.ReadAll(body)
			if err != nil || !bytes.Equal(got, tc.wantBody) {
				t.Errorf("got %d bytes, want %d, error %v", len(got), len(tc.wantBody), err)
			}
		})
	}
}

type discard struct{ header http.Header }

func (d discard) Header() http.Header         { return d.header }
func (d discard) Write(p []byte) (int, error) { return len(p), nil }
func (d discard) WriteHeader(int)             {}

func BenchmarkDocument(b *testing.B) {
	data, err := os.ReadFile("../../test/integration/testdata/aggregator/openapi.json")
	if err != nil {
		b.Fatal(err)
	}
	b.Run("New", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			New(data)
		}
	})
	document := New(data)
	b.Logf("%d bytes, %d compressed", len(data), len(document.gzip))
	for _, encoding := range []string{"gzip", "identity"} {
		b.Run("Serve/"+encoding, func(b *testing.B) {
			b.ReportAllocs()
			r := httptest.NewRequest(http.MethodGet, "/", strings.NewReader(""))
			r.Header.Set("Accept-Encoding", encoding)
			for b.Loop() {
				document.Serve(discard{http.Header{}}, r, time.Time{})
			}
		})
	}
}
