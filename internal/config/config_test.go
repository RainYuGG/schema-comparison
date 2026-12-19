package config

import (
	"os"
	"strings"
	"testing"
	"time"
)

func TestConfig(t *testing.T) {
	c, err := Load("../../config.example.yaml")
	if err != nil || c.Collector.QueryTimeout != 2*time.Minute || len(c.Groups) != 1 {
		t.Fatal(c, err)
	}
	example, _ := os.ReadFile("../../config.example.yaml")
	for from, to := range map[string]string{"DB02\n": "DB01\n", "APP_LOG": "APP", "max_concurrency: 2": "max_concurrency: -1", "query_timeout: 120s": "query_timeout: 0s", "retention_days": "retantion_days", "ORACLE_DB02_DSN": "ORACLE_DB01_DSN", "production": "prod   uction"} {
		file := t.TempDir() + "/invalid.yaml"
		if err := os.WriteFile(file, []byte(strings.ReplaceAll(string(example), from, to)), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(file); err == nil {
			t.Errorf("accepted %s=%q", from, to)
		}
	}
}

func TestFleetOwners(t *testing.T) {
	c, err := Load("../../config.fleet.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	g := c.Groups[0]
	for i, want := range []string{"F12SAR", "F18SAR", "SAR", "F17SAR"} {
		p := g.Databases[i]
		if p.PhysicalOwner("SAR") != want || p.PhysicalOwner("CIM") != "CIM" {
			t.Fatal(p)
		}
	}
	data, _ := os.ReadFile("../../config.fleet.example.yaml")
	for _, bad := range []string{"TYPO: F12SAR", "SAR: CIM", "SAR: PUBLIC", "SAR: ''"} {
		file := t.TempDir() + "/bad.yaml"
		if err := os.WriteFile(file, []byte(strings.Replace(string(data), "SAR: F12SAR", bad, 1)), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(file); err == nil {
			t.Fatal("accepted", bad)
		}
	}
}
