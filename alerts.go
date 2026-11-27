package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

type authFileEntry struct {
	ID             string    `json:"id"`
	AuthIndex      string    `json:"auth_index"`
	Name           string    `json:"name"`
	Type           string    `json:"type"`
	Provider       string    `json:"provider"`
	Label          string    `json:"label"`
	Status         string    `json:"status"`
	StatusMessage  string    `json:"status_message"`
	Disabled       bool      `json:"disabled"`
	Unavailable    bool      `json:"unavailable"`
	Email          string    `json:"email"`
	NextRetryAfter time.Time `json:"next_retry_after"`
}

type hostAuthListResponse struct {
	Files []authFileEntry `json:"files"`
}

type alertEvent struct {
	Kind     string
	Title    string
	Template string
	Lines    []string
}

func hostAuthList() ([]authFileEntry, error) {
	raw, err := callHost("host.auth.list", map[string]any{})
	if err != nil {
		return nil, err
	}
	var resp hostAuthListResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, fmt.Errorf("decode host auth list: %w", err)
	}
	return resp.Files, nil
}

func authEntryKey(entry authFileEntry) string {
	for _, candidate := range []string{entry.ID, entry.AuthIndex, entry.Name} {
		if strings.TrimSpace(candidate) != "" {
			return strings.TrimSpace(candidate)
		}
	}
	return ""
}

func authEntryDisplay(entry authFileEntry) string {
	for _, candidate := range []string{entry.Label, entry.Email, entry.Name, entry.ID, entry.AuthIndex} {
		if strings.TrimSpace(candidate) != "" {
			return strings.TrimSpace(candidate)
		}
	}
	return "unknown"
}

func authEntryProvider(entry authFileEntry) string {
	for _, candidate := range []string{entry.Provider, entry.Type} {
		if strings.TrimSpace(candidate) != "" {
			return strings.TrimSpace(candidate)
		}
	}
	return "unknown"
}

func badAuthStatus(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "", "active", "ready", "ok", "healthy", "valid", "refreshing":
		return false
	default:
		return true
	}
}

var strongAuthFailureKeywords = []string{
	"unauthorized",
	"invalid_grant",
	"invalid grant",
	"invalid_client",
	"invalid client",
	"refresh token",
	"refresh_token",
	"token revoked",
	"token expired",
	"expired token",
	"invalid token",
	"authentication failed",
	"authentication error",
	"deactivated",
	"account suspended",
	"sign in again",
	"re-authenticate",
	"reauth",
}

var weakAuthFailureKeywords = []string{
	"401",
	"403",
	"forbidden",
	"permission denied",
	"invalid api key",
	"api key invalid",
	"incorrect api key",
	"key invalid",
	"credential invalid",
}

var coolingKeywords = []string{
	"cooldown",
	"cool down",
	"rate limit",
	"rate_limit",
	"ratelimit",
	"429",
	"too many requests",
	"quota",
	"insufficient_quota",
	"resource_exhausted",
	"exhausted",
	"billing",
	"overloaded",
	"capacity",
	"temporarily",
	"retry after",
	"try again later",
	"timeout",
	"deadline exceeded",
	"connection reset",
	"network error",
	"server error",
	"service unavailable",
	"bad gateway",
}

func containsAny(text string, keywords []string) bool {
	for _, keyword := range keywords {
		if strings.Contains(text, keyword) {
			return true
		}
	}
	return false
}

// classifyAuthMessage separates real credential failures from transient
// rate-limit/quota cooldowns based on the host status message.
func classifyAuthMessage(message string) (authFailure bool, cooling bool) {
	if message == "" {
		return false, false
	}
	cooling = containsAny(message, coolingKeywords)
	strong := containsAny(message, strongAuthFailureKeywords)
	weak := containsAny(message, weakAuthFailureKeywords)
	if strong {
		return true, cooling
	}
	if weak && !cooling {
		return true, false
	}
	return false, cooling
}

type authAssessment struct {
	Problem string
	Cooling bool
}

