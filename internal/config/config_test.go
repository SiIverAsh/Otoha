package config

import (
	"os"
	"testing"
)

func TestUpdateFailedSaveRetainsActiveSettings(t *testing.T) {
	cfg := Default(t.TempDir())
	cfg.AsmrOneBaseURLs = []string{"https://original.example"}
	if err := os.Mkdir(cfg.ConfigFilePath(), 0o700); err != nil {
		t.Fatal(err)
	}
	err := cfg.Update(func(next *Config) {
		next.AsmrOneBaseURLs[0] = "https://invalid.example"
		next.AuthEnabled = true
	})
	if err == nil {
		t.Fatal("expected save failure with a directory at config.json")
	}
	snapshot := cfg.Snapshot()
	if snapshot.AuthEnabled || snapshot.AsmrOneBaseURLs[0] != "https://original.example" {
		t.Fatalf("changed active settings despite failed save: auth=%v mirror=%v",
			snapshot.AuthEnabled, snapshot.AsmrOneBaseURLs)
	}
}
