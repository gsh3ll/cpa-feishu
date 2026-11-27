package main

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"
)

type managementRegistrationResponse struct {
	Routes    []managementRoute `json:"Routes"`
	Resources []resourceRoute   `json:"Resources"`
}

type managementRoute struct {
	Method      string `json:"Method"`
	Path        string `json:"Path"`
	Menu        string `json:"Menu,omitempty"`
	Description string `json:"Description,omitempty"`
}

type resourceRoute struct {
	Path        string `json:"Path"`
	Menu        string `json:"Menu,omitempty"`
	Description string `json:"Description,omitempty"`
}

type managementRequest struct {
	Method  string              `json:"Method"`
	Path    string              `json:"Path"`
	Headers map[string][]string `json:"Headers"`
	Query   map[string][]string `json:"Query"`
	Body    []byte              `json:"Body"`
}

type managementResponse struct {
	StatusCode int                 `json:"StatusCode"`
	Headers    map[string][]string `json:"Headers"`
	Body       []byte              `json:"Body"`
}

func managementRegistration() managementRegistrationResponse {
	return managementRegistrationResponse{
		Routes: []managementRoute{
			{Method: "GET", Path: "/plugins/" + pluginID + "/status"},
			{Method: "GET", Path: "/plugins/" + pluginID + "/stats"},
			{Method: "POST", Path: "/plugins/" + pluginID + "/report"},
			{Method: "POST", Path: "/plugins/" + pluginID + "/test"},
			{Method: "POST", Path: "/plugins/" + pluginID + "/check-auth"},
		},
		Resources: []resourceRoute{
			{Path: "/status", Menu: "飞书通知", Description: "CLIProxyAPI 用量日报与账号异常推送面板。"},
		},
	}
}

func (a *appState) handleManagement(raw []byte) managementResponse {
	var req managementRequest
	if err := unmarshalJSON(raw, &req); err != nil {
		return jsonResponse(400, map[string]any{"ok": false, "error": "invalid request: " + err.Error()})
	}

	path := req.Path
	if strings.Contains(path, "/v0/resource/plugins/"+pluginID+"/") {
		if req.Method != "GET" {
			return jsonResponse(405, map[string]any{"ok": false, "error": "method not allowed"})
		}
		return htmlResponse(200, resourcePageHTML)
	}

	now := time.Now()
	switch {
	case req.Method == "GET" && strings.HasSuffix(path, "/plugins/"+pluginID+"/status"):
		return jsonResponse(200, a.statusSnapshot(now))
	case req.Method == "GET" && strings.HasSuffix(path, "/plugins/"+pluginID+"/stats"):
		return a.handleStats(req, now)
	case req.Method == "POST" && strings.HasSuffix(path, "/plugins/"+pluginID+"/report"):
		return a.handleReport(req, now)
	case req.Method == "POST" && strings.HasSuffix(path, "/plugins/"+pluginID+"/test"):
		return a.handleTest(now)
	case req.Method == "POST" && strings.HasSuffix(path, "/plugins/"+pluginID+"/check-auth"):
		return a.handleCheckAuth(now)
	default:
		return jsonResponse(404, map[string]any{"ok": false, "error": "route not found"})
	}
}

func queryValue(req managementRequest, key string) string {
	values := req.Query[key]
	if len(values) == 0 {
		return ""
	}
	return strings.TrimSpace(values[0])
}

func (a *appState) handleStats(req managementRequest, now time.Time) managementResponse {
	a.mu.Lock()
	cfg := a.cfg
	date := queryValue(req, "date")
	if date == "" {
		date = now.In(cfg.location).Format(dateLayout)
	}
	day := cloneDay(a.state.Days[date])
	labels := copyLabels(a.state.AuthLabels)
	a.mu.Unlock()

	if _, err := time.Parse(dateLayout, date); err != nil {
		return jsonResponse(400, map[string]any{"ok": false, "error": "date 需要 YYYY-MM-DD"})
	}

	var summary daySummary
	if day != nil {
		summary = summarize(date, day.Total)
	} else {
		summary = daySummary{Date: date}
	}
	return jsonResponse(200, map[string]any{
		"ok":      true,
		"date":    date,
		"summary": summary,
		"stats":   day,
		"labels":  labels,
	})
}

func (a *appState) handleReport(req managementRequest, now time.Time) managementResponse {
	a.mu.Lock()
	cfg := a.cfg
	date := queryValue(req, "date")
	if date == "" {
		local := now.In(cfg.location)
		date = local.AddDate(0, 0, -1).Format(dateLayout)
	}
	day := cloneDay(a.state.Days[date])
	labels := copyLabels(a.state.AuthLabels)
	a.mu.Unlock()

	if _, err := time.Parse(dateLayout, date); err != nil {
		return jsonResponse(400, map[string]any{"ok": false, "error": "date 需要 YYYY-MM-DD"})
	}

	card := buildDailyCard(cfg, date, day, labels, now)
	dryRun := queryValue(req, "dry_run")
	if dryRun == "1" || strings.EqualFold(dryRun, "true") {
		return jsonResponse(200, map[string]any{"ok": true, "sent": false, "dry_run": true, "date": date, "card": card})
	}
	if cfg.Webhook == "" {
		return jsonResponse(400, map[string]any{"ok": false, "error": "webhook 未配置"})
	}
	if err := sendCard(cfg, card); err != nil {
		return jsonResponse(502, map[string]any{"ok": false, "error": err.Error()})
	}

	requests := int64(0)
	if day != nil {
		requests = day.Total.Requests
	}
	return jsonResponse(200, map[string]any{"ok": true, "sent": true, "date": date, "requests": requests})
}

