package web

import (
	"context"
	_ "embed"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/RainYuGG/schema-comparison/internal/store"
)

//go:embed static/index.html
var indexHTML []byte

// TreeReader is the minimal read-only MariaDB interface required by the Web UI.
type TreeReader interface {
	ListComparisons(ctx context.Context, groupName string, limit int) ([]store.ComparisonMeta, error)
	LoadComparisonTreeData(ctx context.Context, groupName string, comparisonID int64) (*store.ComparisonTreeData, error)
}

// NewHandler constructs a read-only HTTP handler serving the interactive Tree Diff UI and JSON APIs.
func NewHandler(reader TreeReader, defaultGroup string) http.Handler {
	if defaultGroup == "" {
		defaultGroup = "default"
	}
	mux := http.NewServeMux()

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
		group := strings.TrimSpace(r.URL.Query().Get("group"))
		if group == "" {
			group = defaultGroup
		}
		var compID int64
		if rawID := strings.TrimSpace(r.URL.Query().Get("comparison_id")); rawID != "" && rawID != "latest" {
			id, err := strconv.ParseInt(rawID, 10, 64)
			if err != nil || id < 0 {
				writeJSONError(w, http.StatusBadRequest, "invalid comparison_id")
				return
			}
			compID = id
		}
		data, err := reader.LoadComparisonTreeData(r.Context(), group, compID)
		if err != nil {
			writeJSONError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, BuildTree(data))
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
