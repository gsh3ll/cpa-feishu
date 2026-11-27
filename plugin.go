package main

import (
	"encoding/json"
	"net/url"
	"strings"
	"sync/atomic"
)

type configField struct {
	Name        string
	Type        string
	Default     any      `json:",omitempty"`
	EnumValues  []string `json:",omitempty"`
	Description string
}

type pluginMetadata struct {
	Name             string
	Version          string
	Author           string
	GitHubRepository string
	Logo             string
	ConfigFields     []configField
}

type pluginCapabilities struct {
	UsagePlugin   bool `json:"usage_plugin"`
	ManagementAPI bool `json:"management_api"`
}

type registrationResponse struct {
	SchemaVersion uint32             `json:"schema_version"`
	Metadata      pluginMetadata     `json:"metadata"`
	Capabilities  pluginCapabilities `json:"capabilities"`
}

func unmarshalJSON(raw []byte, target any) error {
	return json.Unmarshal(raw, target)
}

var currentLogLevel atomic.Value

func init() {
	currentLogLevel.Store("info")
}

func setLogLevel(level string) {
	currentLogLevel.Store(level)
}

func logRank(level string) int {
	switch level {
	case "debug":
		return 0
	case "info":
		return 1
	case "warn":
		return 2
	case "error":
		return 3
	default:
		return 1
	}
}

func logAt(level, message string, fields map[string]any) {
	current, _ := currentLogLevel.Load().(string)
	if logRank(level) < logRank(current) {
		return
	}
	payload := map[string]any{"level": level, "message": message}
	if len(fields) > 0 {
		payload["fields"] = fields
	}
	if _, err := callHost("host.log", payload); err != nil {
		return
	}
}

func logDebug(message string, fields map[string]any) { logAt("debug", message, fields) }
func logInfo(message string, fields map[string]any)  { logAt("info", message, fields) }
func logWarn(message string, fields map[string]any)  { logAt("warn", message, fields) }
func logError(message string, fields map[string]any) { logAt("error", message, fields) }

func maskWebhook(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Host == "" {
		return "configured"
	}
	path := parsed.EscapedPath()
	segments := strings.Split(strings.Trim(path, "/"), "/")
	if len(segments) == 0 {
		return parsed.Scheme + "://" + parsed.Host
	}
	last := segments[len(segments)-1]
	if len(last) > 4 {
		last = "****" + last[len(last)-4:]
	} else {
		last = "****"
	}
	segments[len(segments)-1] = last
	masked := strings.Join(segments, "/")
	if strings.HasPrefix(path, "/") {
		masked = "/" + masked
	}
	result := parsed.Scheme + "://" + parsed.Host + masked
	if parsed.RawQuery != "" {
		result += "?" + parsed.RawQuery
	}
	return result
}
