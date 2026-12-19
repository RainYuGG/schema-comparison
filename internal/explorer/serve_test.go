package explorer

import (
	"net/http/httptest"
	"testing"
	"testing/fstest"
)

func TestStaticAndAPIRoutes(t *testing.T) {
	h := webHandler(nil, fstest.MapFS{"index.html": {Data: []byte("Schema Explorer")}})
	for _, tc := range []struct {
		method, path string
		code         int
	}{{"GET", "/", 200}, {"POST", "/api/v1/tree", 405}, {"GET", "/api/unknown", 404}} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, nil))
		if w.Code != tc.code {
			t.Fatalf("%s %s got %d", tc.method, tc.path, w.Code)
		}
	}
}
