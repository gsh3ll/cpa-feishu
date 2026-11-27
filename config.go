package main

import (
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

const (
	pluginID      = "cpa-feishu"
	pluginName    = "CLIProxyAPI 飞书通知"
	pluginVersion = "0.1.0"
	pluginAuthor  = "gsh3ll"
	pluginRepo    = "https://github.com/gsh3ll/cpa-feishu"

	dateLayout  = "2006-01-02"
	clockLayout = "15:04"
)

// DailyReportConfig controls the scheduled usage summary.
type DailyReportConfig struct {
	Enabled     *bool  `yaml:"enabled"`
	Time        string `yaml:"time"`
	Timezone    string `yaml:"timezone"`
	ReportFor   string `yaml:"report_for"`
	ReportEmpty bool   `yaml:"report_empty"`
	TopN        int    `yaml:"top_n"`
}

// AlertsConfig controls anomaly notifications.
type AlertsConfig struct {
	Enabled            *bool  `yaml:"enabled"`
	AuthAnomalies      *bool  `yaml:"auth_anomalies"`
	AuthCooling        *bool  `yaml:"auth_cooling"`
	RequestFailures    *bool  `yaml:"request_failures"`
	AuthRecovery       *bool  `yaml:"auth_recovery"`
	NotifyExisting     *bool  `yaml:"notify_existing"`
	AuthCheckInterval  string `yaml:"auth_check_interval"`
	FailureThreshold   int    `yaml:"failure_threshold"`
	FailureWindow      string `yaml:"failure_window"`
	Cooldown           string `yaml:"cooldown"`
	StatusCodes        []int  `yaml:"status_codes"`
	IncludeFailureBody bool   `yaml:"include_failure_body"`
}

// Config is the plugin-owned slice of plugins.configs.cpa-feishu.
type Config struct {
	Webhook       string            `yaml:"webhook"`
	Secret        string            `yaml:"secret"`
	StateFile     string            `yaml:"state_file"`
	RetentionDays int               `yaml:"retention_days"`
	LogLevel      string            `yaml:"log_level"`
	Daily         DailyReportConfig `yaml:"daily_report"`
	Alerts        AlertsConfig      `yaml:"alerts"`

	// Derived values, populated by normalize.
	location      *time.Location
	dailyHour     int
	dailyMinute   int
	authInterval  time.Duration
	failureWindow time.Duration
	cooldown      time.Duration
}

func boolPtr(v bool) *bool { return &v }

func defaultConfig() Config {
	return Config{
		StateFile:     "cpa-feishu-state.json",
		RetentionDays: 14,
		LogLevel:      "info",
		Daily: DailyReportConfig{
			Enabled:   boolPtr(true),
			Time:      "09:00",
			Timezone:  "Asia/Shanghai",
			ReportFor: "yesterday",
			TopN:      5,
		},
		Alerts: AlertsConfig{
			Enabled:            boolPtr(true),
			AuthAnomalies:      boolPtr(true),
			AuthCooling:        boolPtr(false),
			RequestFailures:    boolPtr(true),
			AuthRecovery:       boolPtr(true),
			NotifyExisting:     boolPtr(true),
			AuthCheckInterval:  "5m",
			FailureThreshold:   3,
			FailureWindow:      "15m",
			Cooldown:           "30m",
			StatusCodes:        []int{401, 403, 429, 500, 502, 503, 504},
			IncludeFailureBody: true,
		},
	}
}

func parseConfig(raw []byte) (Config, error) {
	cfg := defaultConfig()
	if len(strings.TrimSpace(string(raw))) > 0 {
		if err := yaml.Unmarshal(raw, &cfg); err != nil {
			return cfg, err
		}
	}
	cfg.normalize()
	return cfg, nil
}

func (c *Config) normalize() {
	c.Webhook = strings.TrimSpace(c.Webhook)
	c.Secret = strings.TrimSpace(c.Secret)
	c.StateFile = strings.TrimSpace(c.StateFile)
	if c.StateFile == "" {
		c.StateFile = "cpa-feishu-state.json"
	}
	c.LogLevel = strings.ToLower(strings.TrimSpace(c.LogLevel))
	switch c.LogLevel {
	case "debug", "info", "warn", "error":
	default:
		c.LogLevel = "info"
	}
	if c.RetentionDays <= 0 || c.RetentionDays > 365 {
		c.RetentionDays = 14
	}

	loc, err := time.LoadLocation(strings.TrimSpace(c.Daily.Timezone))
	if err != nil || loc == nil {
		loc, err = time.LoadLocation("Asia/Shanghai")
	}
	if err != nil || loc == nil {
		loc = time.Local
	}
	c.location = loc

	hour, minute := 9, 0
	if parsed, err := time.Parse(clockLayout, strings.TrimSpace(c.Daily.Time)); err == nil {
		hour, minute = parsed.Hour(), parsed.Minute()
	}
	c.dailyHour, c.dailyMinute = hour, minute

	switch strings.ToLower(strings.TrimSpace(c.Daily.ReportFor)) {
	case "today":
		c.Daily.ReportFor = "today"
	default:
		c.Daily.ReportFor = "yesterday"
	}
	if c.Daily.TopN <= 0 || c.Daily.TopN > 20 {
		c.Daily.TopN = 5
	}

	c.authInterval = parseDurationOr(c.Alerts.AuthCheckInterval, 5*time.Minute)
	c.failureWindow = parseDurationOr(c.Alerts.FailureWindow, 15*time.Minute)
	c.cooldown = parseDurationOr(c.Alerts.Cooldown, 30*time.Minute)
	if c.Alerts.FailureThreshold <= 0 {
		c.Alerts.FailureThreshold = 3
	}
	c.Alerts.StatusCodes = normalizeStatusCodes(c.Alerts.StatusCodes)
}

func parseDurationOr(raw string, fallback time.Duration) time.Duration {
	if d, err := time.ParseDuration(strings.TrimSpace(raw)); err == nil && d > 0 {
		return d
	}
	return fallback
}

func normalizeStatusCodes(in []int) []int {
	if len(in) == 0 {
		return []int{401, 403, 429, 500, 502, 503, 504}
	}
	seen := make(map[int]bool, len(in))
	out := make([]int, 0, len(in))
	for _, code := range in {
		if code < 100 || code > 599 || seen[code] {
			continue
		}
		seen[code] = true
		out = append(out, code)
	}
	if len(out) == 0 {
		return []int{401, 403, 429, 500, 502, 503, 504}
	}
	return out
}

func (c Config) dailyEnabled() bool { return c.Daily.Enabled == nil || *c.Daily.Enabled }

func (c Config) alertsEnabled() bool { return c.Alerts.Enabled == nil || *c.Alerts.Enabled }

func (c Config) authAnomaliesEnabled() bool {
	return c.alertsEnabled() && (c.Alerts.AuthAnomalies == nil || *c.Alerts.AuthAnomalies)
}

func (c Config) requestFailuresEnabled() bool {
	return c.alertsEnabled() && (c.Alerts.RequestFailures == nil || *c.Alerts.RequestFailures)
}

func (c Config) authCoolingEnabled() bool {
	return c.alertsEnabled() && c.Alerts.AuthCooling != nil && *c.Alerts.AuthCooling
}

func (c Config) authRecoveryEnabled() bool {
	return c.alertsEnabled() && (c.Alerts.AuthRecovery == nil || *c.Alerts.AuthRecovery)
}

func (c Config) notifyExisting() bool {
	return c.Alerts.NotifyExisting == nil || *c.Alerts.NotifyExisting
}

func (c Config) statusAlerts(code int) bool {
	for _, candidate := range c.Alerts.StatusCodes {
		if candidate == code {
			return true
		}
	}
	return false
}

func configFields() []configField {
	return []configField{
		{Name: "webhook", Type: "string", Description: "飞书自定义机器人 Webhook 地址。"},
		{Name: "secret", Type: "string", Description: "飞书机器人签名校验密钥，未开启签名时留空。"},
		{Name: "state_file", Type: "string", Default: "cpa-feishu-state.json", Description: "用量与告警状态的持久化文件路径。"},
		{Name: "retention_days", Type: "integer", Default: 14, Description: "本地保留的用量天数。"},
		{Name: "daily_report.enabled", Type: "boolean", Default: true, Description: "是否启用每日用量推送。"},
		{Name: "daily_report.time", Type: "string", Default: "09:00", Description: "每日推送时间，HH:MM。"},
		{Name: "daily_report.timezone", Type: "string", Default: "Asia/Shanghai", Description: "推送时间使用的时区。"},
		{Name: "daily_report.report_for", Type: "enum", Default: "yesterday", EnumValues: []string{"yesterday", "today"}, Description: "日报统计昨天还是今天的数据。"},
		{Name: "daily_report.report_empty", Type: "boolean", Default: false, Description: "没有请求时是否也发送空日报。"},
		{Name: "daily_report.top_n", Type: "integer", Default: 5, Description: "日报中展示的模型/凭证排行数量。"},
		{Name: "alerts.enabled", Type: "boolean", Default: true, Description: "是否启用异常推送。"},
		{Name: "alerts.auth_anomalies", Type: "boolean", Default: true, Description: "凭证被禁用、不可用或状态异常时推送。"},
		{Name: "alerts.auth_cooling", Type: "boolean", Default: false, Description: "凭证进入冷却/重试等待时也推送。"},
		{Name: "alerts.request_failures", Type: "boolean", Default: true, Description: "同一凭证/模型连续失败时推送。"},
		{Name: "alerts.auth_recovery", Type: "boolean", Default: true, Description: "凭证恢复时推送恢复通知。"},
		{Name: "alerts.notify_existing", Type: "boolean", Default: true, Description: "首次巡检时是否推送已存在的异常。"},
		{Name: "alerts.auth_check_interval", Type: "string", Default: "5m", Description: "凭证巡检间隔。"},
		{Name: "alerts.failure_threshold", Type: "integer", Default: 3, Description: "连续失败多少次触发告警。"},
		{Name: "alerts.failure_window", Type: "string", Default: "15m", Description: "连续失败统计窗口。"},
		{Name: "alerts.cooldown", Type: "string", Default: "30m", Description: "同类告警的最小间隔。"},
		{Name: "alerts.status_codes", Type: "array", Description: "触发失败告警的 HTTP 状态码列表。"},
		{Name: "alerts.include_failure_body", Type: "boolean", Default: true, Description: "告警中是否附带截断后的失败响应。"},
		{Name: "log_level", Type: "enum", Default: "info", EnumValues: []string{"debug", "info", "warn", "error"}, Description: "插件日志级别。"},
	}
}
