package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/RainYuGG/schema-comparison/internal/model"
	"github.com/RainYuGG/schema-comparison/internal/store"
)

type fakeTreeReader struct {
	comps []store.ComparisonMeta
	data  *store.ComparisonTreeData
}

func (f *fakeTreeReader) ListComparisons(_ context.Context, _ string, _ int) ([]store.ComparisonMeta, error) {
	return f.comps, nil
}

func (f *fakeTreeReader) LoadComparisonTreeData(_ context.Context, _ string, _ int64) (*store.ComparisonTreeData, error) {
	return f.data, nil
}

func TestWebServerEndpoints(t *testing.T) {
	reader := &fakeTreeReader{
		comps: []store.ComparisonMeta{{ComparisonID: 18, RunID: 18, GroupName: "default", IsPrimary: true}},
		data: &store.ComparisonTreeData{
			Meta:        store.ComparisonMeta{ComparisonID: 18, RunID: 18, GroupName: "default", RunStatus: model.RunSuccess},
			Definitions: map[string][]byte{},
		},
	}
	srv := NewHandler(reader, "default")

	// 1. GET / returns embedded HTML UI
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	srv.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Schema Diff Tree") {
		t.Fatalf("GET / status=%d bodyLen=%d", rec.Code, rec.Body.Len())
	}

	// 2. GET /healthz
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /healthz status=%d", rec.Code)
	}

	// 3. GET /api/comparisons
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/comparisons?group=default", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/comparisons status=%d", rec.Code)
	}
	var comps []store.ComparisonMeta
	if err := json.Unmarshal(rec.Body.Bytes(), &comps); err != nil || len(comps) != 1 {
		t.Fatalf("decode comparisons: (%+v, %v)", comps, err)
	}

	// 4. GET /api/tree with server-side pagination metadata
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/tree?group=default&comparison_id=18&page=1&page_size=25", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/tree status=%d body=%s", rec.Code, rec.Body.String())
	}
	var resp TreeResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil || resp.Meta.ComparisonID != 18 || resp.Page != 1 || resp.PageSize != 25 {
		t.Fatalf("decode tree response: (%+v, %v)", resp, err)
	}

	// 5. GET /api/patterns
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/patterns?group=default&comparison_id=18", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/patterns status=%d body=%s", rec.Code, rec.Body.String())
	}

	// 6. GET /api/patch-sql requires db param; returns SQL text when db provided
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/patch-sql?group=default&comparison_id=18", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("GET /api/patch-sql without db status=%d, want 400", rec.Code)
	}
	rec = httptest.NewRecorder()
	srv.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/patch-sql?group=default&comparison_id=18&db=F18&download=1", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Oracle 19c Draft Remediation SQL for DB: F18") {
		t.Fatalf("GET /api/patch-sql status=%d body=%s", rec.Code, rec.Body.String())
	}
}