// assessAuth only reports OAuth/API credential problems. Pure rate-limit or
// quota cooldowns are never reported unless auth_cooling is explicitly enabled.
func assessAuth(entry authFileEntry, now time.Time, allowCooling bool) authAssessment {
	message := strings.ToLower(strings.TrimSpace(entry.StatusMessage))
	status := strings.ToLower(strings.TrimSpace(entry.Status))
	authFailure, coolingByMessage := classifyAuthMessage(message)
	cooling := coolingByMessage || entry.NextRetryAfter.After(now)
	disabled := entry.Disabled || status == "disabled"

	if disabled {
		if authFailure {
			return authAssessment{Problem: authProblemText(entry), Cooling: cooling}
		}
		// Operator-disabled credentials are intentional, not an OAuth/API failure.
		return authAssessment{Cooling: cooling}
	}
	if authFailure {
		return authAssessment{Problem: authProblemText(entry), Cooling: cooling}
	}
	if cooling {
		if allowCooling {
			return authAssessment{Problem: "凭证处于冷却/重试等待", Cooling: true}
		}
		return authAssessment{Cooling: true}
	}
	if entry.Unavailable || status == "error" || badAuthStatus(status) {
		return authAssessment{Problem: authProblemText(entry)}
	}
	return authAssessment{}
}

func authProblemText(entry authFileEntry) string {
	message := strings.ToLower(strings.TrimSpace(entry.StatusMessage))
	switch {
	case containsAny(message, []string{"invalid_grant", "invalid grant"}):
		return "OAuth 授权已失效（invalid_grant）"
	case containsAny(message, []string{"refresh token", "refresh_token"}):
		return "OAuth 刷新令牌失效"
	case strings.Contains(message, "unauthorized"):
		return "凭证鉴权失败（unauthorized）"
	case containsAny(message, []string{"invalid api key", "api key invalid", "incorrect api key", "key invalid"}):
		return "API Key 无效"
	case strings.Contains(message, "revoked"):
		return "凭证已被撤销"
	case containsAny(message, []string{"token expired", "expired token"}):
		return "凭证已过期"
	}
	if strings.TrimSpace(entry.StatusMessage) != "" {
		return "凭证异常：" + truncateBody(entry.StatusMessage, 160)
	}
	if strings.TrimSpace(entry.Status) != "" {
		return "凭证状态异常（" + strings.TrimSpace(entry.Status) + "）"
	}
	return "OAuth/API 凭证异常"
}

func (a *appState) checkAuth(cfg Config, now time.Time, force bool) ([]alertEvent, error) {
	entries, err := hostAuthList()
	if err != nil {
		a.mu.Lock()
		last := a.state.AlertedAt["log:auth-list-error"]
		shouldLog := now.Sub(last) >= time.Hour
		if shouldLog {
			a.state.AlertedAt["log:auth-list-error"] = now
		}
		a.state.LastAuthCheck = now
		a.dirty = true
		a.mu.Unlock()
		if shouldLog {
			logWarn("读取账号列表失败，跳过本轮巡检", map[string]any{"error": err.Error()})
		}
		return nil, err
	}

	a.mu.Lock()
	events := a.evaluateAuthsLocked(cfg, entries, now, force)
	a.state.LastAuthCheck = now
	a.dirty = true
	a.mu.Unlock()

	for _, ev := range events {
		a.sendAlert(cfg, ev)
	}
	return events, nil
}