func (a *appState) handleTest(now time.Time) managementResponse {
	a.mu.Lock()
	cfg := a.cfg
	a.mu.Unlock()

	if cfg.Webhook == "" {
		return jsonResponse(400, map[string]any{"ok": false, "error": "webhook 未配置"})
	}
	card := cardWithElements("CLIProxyAPI 飞书通知测试", "turquoise", []map[string]any{
		mdDiv(fmt.Sprintf(
			"插件 **cpa-feishu %s** 已连接成功。\n**时间**：%s\n**日报**：%s %s（%s）\n**异常推送**：%s",
			pluginVersion,
			now.In(cfg.location).Format("2006-01-02 15:04:05"),
			enabledLabel(cfg.dailyEnabled()),
			fmt.Sprintf("%02d:%02d", cfg.dailyHour, cfg.dailyMinute),
			cfg.Daily.Timezone,
			enabledLabel(cfg.alertsEnabled()),
		)),
		noteElement("这是一条手动触发的测试消息。"),
	})
	if err := sendCard(cfg, card); err != nil {
		return jsonResponse(502, map[string]any{"ok": false, "error": err.Error()})
	}
	return jsonResponse(200, map[string]any{"ok": true, "sent": true})
}

func (a *appState) handleCheckAuth(now time.Time) managementResponse {
	a.mu.Lock()
	cfg := a.cfg
	a.mu.Unlock()

	events, err := a.checkAuth(cfg, now, true)
	if err != nil {
		return jsonResponse(502, map[string]any{"ok": false, "error": err.Error()})
	}
	kinds := make([]string, 0, len(events))
	for _, ev := range events {
		kinds = append(kinds, ev.Kind)
	}
	return jsonResponse(200, map[string]any{"ok": true, "alerts": len(events), "kinds": kinds})
}

func enabledLabel(enabled bool) string {
	if enabled {
		return "已启用"
	}
	return "已停用"
}

func jsonResponse(status int, value any) managementResponse {
	raw, err := json.Marshal(value)
	if err != nil {
		raw = []byte(`{"ok":false,"error":"failed to encode response"}`)
		status = 500
	}
	return managementResponse{
		StatusCode: status,
		Headers:    map[string][]string{"Content-Type": {"application/json; charset=utf-8"}},
		Body:       raw,
	}
}

func htmlResponse(status int, body string) managementResponse {
	return managementResponse{
		StatusCode: status,
		Headers:    map[string][]string{"Content-Type": {"text/html; charset=utf-8"}},
		Body:       []byte(body),
	}
}

type pluginStatusResponse struct {
	Plugin            string            `json:"plugin"`
	Version           string            `json:"version"`
	SchedulerRunning  bool              `json:"scheduler_running"`
	WebhookConfigured bool              `json:"webhook_configured"`
	Webhook           string            `json:"webhook"`
	DailyReport       dailyReportStatus `json:"daily_report"`
	Alerts            alertsStatus      `json:"alerts"`
	Today             daySummary        `json:"today"`
	TodayDate         string            `json:"today_date"`
	Days              []string          `json:"days"`
	LastReportDate    string            `json:"last_report_date,omitempty"`
	LastAuthCheck     string            `json:"last_auth_check,omitempty"`
	Auths             []authStatus      `json:"auths"`
	FailureStreaks    []streakStatus    `json:"failure_streaks,omitempty"`
}

type dailyReportStatus struct {
	Enabled   bool   `json:"enabled"`
	Time      string `json:"time"`
	Timezone  string `json:"timezone"`
	ReportFor string `json:"report_for"`
	NextRun   string `json:"next_run,omitempty"`
}

type alertsStatus struct {
	Enabled           bool   `json:"enabled"`
	AuthAnomalies     bool   `json:"auth_anomalies"`
	AuthCooling       bool   `json:"auth_cooling"`
	RequestFailures   bool   `json:"request_failures"`
	FailureThreshold  int    `json:"failure_threshold"`
	FailureWindow     string `json:"failure_window"`
	Cooldown          string `json:"cooldown"`
	AuthCheckInterval string `json:"auth_check_interval"`
}

