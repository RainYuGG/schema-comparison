package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"testing/fstest"
)

func TestExplorerAPI(t *testing.T) {
	db := testReport(t)
	run := fleetFixture(t, db)
	if dsn := os.Getenv("EXPLORER_DSN"); dsn != "" {
		viewer, err := sql.Open("mysql", dsn)
		if err != nil {
			t.Fatal(err)
		}
		defer viewer.Close()
		if _, err = viewer.Exec("SELECT * FROM snapshot_objects LIMIT 0"); err == nil {
			t.Fatal("reader can access staging")
		}
		db = viewer
	}
	h := apiHandler(db)
	get := func(path string, status int) string {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/"+path, nil))
		if w.Code != status || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	if !strings.Contains(get("groups", 200), "FAB") {
		t.Fatal("missing group")
	}
	query := fmt.Sprintf("?group=FAB&run_id=%d", run)
	get("tree"+query+"&peer=F12", 400)
	get("tree"+query+"&peer=F12&peer=wrong", 400)
	get("tree?group=FAB&run_id=0", 409)
	read := func(path string) []node {
		t.Helper()
		var r struct{ Nodes []node }
		body := get(path, 200)
		if err := json.Unmarshal([]byte(body), &r); err != nil || strings.Contains(body, "VARCHAR2") {
			t.Fatal(body, err)
		}
		return r.Nodes
	}
	roots := read("tree" + query)
	if len(roots) != 2 || roots[0].Name != "SAR" || roots[0].Changed != 2 || roots[1].Changed != 0 {
		t.Fatal(roots)
	}
	if nodes := read("tree" + query + "&diff_only=true&peer=F01&peer=F02"); len(nodes) != 0 {
		t.Fatal(nodes)
	}
	if nodes := read("tree" + query + "&diff_only=true&peer=F17&peer=F02"); len(nodes) != 1 || nodes[0].Changed != 1 {
		t.Fatal(nodes)
	}
	hits := read("search" + query + "&q=order_no")
	if len(hits) != 1 || len(hits[0].Path) != 3 {
		t.Fatal(hits)
	}
	detail := get("objects/"+hits[0].ID+query, 200)
	if !strings.Contains(detail, "F17SAR") || !strings.Contains(detail, "VARCHAR2") {
		t.Fatal(detail)
	}
	body := get("objects/"+hits[0].ID+query+"&peer=F12&peer=F18", 200)
	if strings.Contains(body, "F17SAR") || strings.Contains(body, `"30"`) {
		t.Fatal(body)
	}
	table := read("tree" + query + "&parent=" + roots[0].ID + "&diff_only=true")
	if len(table) != 1 || table[0].Name != "ORDERS" || table[0].Changed != 2 {
		t.Fatal(table)
	}
	types := read("tree" + query + "&parent=" + table[0].ID)
	if len(types) != 4 || types[0].Name != "COLUMN" || types[0].Total != 32 {
		t.Fatal(types)
	}
	cols := read("tree" + query + "&parent=" + types[0].ID)
	if len(cols) != 32 || cols[0].Name != "ORDER_NO" {
		t.Fatal(cols)
	}
	if !strings.Contains(get("objects/"+cols[1].ID+query, 200), "NUMBER") {
		t.Fatal("matched definition missing")
	}
}

func TestServeRequiresSeparateReader(t *testing.T) {
	t.Setenv("EXPLORER_DSN", "")
	err := execute(context.Background(), []string{"serve", "--config", "config.example.yaml"})
	if err == nil || !strings.Contains(err.Error(), "EXPLORER_DSN") {
		t.Fatal(err)
	}
}

func TestSnapshotTransitions(t *testing.T) {
	db := testReport(t)
	ctx := context.Background()
	lock, err := acquire(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.release()
	g := Group{Name: "Transitions", Owners: []string{"APP"}, Databases: []Target{{Name: "one"}, {Name: "two"}, {Name: "three"}, {Name: "four"}}}
	run, err := startRun(ctx, db, g)
	if err != nil {
		t.Fatal(err)
	}
	for i, p := range g.Databases {
		b := newSnapshot(db, run, p.Name)
		add := func(k Key, a Attributes) {
			if err := b.add(ctx, Object{k, a}); err != nil {
				t.Fatal(err)
			}
		}
		add(Key{Owner: "APP", Name: "APP", Kind: "OWNER"}, Attributes{"PRESENT": "YES"})
		if i < 2 {
			add(Key{Owner: "APP", Table: "A.B", Kind: "TABLE", Name: "A.B"}, Attributes{"TEMPORARY": "N"})
			for n := 0; n < 101; n++ {
				add(Key{Owner: "APP", Table: "A.B", Kind: "COLUMN", Name: fmt.Sprintf("Mixed.%03d", n)}, Attributes{"DEFAULT": strings.Repeat("x", 4100)})
			}
		}
		if i != 3 {
			add(Key{Owner: "APP", Kind: "SYNONYM", Name: "S"}, Attributes{"TABLE_NAME": p.Name})
		}
		if err = b.flush(ctx); err != nil {
			t.Fatal(err)
		}
		if err = finishPeer(ctx, db, run, p.Name, 1, ""); err != nil {
			t.Fatal(err)
		}
	}
	if err = lock.publish(ctx, run, g.Name); err == nil {
		t.Fatal("published without inventory")
	}
	if err = buildReport(ctx, db, run, g); err != nil {
		t.Fatal(err)
	}
	if err = lock.publish(ctx, run, g.Name); err != nil {
		t.Fatal(err)
	}
	h := apiHandler(db)
	query := func(path string) page {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", fmt.Sprintf("/api/v1/%s&group=Transitions&run_id=%d", path, run), nil))
		var result page
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil {
			t.Fatal(w.Code, w.Body.String())
		}
		return result
	}
	first := query("search?q=mIxEd.")
	second := query("search?q=mIxEd.&cursor=100")
	if first.Next != 100 || len(first.Nodes) != 100 || len(second.Nodes) != 1 || second.Nodes[0].Name != "Mixed.100" {
		t.Fatal("incorrect page")
	}
	if n := query("tree?diff_only=true").Nodes[0]; n.Changed != 2 || n.Missing != 2 || n.Different != 1 {
		t.Fatal(n)
	}
	if n := query("tree?peer=three&peer=four").Nodes[0]; n.Changed != 1 || n.Total != 2 || n.Different != 0 {
		t.Fatal(n)
	}
	if n := query("search?q=Mixed&peer=three&peer=four").Nodes; len(n) != 0 {
		t.Fatal("children of absent table")
	}
}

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