func (a *appState) evaluateAuthsLocked(cfg Config, entries []authFileEntry, now time.Time, force bool) []alertEvent {
	events := make([]alertEvent, 0)
	seen := make(map[string]bool, len(entries))

	for _, entry := range entries {
		key := authEntryKey(entry)
		if key == "" {
			continue
		}
		seen[key] = true

		display := authEntryDisplay(entry)
		provider := authEntryProvider(entry)
		a.state.AuthLabels[key] = display
		if entry.AuthIndex != "" {
			a.state.AuthLabels[entry.AuthIndex] = display
		}
		if entry.ID != "" {
			a.state.AuthLabels[entry.ID] = display
		}

		assessment := assessAuth(entry, now, cfg.authCoolingEnabled())
		snap := AuthSnap{
			Name:           display,
			Provider:       provider,
			Status:         strings.TrimSpace(entry.Status),
			StatusMessage:  strings.TrimSpace(entry.StatusMessage),
			Disabled:       entry.Disabled,
			Unavailable:    entry.Unavailable,
			Cooling:        assessment.Cooling,
			Problem:        assessment.Problem != "",
			ProblemText:    assessment.Problem,
			NextRetryAfter: entry.NextRetryAfter,
			Email:          entry.Email,
		}
		prev, existed := a.state.Auths[key]
		problem := assessment.Problem

		if problem != "" {
			// Alert on entering an auth problem, not on every retry/cooldown flap.
			changed := !existed || !prev.Problem
			if !force && !existed && !cfg.notifyExisting() {
				changed = false
			}
			if (force || changed) && a.allowAlertLocked("auth:"+key, cfg.cooldown, now) {
				events = append(events, authAnomalyEvent(entry, display, provider, problem, now, cfg.location))
			}
		} else if existed && prev.Problem && !assessment.Cooling &&
			!entry.Disabled && !entry.Unavailable && !badAuthStatus(entry.Status) {
			if cfg.authRecoveryEnabled() && a.allowAlertLocked("recovery:"+key, cfg.cooldown, now) {
				events = append(events, alertEvent{
					Kind:     "auth_recovery",
					Title:    "账号鉴权已恢复",
					Template: "green",
					Lines: []string{
						fmt.Sprintf("**账号**：%s", display),
						fmt.Sprintf("**提供商**：%s", provider),
						fmt.Sprintf("**当前状态**：%s", fallback(strings.TrimSpace(entry.Status), "active")),
						fmt.Sprintf("**时间**：%s", now.In(cfg.location).Format("2006-01-02 15:04:05")),
					},
				})
			}
		}

		a.state.Auths[key] = snap
	}

	for key, prev := range a.state.Auths {
		if seen[key] {
			continue
		}
		delete(a.state.Auths, key)
		if cfg.alertsEnabled() && a.allowAlertLocked("removed:"+key, cfg.cooldown, now) {
			events = append(events, alertEvent{
				Kind:     "auth_removed",
				Title:    "账号已移除",
				Template: "orange",
				Lines: []string{
					fmt.Sprintf("**账号**：%s", fallback(prev.Name, key)),
					fmt.Sprintf("**提供商**：%s", fallback(prev.Provider, "unknown")),
					"**说明**：该凭证已不在宿主账号列表中。",
					fmt.Sprintf("**时间**：%s", now.In(cfg.location).Format("2006-01-02 15:04:05")),
				},
			})
		}
	}

	return events
}

func authAnomalyEvent(entry authFileEntry, display, provider, problem string, now time.Time, loc *time.Location) alertEvent {
	lines := []string{
		fmt.Sprintf("**账号**：%s", display),
		fmt.Sprintf("**提供商**：%s", provider),
		fmt.Sprintf("**状态**：%s", fallback(strings.TrimSpace(entry.Status), "unknown")),
		fmt.Sprintf("**异常**：%s", problem),
	}
	if entry.StatusMessage != "" {
		lines = append(lines, fmt.Sprintf("**状态说明**：%s", truncateBody(entry.StatusMessage, 200)))
	}
	if entry.NextRetryAfter.After(now) {
		lines = append(lines, fmt.Sprintf("**下次重试**：%s", entry.NextRetryAfter.In(loc).Format("2006-01-02 15:04:05")))
	}
	lines = append(lines, fmt.Sprintf("**时间**：%s", now.In(loc).Format("2006-01-02 15:04:05")))

	return alertEvent{
		Kind:     "auth_anomaly",
		Title:    "账号鉴权异常",
		Template: "red",
		Lines:    lines,
	}
}

func (a *appState) sendAlert(cfg Config, ev alertEvent) {
	if cfg.Webhook == "" {
		logDebug("未配置 webhook，跳过告警", map[string]any{"kind": ev.Kind})
		return
	}
	card := buildAlertCard(ev)
	if err := sendCard(cfg, card); err != nil {
		logWarn("发送告警失败", map[string]any{"kind": ev.Kind, "error": err.Error()})
		return
	}
	logInfo("告警已推送", map[string]any{"kind": ev.Kind, "title": ev.Title})
}

func buildAlertCard(ev alertEvent) map[string]any {
	template := ev.Template
	if template == "" {
		template = "red"
	}
	title := ev.Title
	if title == "" {
		title = "CLIProxyAPI 异常提醒"
	}
	content := strings.Join(ev.Lines, "\n")
	return cardWithElements(title, template, []map[string]any{
		mdDiv(content),
		noteElement("CLIProxyAPI · cpa-feishu " + pluginVersion),
	})
}

func fallback(value, other string) string {
	if strings.TrimSpace(value) == "" {
		return other
	}
	return value
}
