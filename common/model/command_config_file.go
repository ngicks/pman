package model

import (
	"encoding/json"
	"os"
	"path/filepath"
)

// CommandConfigFileName is the fixed name of the per-command configuration
// file in the command's data directory. cmdman writes it; the monitor reads it.
const CommandConfigFileName = "config.json"

// CommandConfigPath returns the path of the configuration file in commandDir.
func CommandConfigPath(commandDir string) string {
	return filepath.Join(commandDir, CommandConfigFileName)
}

// WriteCommandConfig validates cfg and writes it to the configuration file in
// commandDir, creating the directory when it is missing.
func WriteCommandConfig(commandDir string, cfg *CommandConfig) error {
	if err := cfg.Validate(); err != nil {
		return err
	}
	if err := os.MkdirAll(commandDir, 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(CommandConfigPath(commandDir), data, 0o644)
}

// ReadCommandConfig reads the configuration file in commandDir, fills the
// defaults of fields older files lack and validates the result. A missing file
// yields an error that satisfies errors.Is(err, fs.ErrNotExist).
func ReadCommandConfig(commandDir string) (*CommandConfig, error) {
	data, err := os.ReadFile(CommandConfigPath(commandDir))
	if err != nil {
		return nil, err
	}
	var cfg CommandConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, err
	}
	cfg.BackfillDefaults()
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return &cfg, nil
}
