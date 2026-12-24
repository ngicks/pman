package pman

import "github.com/ngicks/pman/common/config"

// PmanConfig is an alias for config.Config. The config type and its helpers
// live in common/config so that both pman and the pmon monitor can depend on
// it; this alias keeps the pman API surface unchanged for existing callers.
type PmanConfig = config.Config

// Environment variable names, re-exported from common/config.
const (
	ENV_PMAN_DATA_DIR        = config.ENV_PMAN_DATA_DIR
	ENV_PMAN_RUNTIME_DIR     = config.ENV_PMAN_RUNTIME_DIR
	ENV_PMAN_TRANSIENT_STORE = config.ENV_PMAN_TRANSIENT_STORE
	ENV_PMAN_PMON_PATH       = config.ENV_PMAN_PMON_PATH
	ENV_PMAN_CMD_DATA_DIR    = config.ENV_PMAN_CMD_DATA_DIR
	ENV_PMAN_CMD_ID          = config.ENV_PMAN_CMD_ID
	ENV_PMAN_CMD_NAME        = config.ENV_PMAN_CMD_NAME
	ENV_PMAN_CONF            = config.ENV_PMAN_CONF
	ENV_PMAN_HOOK_EVENT      = config.ENV_PMAN_HOOK_EVENT
	ENV_PMAN_HOOK_TITLE      = config.ENV_PMAN_HOOK_TITLE
	ENV_PMAN_HOOK_BODY       = config.ENV_PMAN_HOOK_BODY
	ENV_PMAN_MAIN_PID        = config.ENV_PMAN_MAIN_PID
)

// ComposeConfigDir is re-exported from pman/config; see
// config.ComposeConfigDir.
var ComposeConfigDir = config.ComposeConfigDir
