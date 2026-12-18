package main

import (
	"os"
	"strings"
	"testing"
	"time"
)

func TestConfig(t *testing.T) {
	c, err := loadConfig("config.example.yaml")
	if err != nil || c.Collector.QueryTimeout != 2*time.Minute || len(c.Groups) != 1 {
		t.Fatal(c, err)
	}
	example, _ := os.ReadFile("config.example.yaml")
	for from, to := range map[string]string{"DB02\n": "DB01\n", "APP_LOG": "APP", "max_concurrency: 2": "max_concurrency: -1", "query_timeout: 120s": "query_timeout: 0s", "retention_days": "retantion_days", "ORACLE_DB02_DSN": "ORACLE_DB01_DSN", "production": "prod   uction"} {
		file := t.TempDir() + "/invalid.yaml"
		if err := os.WriteFile(file, []byte(strings.ReplaceAll(string(example), from, to)), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := loadConfig(file); err == nil {
			t.Errorf("accepted %s=%q", from, to)
		}
	}
}
