package main

import (
	"fmt"
	"sync"
	"time"

	_ "time/tzdata"
)

type appState struct {
	mu       sync.Mutex
	cfg      Config
	state    *State
	dirty    bool
	lastSave time.Time
	started  bool
	stopCh   chan struct{}
	alertCh  chan alertEvent
	wg       sync.WaitGroup
}

var app = func() *appState {
	cfg := defaultConfig()
	cfg.normalize()
	return &appState{cfg: cfg, state: newState()}
}()

func dispatch(method string, raw []byte) ([]byte, error) {
	switch method {
	case "plugin.register":
		return registerPlugin(raw, false)
	case "plugin.reconfigure":
		return registerPlugin(raw, true)
	case "plugin.quiesce":
		return okEnvelope(map[string]any{})
	case "plugin.shutdown":
		shutdownPlugin()
		return okEnvelope(map[string]any{})
	case "usage.handle":
		if err := app.handleUsage(raw); err != nil {
			logWarn("处理用量记录失败", map[string]any{"error": err.Error()})
		}
		return okEnvelope(map[string]any{})
	case "management.register":
		return okEnvelope(managementRegistration())
	case "management.handle":
		resp := app.handleManagement(raw)
		return okEnvelope(resp)
	default:
		return nil, fmt.Errorf("unknown method: %s", method)
	}
}

type lifecycleRequest struct {
	ConfigYAML    []byte `json:"config_yaml"`
	SchemaVersion uint32 `json:"schema_version"`
}

const maxSchemaVersion uint32 = 10

func negotiateSchemaVersion(host uint32) uint32 {
	if host == 0 {
		return 1
	}
	if host > maxSchemaVersion {
		return maxSchemaVersion
	}
	return host
}

func registerPlugin(raw []byte, reconfigure bool) ([]byte, error) {
	var req lifecycleRequest
	if len(raw) > 0 {
		if err := unmarshalJSON(raw, &req); err != nil {
			return nil, fmt.Errorf("decode lifecycle request: %w", err)
		}
	}
	cfg, err := parseConfig(req.ConfigYAML)
	if err != nil {
		return nil, fmt.Errorf("parse plugin config: %w", err)
	}
	setLogLevel(cfg.LogLevel)

	app.mu.Lock()
	oldStateFile := app.cfg.StateFile
	needLoad := !reconfigure || cfg.StateFile != oldStateFile
	app.mu.Unlock()

	var loaded *State
	if needLoad {
		loaded = loadState(cfg.StateFile)
	}

	app.mu.Lock()
	app.cfg = cfg
	if loaded != nil {
		app.state = loaded
		app.lastSave = time.Time{}
	}
	app.state.ensureMaps()
	app.dirty = true
	app.startLocked()
	app.mu.Unlock()

	logInfo("飞书通知插件已配置", map[string]any{
		"webhook":      maskWebhook(cfg.Webhook),
		"daily_report": cfg.dailyEnabled(),
		"daily_time":   fmt.Sprintf("%02d:%02d", cfg.dailyHour, cfg.dailyMinute),
		"timezone":     cfg.Daily.Timezone,
		"alerts":       cfg.alertsEnabled(),
		"state_file":   cfg.StateFile,
		"reconfigure":  reconfigure,
	})

	return okEnvelope(registrationResponse{
		SchemaVersion: negotiateSchemaVersion(req.SchemaVersion),
		Metadata: pluginMetadata{
			Name:             pluginName,
			Version:          pluginVersion,
			Author:           pluginAuthor,
			GitHubRepository: pluginRepo,
			Logo:             "",
			ConfigFields:     configFields(),
		},
		Capabilities: pluginCapabilities{
			UsagePlugin:   true,
			ManagementAPI: true,
		},
	})
}

func shutdownPlugin() {
	app.mu.Lock()
	if app.started {
		close(app.stopCh)
		app.started = false
	}
	cfg := app.cfg
	app.mu.Unlock()

	app.wg.Wait()

	app.mu.Lock()
	state := cloneState(app.state)
	app.mu.Unlock()

	if state != nil {
		if err := state.save(cfg.StateFile); err != nil {
			logWarn("保存状态失败", map[string]any{"error": err.Error(), "path": cfg.StateFile})
		}
	}
	logInfo("飞书通知插件已停止", nil)
}

func (a *appState) startLocked() {
	if a.started {
		return
	}
	a.started = true
	a.stopCh = make(chan struct{})
	if a.alertCh == nil {
		a.alertCh = make(chan alertEvent, 64)
	}
	a.wg.Add(2)
	go a.loop(a.stopCh)
	go a.alertLoop(a.stopCh)
}

