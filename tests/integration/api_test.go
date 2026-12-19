package integration_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/RainYuGG/schema-comparison/internal/config"
	"github.com/RainYuGG/schema-comparison/internal/explorer"
	"github.com/RainYuGG/schema-comparison/internal/report"
	"github.com/RainYuGG/schema-comparison/internal/schema"
)

func TestExplorerAPI(t *testing.T) {
	db := testReport(t)
	run := fleetFixture(t, db)
	ctx := context.Background()
	for _, name := range []string{"FAB", "FirstFailure"} {
		id, err := report.StartRun(ctx, db, config.Group{Name: name, Databases: []config.Target{{Name: "F01"}, {Name: "F02"}}})
		if err != nil {
			t.Fatal(err)
		}
		if err = report.FinishPeer(ctx, db, id, "F01", 0, "timeout"); err != nil {
			t.Fatal(err)
		}
		if err = report.FailRun(ctx, db, id, "collection failed"); err != nil {
			t.Fatal(err)
		}
	}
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
	h := explorer.API(db)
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
	get("history?group=FAB&days=100", 400)
	get("history?group=unknown", 400)
	for _, name := range []string{"FAB", "FirstFailure"} {
		var result struct {
			Runs []struct {
				Status             string
				Missing, Different int
			}
			Peers []struct{ Peer, Status, Error string }
		}
		body := get("history?group="+name+"&days=7", 200)
		if err := json.Unmarshal([]byte(body), &result); err != nil || len(result.Peers) != 2 || result.Peers[0].Error != "timeout" || len(result.Runs) == 0 || result.Runs[0].Status != "FAILED" {
			t.Fatal(body, err)
		}
		if name == "FAB" && (len(result.Runs) < 2 || result.Runs[1].Missing != 1 || result.Runs[1].Different != 1) {
			t.Fatal(body)
		}
		if name == "FirstFailure" && result.Runs[0].Missing != 0 {
			t.Fatal(body)
		}
	}
	query := fmt.Sprintf("?group=FAB&run_id=%d", run)
	get("tree"+query+"&peer=F12", 400)
	get("tree"+query+"&peer=F12&peer=wrong", 400)
	get("tree?group=FAB&run_id=0", 409)
	read := func(path string) []explorer.Node {
		t.Helper()
		var r struct{ Nodes []explorer.Node }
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
	subset := query + "&peer=F17&peer=F12"
	for _, id := range []string{roots[0].ID, table[0].ID, types[0].ID} {
		selected := read("tree" + subset + "&parent=" + id + "&diff_only=true")
		if len(selected) != 1 || selected[0].Changed != 1 || selected[0].Different != 1 {
			t.Fatalf("wrong rollup %v", selected)
		}
	}
	if tables := read("search" + subset + "&q=ORDERS"); len(tables) != 1 || tables[0].Changed != 1 {
		t.Fatal(tables)
	}
	if !strings.Contains(get("objects/"+cols[1].ID+query, 200), "NUMBER") {
		t.Fatal("matched definition missing")
	}
}

func TestSnapshotTransitions(t *testing.T) {
	db := testReport(t)
	ctx := context.Background()
	lock, err := report.Acquire(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()
	g := config.Group{Name: "Transitions", Owners: []string{"APP"}, Databases: []config.Target{{Name: "one"}, {Name: "two"}, {Name: "three"}, {Name: "four"}}}
	run, err := report.StartRun(ctx, db, g)
	if err != nil {
		t.Fatal(err)
	}
	for i, p := range g.Databases {
		b := report.NewSnapshot(db, run, p.Name)
		add := func(k schema.Key, a schema.Attributes) {
			if err := b.Add(ctx, schema.Object{Key: k, Attrs: a}); err != nil {
				t.Fatal(err)
			}
		}
		add(schema.Key{Owner: "APP", Name: "APP", Kind: "OWNER"}, schema.Attributes{"PRESENT": "YES"})
		if i < 2 {
			add(schema.Key{Owner: "APP", Table: "A.B", Kind: "TABLE", Name: "A.B"}, schema.Attributes{"TEMPORARY": "N"})
			for n := 0; n < 2101; n++ {
				add(schema.Key{Owner: "APP", Table: "A.B", Kind: "COLUMN", Name: fmt.Sprintf("Mixed.%04d", n)}, schema.Attributes{"DATA_TYPE": "NUMBER"})
			}
		}
		if i != 3 {
			add(schema.Key{Owner: "APP", Kind: "SYNONYM", Name: "S"}, schema.Attributes{"TABLE_NAME": p.Name})
		}
		if err = b.Flush(ctx); err != nil {
			t.Fatal(err)
		}
		if err = report.FinishPeer(ctx, db, run, p.Name, 1, ""); err != nil {
			t.Fatal(err)
		}
	}
	if err = lock.Publish(ctx, run, g.Name); err == nil {
		t.Fatal("published without inventory")
	}
	if err = report.Build(ctx, db, run, g); err != nil {
		t.Fatal(err)
	}
	if err = lock.Publish(ctx, run, g.Name); err != nil {
		t.Fatal(err)
	}
	h := explorer.API(db)
	type page struct {
		Nodes []explorer.Node
		Next  int
	}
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
	second := query("search?q=mIxEd.&cursor=2100&peer=one&peer=two")
	if first.Next != 100 || len(first.Nodes) != 100 || len(second.Nodes) != 1 || second.Nodes[0].Name != "Mixed.2100" {
		t.Fatal("incorrect page")
	}
	hit := second.Nodes[0]
	for _, selection := range []string{"", "&peer=one&peer=two"} {
		focus := query("tree?parent=" + hit.Path[2].ID + "&focus=" + hit.ID + selection)
		if len(focus.Nodes) != 1 || focus.Nodes[0].Name != "Mixed.2100" {
			t.Fatal("expected one direct hit", len(focus.Nodes))
		}
	}
	if n := query("tree?diff_only=true").Nodes[0]; n.Changed != 2 || n.Missing != 2 || n.Different != 1 {
		t.Fatal(n)
	}
	if n := query("tree?peer=three&peer=four").Nodes[0]; n.Changed != 1 || n.Total != 2 || n.Different != 0 {
		t.Fatal(n)
	}
	if n := query("tree?parent=" + hit.Path[1].ID + "&peer=one&peer=two").Nodes; len(n) != 1 || n[0].Changed != 0 || n[0].Total != 2101 {
		t.Fatal(n)
	}
	if n := query("search?q=Mixed&peer=three&peer=four").Nodes; len(n) != 0 {
		t.Fatal("children of absent table")
	}
}
