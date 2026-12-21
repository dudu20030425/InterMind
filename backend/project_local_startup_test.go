package main

import (
	"errors"
	"strings"
	"testing"

	"ai-eino-interview-agent/internal/config"
	p "ai-eino-interview-agent/internal/domain/project"
)

func TestLocalProjectStartupRequiresSeparateServices(t *testing.T) {
	actual, err := preflightLocalProjects(&config.Config{}, "")
	if actual != nil || err != nil {
		t.Fatal("disabled config opened the private runtime")
	}
	fresh := func() *config.Config {
		return &config.Config{
			Host: "127.0.0.1", Port: 23002,
			Database: config.DatabaseConfig{DSN: "opt123_worker:placeholder@tcp(127.0.0.1:23306)/interview_opt123_local_test?parseTime=true&loc=UTC"},
			Redis:    config.RedisConfig{Addr: "127.0.0.1:26379", Password: "placeholder"},
			Optimization02: config.Optimization02Config{Enabled: true, Local: &config.Optimization02Local{
				Schema: "interview_opt123_local_test", MilvusAddress: "127.0.0.1:19530",
				MilvusUser: "opt123_worker", MilvusDB: "opt123_private", Collection: "private_code_test",
				Target: "test-private", OllamaAddress: "127.0.0.1:11434", Model: "code-model:verified", Digest: strings.Repeat("a", 64),
				Dimension: 768, MaxInputBytes: 4096, MaxBatchBytes: 4096, BatchSize: 1,
			}},
		}
	}
	if actual, err := preflightLocalProjects(fresh(), "placeholder"); actual == nil || err != nil {
		t.Fatalf("valid configuration: %v", err)
	}
	for _, tc := range []struct {
		name string
		edit func(*config.Config)
	}{
		{"missing", func(c *config.Config) { c.Optimization02.Local = nil }},
		{"baseline MySQL", func(c *config.Config) { c.Database.DSN = strings.ReplaceAll(c.Database.DSN, "23306", "13316") }},
		{"baseline Redis", func(c *config.Config) { c.Redis.Addr = "127.0.0.1:16389" }},
		{"external model", func(c *config.Config) { c.Optimization02.Local.OllamaAddress = "192.0.2.1:11434" }},
		{"public app", func(c *config.Config) { c.Host = "0.0.0.0" }},
		{"shared port", func(c *config.Config) { c.Optimization02.Local.MilvusAddress = c.Redis.Addr }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := fresh()
			tc.edit(cfg)
			if actual, err := preflightLocalProjects(cfg, "placeholder"); actual != nil || !errors.Is(err, p.ErrProductionIndexDisabled) {
				t.Fatalf("unsafe startup accepted: %v", err)
			}
		})
	}
}
