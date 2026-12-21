package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"time"

	"ai-eino-interview-agent/internal/config"
	"github.com/milvus-io/milvus-sdk-go/v2/client"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "rotation_failed")
		os.Exit(1)
	}
	fmt.Println("ROTATED milvus_root_credential=true")
}

func run() error {
	root := `D:\Liuhongyu\others\miashiba\deploy-opt123-20261219`
	newPassword := os.Getenv("OPT123_NEW_MILVUS_ROOT_PASSWORD")
	if len(newPassword) < 32 {
		return fmt.Errorf("new credential unavailable")
	}
	cfg, err := config.LoadConfig(root + `\opt123-candidate\backend\config.yaml`)
	if err != nil || cfg.Optimization02.Local == nil {
		return fmt.Errorf("configuration unavailable")
	}
	secretsPath := root + `\runtime\secrets\opt123-secrets.json`
	raw, err := os.ReadFile(secretsPath)
	if err != nil {
		return err
	}
	values := map[string]any{}
	if err := json.Unmarshal(raw, &values); err != nil {
		return err
	}
	oldPassword, _ := values["milvus_root_password"].(string)
	if oldPassword == "" {
		return fmt.Errorf("old credential unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	c, err := client.NewClient(ctx, client.Config{
		Address:  cfg.Optimization02.Local.MilvusAddress,
		Username: "root",
		Password: oldPassword,
	})
	if err != nil {
		return err
	}
	defer c.Close()
	if err := c.UpdateCredential(ctx, "root", oldPassword, newPassword); err != nil {
		return err
	}
	values["milvus_root_password"] = newPassword
	encoded, err := json.MarshalIndent(values, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(secretsPath, append(encoded, '\n'), 0o600); err != nil {
		return err
	}
	configPath := root + `\runtime\milvus\milvus-opt123.yaml`
	configRaw, err := os.ReadFile(configPath)
	if err != nil {
		return err
	}
	pattern := regexp.MustCompile(`(?m)^(\s*defaultRootPassword:\s*).*$`)
	if !pattern.Match(configRaw) {
		return fmt.Errorf("root password configuration line missing")
	}
	updated := pattern.ReplaceAllString(string(configRaw), "${1}"+strconv.Quote(newPassword))
	return os.WriteFile(configPath, []byte(updated), 0o600)
}
