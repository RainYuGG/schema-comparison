package explorer

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"time"

	"github.com/RainYuGG/schema-comparison/internal/config"
	"github.com/RainYuGG/schema-comparison/internal/dbconn"
	"github.com/RainYuGG/schema-comparison/web"
)

func Serve(ctx context.Context, c config.Config, addr string) error {
	c.Report.DSNEnv = "EXPLORER_DSN"
	db, err := dbconn.OpenReport(ctx, c)
	if err != nil {
		return err
	}
	defer db.Close()
	for _, view := range []string{"explorer_groups", "explorer_nodes", "explorer_peers", "explorer_members", "explorer_definitions", "report_summary", "report_health"} {
		rows, err := db.QueryContext(ctx, "SELECT * FROM "+view+" LIMIT 0")
		if err != nil {
			return errors.New("check deploy/explorer-grants.sql and migrations 001 and 002")
		}
		rows.Close()
	}
	root, err := web.Files()
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: webHandler(db, root), Addr: addr, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 45 * time.Second, IdleTimeout: 60 * time.Second}
	stop := context.AfterFunc(ctx, func() {
		timeout, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		srv.Shutdown(timeout)
	})
	defer stop()
	slog.Info("serving schema explorer", "address", addr)
	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func webHandler(db *sql.DB, root fs.FS) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /api/", API(db))
	mux.Handle("GET /", http.FileServerFS(root))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; worker-src 'self' blob:; object-src 'none'; base-uri 'none'")
		mux.ServeHTTP(w, r)
	})
}
