package config

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

const minTokenLength = 32

type Config struct {
	PluginAddr     string
	MCPAddr        string
	PluginToken    string
	MCPToken       string
	DataDir        string
	FilesDir       string
	HermesBin      string
	NotifyTarget   string
	CommandTimeout time.Duration
	LogLevel       string
}

func Load(args []string) (Config, error) {
	defaultDataDir := "./data"
	if home, err := os.UserHomeDir(); err == nil {
		defaultDataDir = filepath.Join(home, ".hermes-bridge")
	}

	notifyTarget, ok := os.LookupEnv("HERMES_BRIDGE_NOTIFY_TARGET")
	if !ok {
		notifyTarget = "telegram"
	}

	var cfg Config
	fs := flag.NewFlagSet("hermes-bridge", flag.ContinueOnError)
	fs.StringVar(&cfg.PluginAddr, "plugin-addr", envOr("HERMES_BRIDGE_PLUGIN_ADDR", "127.0.0.1:8486"), "listen address of the plugin API, the one published through the tunnel (env HERMES_BRIDGE_PLUGIN_ADDR)")
	fs.StringVar(&cfg.MCPAddr, "mcp-addr", envOr("HERMES_BRIDGE_MCP_ADDR", "127.0.0.1:8487"), "listen address of the MCP server; never publish it (env HERMES_BRIDGE_MCP_ADDR)")
	fs.StringVar(&cfg.PluginToken, "plugin-token", os.Getenv("HERMES_BRIDGE_PLUGIN_TOKEN"), "bearer token of the plugin API, at least 32 characters (env HERMES_BRIDGE_PLUGIN_TOKEN)")
	fs.StringVar(&cfg.MCPToken, "mcp-token", os.Getenv("HERMES_BRIDGE_MCP_TOKEN"), "bearer token of the MCP server, at least 32 characters (env HERMES_BRIDGE_MCP_TOKEN)")
	fs.StringVar(&cfg.DataDir, "data-dir", envOr("HERMES_BRIDGE_DATA_DIR", defaultDataDir), "directory for job records (env HERMES_BRIDGE_DATA_DIR)")
	fs.StringVar(&cfg.FilesDir, "files-dir", os.Getenv("HERMES_BRIDGE_FILES_DIR"), "directory for uploaded files; default <data-dir>/files (env HERMES_BRIDGE_FILES_DIR)")
	fs.StringVar(&cfg.HermesBin, "hermes-bin", envOr("HERMES_BRIDGE_HERMES_BIN", "hermes"), "program run for notifications (env HERMES_BRIDGE_HERMES_BIN)")
	fs.StringVar(&cfg.NotifyTarget, "notify-target", notifyTarget, "`hermes send --to` target; empty disables notifications (env HERMES_BRIDGE_NOTIFY_TARGET)")
	commandTimeout := fs.String("command-timeout", envOr("HERMES_BRIDGE_COMMAND_TIMEOUT", "25s"), "how long a forwarded tool call waits for the Mac's answer (env HERMES_BRIDGE_COMMAND_TIMEOUT)")
	fs.StringVar(&cfg.LogLevel, "log-level", envOr("HERMES_BRIDGE_LOG_LEVEL", "info"), "log level: debug, info, warn, error (env HERMES_BRIDGE_LOG_LEVEL)")
	if err := fs.Parse(args); err != nil {
		return Config{}, err
	}

	var err error
	if cfg.CommandTimeout, err = time.ParseDuration(*commandTimeout); err != nil || cfg.CommandTimeout <= 0 {
		return Config{}, fmt.Errorf("invalid -command-timeout %q: use a positive duration such as 25s", *commandTimeout)
	}
	if cfg.DataDir == "" {
		return Config{}, errors.New("-data-dir must not be empty")
	}

	if cfg.DataDir, err = filepath.Abs(cfg.DataDir); err != nil {
		return Config{}, fmt.Errorf("invalid -data-dir: %w", err)
	}
	if cfg.FilesDir == "" {
		cfg.FilesDir = filepath.Join(cfg.DataDir, "files")
	}
	if cfg.FilesDir, err = filepath.Abs(cfg.FilesDir); err != nil {
		return Config{}, fmt.Errorf("invalid -files-dir: %w", err)
	}
	if len(cfg.PluginToken) < minTokenLength {
		return Config{}, fmt.Errorf("-plugin-token (HERMES_BRIDGE_PLUGIN_TOKEN) is required and must have at least %d characters", minTokenLength)
	}
	if len(cfg.MCPToken) < minTokenLength {
		return Config{}, fmt.Errorf("-mcp-token (HERMES_BRIDGE_MCP_TOKEN) is required and must have at least %d characters", minTokenLength)
	}
	return cfg, nil
}

func envOr(key, fallback string) string {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		return v
	}
	return fallback
}
