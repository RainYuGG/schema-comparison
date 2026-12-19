package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

type Config struct {
	Collector struct {
		MaxConcurrency int           `yaml:"max_concurrency"`
		QueryTimeout   time.Duration `yaml:"query_timeout"`
		RetentionDays  int           `yaml:"retention_days"`
	} `yaml:"collector"`
	Report struct {
		DSNEnv string `yaml:"dsn_env"`
	} `yaml:"report"`
	Groups []Group `yaml:"groups"`
}
type Group struct {
	Name      string   `yaml:"name"`
	Owners    []string `yaml:"owners"`
	Databases []Target `yaml:"databases"`
}
type Target struct {
	Name     string            `yaml:"name"`
	DSNEnv   string            `yaml:"dsn_env"`
	OwnerMap map[string]string `yaml:"owner_map"`
}

var label = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,64}$`)
var envName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func (p Target) physicalOwner(logical string) string {
	if actual, ok := p.OwnerMap[logical]; ok {
		return actual
	}
	return logical
}

func validOwner(s string) bool {
	return strings.TrimSpace(s) != "" && len(s) <= 128 && s != "PUBLIC"
}

func loadConfig(path string) (Config, error) {
	var c Config
	c.Collector.MaxConcurrency = 2
	c.Collector.QueryTimeout = 120 * time.Second
	c.Collector.RetentionDays = 90
	f, err := os.Open(path)
	if err != nil {
		return c, err
	}
	defer f.Close()
	d := yaml.NewDecoder(f)
	d.KnownFields(true)
	if err := d.Decode(&c); err != nil {
		return c, fmt.Errorf("invalid YAML configuration: %w", err)
	}
	if d.Decode(new(any)) != io.EOF {
		return c, errors.New("expected one YAML document")
	}
	if c.Collector.MaxConcurrency < 1 || c.Collector.QueryTimeout <= 0 || c.Collector.RetentionDays < 1 {
		return c, errors.New("collector limits must be positive")
	}
	if !envName.MatchString(c.Report.DSNEnv) || len(c.Groups) == 0 {
		return c, errors.New("report.dsn_env and groups are required")
	}
	groups := map[string]bool{}
	for _, g := range c.Groups {
		if !label.MatchString(g.Name) || groups[g.Name] || len(g.Owners) == 0 || len(g.Databases) < 2 {
			return c, fmt.Errorf("invalid or duplicate group %q (need owners and at least two databases)", g.Name)
		}
		groups[g.Name] = true
		owners := map[string]bool{}
		for _, s := range g.Owners {
			if !validOwner(s) || owners[s] {
				return c, fmt.Errorf("invalid or duplicate owner %q in %s", s, g.Name)
			}
			owners[s] = true
		}
		peers, envs := map[string]bool{}, map[string]bool{}
		for _, p := range g.Databases {
			if !label.MatchString(p.Name) || peers[p.Name] || !envName.MatchString(p.DSNEnv) || envs[p.DSNEnv] || p.DSNEnv == c.Report.DSNEnv {
				return c, fmt.Errorf("invalid or duplicate peer or DSN reference in %s", g.Name)
			}
			for logical := range p.OwnerMap {
				if !owners[logical] {
					return c, fmt.Errorf("%s/%s: unknown logical owner %q", g.Name, p.Name, logical)
				}
			}
			used := map[string]bool{}
			for _, logical := range g.Owners {
				actual := p.physicalOwner(logical)
				if !validOwner(actual) || used[actual] {
					return c, fmt.Errorf("%s/%s: invalid or duplicate physical owner %q", g.Name, p.Name, actual)
				}
				used[actual] = true
			}
			peers[p.Name], envs[p.DSNEnv] = true, true
		}
	}
	return c, nil
}