func (a *appState) alertLoop(stop <-chan struct{}) {
	defer a.wg.Done()
	for {
		select {
		case <-stop:
			return
		case ev := <-a.alertCh:
			a.mu.Lock()
			cfg := a.cfg
			a.mu.Unlock()
			a.sendAlert(cfg, ev)
		}
	}
}

func (a *appState) enqueueAlerts(events []alertEvent) {
	if len(events) == 0 {
		return
	}
	a.mu.Lock()
	ch := a.alertCh
	fallbackCfg := a.cfg
	a.mu.Unlock()
	if ch == nil {
		for _, ev := range events {
			go a.sendAlert(fallbackCfg, ev)
		}
		return
	}
	for _, ev := range events {
		select {
		case ch <- ev:
		default:
			logWarn("告警队列已满，丢弃一条告警", map[string]any{"kind": ev.Kind})
		}
	}
}

func (a *appState) loop(stop <-chan struct{}) {
	defer a.wg.Done()
	initial := time.NewTimer(3 * time.Second)
	ticker := time.NewTicker(15 * time.Second)
	defer initial.Stop()
	defer ticker.Stop()

	for {
		select {
		case <-stop:
			return
		case <-initial.C:
			a.tick(time.Now())
		case <-ticker.C:
			a.tick(time.Now())
		}
	}
}

func (a *appState) tick(now time.Time) {
	a.mu.Lock()
	cfg := a.cfg
	lastAuthCheck := a.state.LastAuthCheck
	a.mu.Unlock()

	if cfg.Webhook == "" {
		if cfg.dailyEnabled() || cfg.alertsEnabled() {
			a.logOnceNoWebhook()
		}
	} else if cfg.dailyEnabled() {
		a.maybeSendDailyReport(cfg, now)
	}

	if cfg.alertsEnabled() {
		if cfg.authAnomaliesEnabled() && now.Sub(lastAuthCheck) >= cfg.authInterval {
			a.checkAuth(cfg, now, false)
		}
	}

	a.mu.Lock()
	a.pruneStreaks(cfg, now)
	a.state.prune(cfg.RetentionDays, now.In(cfg.location))
	shouldSave := a.dirty && (a.lastSave.IsZero() || now.Sub(a.lastSave) >= time.Minute)
	var toSave *State
	if shouldSave {
		a.dirty = false
		a.lastSave = now
		toSave = cloneState(a.state)
	}
	a.mu.Unlock()

	if toSave != nil {
		if err := toSave.save(cfg.StateFile); err != nil {
			logWarn("保存状态失败", map[string]any{"error": err.Error(), "path": cfg.StateFile})
		}
	}
}

func (a *appState) maybeSendDailyReport(cfg Config, now time.Time) {
	local := now.In(cfg.location)
	scheduled := time.Date(local.Year(), local.Month(), local.Day(), cfg.dailyHour, cfg.dailyMinute, 0, 0, cfg.location)
	if local.Before(scheduled) {
		return
	}

	target := local.Format(dateLayout)
	if cfg.Daily.ReportFor == "yesterday" {
		target = local.AddDate(0, 0, -1).Format(dateLayout)
	}

	a.mu.Lock()
	if a.state.LastReportDate == target {
		a.mu.Unlock()
		return
	}
	if !a.state.LastReportAttempt.IsZero() && now.Sub(a.state.LastReportAttempt) < 5*time.Minute {
		a.mu.Unlock()
		return
	}
	a.state.LastReportAttempt = now
	day := cloneDay(a.state.Days[target])
	if (day == nil || day.Total.Requests == 0) && !cfg.Daily.ReportEmpty {
		a.state.LastReportDate = target
		a.dirty = true
		a.mu.Unlock()
		logDebug("当日无用量，跳过日报", map[string]any{"date": target})
		return
	}
	labels := copyLabels(a.state.AuthLabels)
	a.dirty = true
	a.mu.Unlock()

	card := buildDailyCard(cfg, target, day, labels, now)
	if err := sendCard(cfg, card); err != nil {
		logWarn("发送每日用量失败，稍后重试", map[string]any{"date": target, "error": err.Error()})
		return
	}

	a.mu.Lock()
	a.state.LastReportDate = target
	a.dirty = true
	a.mu.Unlock()
	logInfo("每日用量已推送", map[string]any{"date": target})
}

func copyLabels(src map[string]string) map[string]string {
	out := make(map[string]string, len(src))
	for key, value := range src {
		out[key] = value
	}
	return out
}

func (a *appState) logOnceNoWebhook() {
	a.mu.Lock()
	last := a.state.AlertedAt["log:no-webhook"]
	if time.Since(last) < time.Hour {
		a.mu.Unlock()
		return
	}
	a.state.AlertedAt["log:no-webhook"] = time.Now()
	a.mu.Unlock()
	logWarn("未配置 webhook，日报和告警不会发送", nil)
}