type authStatus struct {
	Key            string `json:"key"`
	Name           string `json:"name"`
	Provider       string `json:"provider"`
	Status         string `json:"status"`
	StatusMessage  string `json:"status_message,omitempty"`
	Disabled       bool   `json:"disabled"`
	Unavailable    bool   `json:"unavailable"`
	Cooling        bool   `json:"cooling"`
	Problem        bool   `json:"problem"`
	ProblemText    string `json:"problem_text,omitempty"`
	NextRetryAfter string `json:"next_retry_after,omitempty"`
}

type streakStatus struct {
	Provider   string `json:"provider"`
	Account    string `json:"account"`
	Model      string `json:"model"`
	Count      int    `json:"count"`
	StatusCode int    `json:"status_code"`
	LastAt     string `json:"last_at"`
	LastBody   string `json:"last_body,omitempty"`
}

func (a *appState) statusSnapshot(now time.Time) pluginStatusResponse {
	a.mu.Lock()
	defer a.mu.Unlock()

	cfg := a.cfg
	local := now.In(cfg.location)
	todayKey := local.Format(dateLayout)
	summary := daySummary{Date: todayKey}
	if day := a.state.Days[todayKey]; day != nil {
		summary = summarize(todayKey, day.Total)
	}

	days := make([]string, 0, len(a.state.Days))
	for date := range a.state.Days {
		days = append(days, date)
	}
	sort.Sort(sort.Reverse(sort.StringSlice(days)))

	auths := make([]authStatus, 0, len(a.state.Auths))
	for key, snap := range a.state.Auths {
		item := authStatus{
			Key:           key,
			Name:          fallback(snap.Name, key),
			Provider:      fallback(snap.Provider, "unknown"),
			Status:        fallback(snap.Status, "unknown"),
			StatusMessage: snap.StatusMessage,
			Disabled:      snap.Disabled,
			Unavailable:   snap.Unavailable,
			Cooling:       snap.Cooling,
			Problem:       snap.Problem,
			ProblemText:   snap.ProblemText,
		}
		if !snap.NextRetryAfter.IsZero() && snap.Cooling {
			item.NextRetryAfter = snap.NextRetryAfter.In(cfg.location).Format("2006-01-02 15:04:05")
		}
		auths = append(auths, item)
	}
	sort.Slice(auths, func(i, j int) bool {
		if auths[i].Provider == auths[j].Provider {
			return auths[i].Name < auths[j].Name
		}
		return auths[i].Provider < auths[j].Provider
	})

	streaks := make([]streakStatus, 0, len(a.state.Streaks))
	for _, streak := range a.state.Streaks {
		if streak == nil || streak.Count == 0 {
			continue
		}
		streaks = append(streaks, streakStatus{
			Provider:   streak.Provider,
			Account:    fallback(streak.AuthName, streak.AuthKey),
			Model:      streak.Model,
			Count:      streak.Count,
			StatusCode: streak.StatusCode,
			LastAt:     streak.LastAt.In(cfg.location).Format("2006-01-02 15:04:05"),
			LastBody:   streak.LastBody,
		})
	}
	sort.Slice(streaks, func(i, j int) bool { return streaks[i].Count > streaks[j].Count })

	status := pluginStatusResponse{
		Plugin:            pluginID,
		Version:           pluginVersion,
		SchedulerRunning:  a.started,
		WebhookConfigured: cfg.Webhook != "",
		Webhook:           maskWebhook(cfg.Webhook),
		DailyReport: dailyReportStatus{
			Enabled:   cfg.dailyEnabled(),
			Time:      fmt.Sprintf("%02d:%02d", cfg.dailyHour, cfg.dailyMinute),
			Timezone:  cfg.Daily.Timezone,
			ReportFor: cfg.Daily.ReportFor,
		},
		Alerts: alertsStatus{
			Enabled:           cfg.alertsEnabled(),
			AuthAnomalies:     cfg.authAnomaliesEnabled(),
			AuthCooling:       cfg.authCoolingEnabled(),
			RequestFailures:   cfg.requestFailuresEnabled(),
			FailureThreshold:  cfg.Alerts.FailureThreshold,
			FailureWindow:     cfg.Alerts.FailureWindow,
			Cooldown:          cfg.Alerts.Cooldown,
			AuthCheckInterval: cfg.Alerts.AuthCheckInterval,
		},
		Today:          summary,
		TodayDate:      todayKey,
		Days:           days,
		LastReportDate: a.state.LastReportDate,
		Auths:          auths,
		FailureStreaks: streaks,
	}
	if status.DailyReport.Enabled {
		status.DailyReport.NextRun = nextDailyRun(cfg, now).Format("2006-01-02 15:04")
	}
	if !a.state.LastAuthCheck.IsZero() {
		status.LastAuthCheck = a.state.LastAuthCheck.In(cfg.location).Format("2006-01-02 15:04:05")
	}
	return status
}

func nextDailyRun(cfg Config, now time.Time) time.Time {
	local := now.In(cfg.location)
	next := time.Date(local.Year(), local.Month(), local.Day(), cfg.dailyHour, cfg.dailyMinute, 0, 0, cfg.location)
	if !next.After(local) {
		next = next.AddDate(0, 0, 1)
	}
	return next
}
