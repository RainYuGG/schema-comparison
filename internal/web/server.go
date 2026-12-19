package web

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/RainYuGG/schema-comparison/internal/model"
	"github.com/RainYuGG/schema-comparison/internal/patch"
	"github.com/RainYuGG/schema-comparison/internal/store"
)

//go:embed static/index.html
var indexHTML []byte

// TreeReader is the minimal read-only MariaDB interface required by the Web UI.
type TreeReader interface {
	ListComparisons(ctx context.Context, groupName string, limit int) ([]store.ComparisonMeta, error)
	LoadComparisonTreeData(ctx context.Context, groupName string, comparisonID int64) (*store.ComparisonTreeData, error)
}

// NewHandler constructs a read-only HTTP handler serving the interactive Tree Diff UI,
// Pattern Clustering API, and Draft Patch SQL download endpoint.
func NewHandler(reader TreeReader, defaultGroup string) http.Handler {
	if defaultGroup == "" {
		defaultGroup = "default"
	}
	mux := http.NewServeMux()

	parseGroupAndComp := func(r *http.Request) (string, int64, error) {
		group := strings.TrimSpace(r.URL.Query().Get("group"))
		if group == "" {
			group = defaultGroup
		}
		var compID int64
		if rawID := strings.TrimSpace(r.URL.Query().Get("comparison_id")); rawID != "" && rawID != "latest" {
			id, err := strconv.ParseInt(rawID, 10, 64)
			if err != nil || id < 0 {
				return "", 0, fmt.Errorf("invalid comparison_id")
			}
			compID = id
		}
		return group, compID, nil
	}

	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok\n"))
	})

	mux.HandleFunc("/api/comparisons", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		group := strings.TrimSpace(r.URL.Query().Get("group"))
		if group == "" {
			group = defaultGroup
		}
		list, err := reader.ListComparisons(r.Context(), group, 50)
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, list)
	})

	mux.HandleFunc("/api/tree", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		group, compID, err := parseGroupAndComp(r)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		data, err := reader.LoadComparisonTreeData(r.Context(), group, compID)
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, err.Error())
			return
		}

		q := r.URL.Query()
		page, _ := strconv.Atoi(q.Get("page"))
		pageSize, _ := strconv.Atoi(q.Get("page_size"))
		onlyDiff := q.Get("only_diff") != "0"

		tree := BuildTree(data)
		filtered := ApplyFilterAndPagination(tree, TreeFilter{
			OnlyDiff: onlyDiff,
			Owner:    q.Get("owner"),
			DB:       q.Get("db"),
			Query:    q.Get("q"),
			Severity: patch.Severity(strings.ToUpper(strings.TrimSpace(q.Get("severity")))),
			Page:     page,
			PageSize: pageSize,
		})
		writeJSON(w, filtered)
	})

	mux.HandleFunc("/api/patterns", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		group, compID, err := parseGroupAndComp(r)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		data, err := reader.LoadComparisonTreeData(r.Context(), group, compID)
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, err.Error())
			return
		}
		q := r.URL.Query()
		patterns := patch.BuildPatterns(data, patch.PatternFilter{
			Owner:    q.Get("owner"),
			DB:       q.Get("db"),
			Severity: patch.Severity(strings.ToUpper(strings.TrimSpace(q.Get("severity")))),
			Query:    q.Get("q"),
		})
		writeJSON(w, patterns)
	})

	mux.HandleFunc("/api/patch-sql", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		group, compID, err := parseGroupAndComp(r)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		q := r.URL.Query()
		dbName := strings.TrimSpace(q.Get("db"))
		if dbName == "" {
			writeJSONError(w, http.StatusBadRequest, "query param 'db' is required to generate per-DB remediation SQL")
			return
		}
		data, err := reader.LoadComparisonTreeData(r.Context(), group, compID)
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, err.Error())
			return
		}

		var sevs []patch.Severity
		if raw := strings.TrimSpace(q.Get("severity")); raw != "" {
			for _, p := range strings.Split(raw, ",") {
				if s := strings.ToUpper(strings.TrimSpace(p)); s != "" {
					sevs = append(sevs, patch.Severity(s))
				}
			}
		}
		var types []model.ObjectType
		if raw := strings.TrimSpace(q.Get("type")); raw != "" {
			for _, p := range strings.Split(raw, ",") {
				if t := strings.ToUpper(strings.TrimSpace(p)); t != "" {
					types = append(types, model.ObjectType(t))
				}
			}
		}

		script, err := patch.GenerateDBPatchSQL(data, patch.SQLGenOptions{
			DBName:      dbName,
			Severities:  sevs,
			ObjectTypes: types,
			Owner:       q.Get("owner"),
			Table:       q.Get("table"),
		})
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}

		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		if q.Get("download") == "1" {
			fname := fmt.Sprintf("patch_%s_comp%d.sql", dbName, script.ComparisonID)
			w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", fname))
		}
		_, _ = w.Write([]byte(script.SQL))
	})

	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(indexHTML)
	})

	return mux
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(v)
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}
