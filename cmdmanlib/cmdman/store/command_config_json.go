package store

import (
	"github.com/ngicks/cmdman/common/model"
)

// CommandConfigPath is [model.CommandConfigPath].
func CommandConfigPath(commandDir string) string {
	return model.CommandConfigPath(commandDir)
}

// WriteCommandConfig is [model.WriteCommandConfig].
func WriteCommandConfig(commandDir string, cfg *model.CommandConfig) error {
	return model.WriteCommandConfig(commandDir, cfg)
}

// ReadCommandConfig is [model.ReadCommandConfig].
func ReadCommandConfig(commandDir string) (*model.CommandConfig, error) {
	return model.ReadCommandConfig(commandDir)
}
