package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/RainYuGG/schema-comparison/internal/collector"
	"github.com/RainYuGG/schema-comparison/internal/config"
	"github.com/RainYuGG/schema-comparison/internal/explorer"
)

const usage = "schema-comparison {validate|run|cleanup|serve} [--config config.yaml] [--group NAME] [--listen 127.0.0.1:8080]"

func Execute(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	cmd := args[0]
	switch cmd {
	case "validate", "run", "cleanup", "serve":
	case "--help", "-h", "help":
		fmt.Println(usage)
		return nil
	default:
		return errors.New(usage)
	}
	f := flag.NewFlagSet(cmd, flag.ContinueOnError)
	f.SetOutput(io.Discard)
	file := f.String("config", "config.yaml", "configuration file")
	group := f.String("group", "", "only this peer group")
	listen := "127.0.0.1:8080"
	if cmd == "serve" {
		f.StringVar(&listen, "listen", listen, "Explorer HTTP address")
	}
	if err := f.Parse(args[1:]); err != nil || f.NArg() != 0 || ((cmd == "cleanup" || cmd == "serve") && *group != "") {
		return errors.New(usage)
	}
	cfg, err := config.Load(*file)
	if err != nil {
		return err
	}
	if cmd == "serve" {
		return explorer.Serve(ctx, cfg, listen)
	}
	if *group != "" {
		found := false
		for _, g := range cfg.Groups {
			if g.Name == *group {
				cfg.Groups = []config.Group{g}
				found = true
				break
			}
		}
		if !found {
			return errors.New("unknown peer group")
		}
	}
	if cmd != "cleanup" {
		for _, g := range cfg.Groups {
			seen := make(map[string]string)
			for _, p := range g.Databases {
				dsn := os.Getenv(p.DSNEnv)
				if dsn == "" {
					continue
				} // Record missing credentials as a failed peer on run.
				if prior, ok := seen[dsn]; ok {
					return fmt.Errorf("duplicate Oracle DSN in %s for %s and %s", g.Name, prior, p.Name)
				}
				seen[dsn] = p.Name
			}
		}
	}
	return collector.Run(ctx, cfg, cmd)
}
