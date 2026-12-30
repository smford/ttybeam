package tv

import (
	"encoding/json"
	"os"
	"path/filepath"
)

// AppConfig stores user-configurable defaults in config.json.
type AppConfig struct {
	Bind                   string `json:"bind,omitempty"`
	Port                   int    `json:"port"`
	BufferKB               int    `json:"buffer_kb"`
	TVAuto                 bool   `json:"tv_auto"`
	TVIP                   string `json:"tv_ip,omitempty"`
	TVMode                 string `json:"tv_mode"`
	TVKeepAwake            bool   `json:"tv_keep_awake"`
	TVKeepAwakeIntervalSec int    `json:"tv_keep_awake_interval_sec"`
	TVCloseOnExit          bool   `json:"tv_close_on_exit"`
}

// DefaultAppConfig returns sensible defaults for ttybeam.
func DefaultAppConfig() AppConfig {
	return AppConfig{
		Port:                   8080,
		BufferKB:               512,
		TVMode:                 "image",
		TVKeepAwake:            true,
		TVKeepAwakeIntervalSec: 15,
		TVCloseOnExit:          true,
	}
}

// LoadOrCreateAppConfig loads config.json from dir, or writes DefaultAppConfig()
// if config.json does not exist yet.
func LoadOrCreateAppConfig(dir string) AppConfig {
	cfg := DefaultAppConfig()
	if dir == "" {
		return cfg
	}
	path := filepath.Join(dir, "config.json")
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) && os.MkdirAll(dir, 0o700) == nil {
			if encoded, merr := json.MarshalIndent(cfg, "", "  "); merr == nil {
				_ = os.WriteFile(path, encoded, 0o600)
			}
		}
		return cfg
	}
	_ = json.Unmarshal(data, &cfg)
	if cfg.TVMode == "" {
		cfg.TVMode = "image"
	}
	if cfg.TVKeepAwakeIntervalSec <= 0 {
		cfg.TVKeepAwakeIntervalSec = 15
	}
	if cfg.BufferKB <= 0 {
		cfg.BufferKB = 512
	}
	return cfg
}
