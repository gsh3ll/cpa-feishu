package main

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
)

type usageFailure struct {
	StatusCode int    `json:"StatusCode"`
	Body       string `json:"Body"`
}

type usageDetail struct {
	InputTokens         int64 `json:"InputTokens"`
	OutputTokens        int64 `json:"OutputTokens"`
	ReasoningTokens     int64 `json:"ReasoningTokens"`
	CachedTokens        int64 `json:"CachedTokens"`
	CacheReadTokens     int64 `json:"CacheReadTokens"`
	CacheCreationTokens int64 `json:"CacheCreationTokens"`
	TotalTokens         int64 `json:"TotalTokens"`
}

type usageRecord struct {
	RequestID    string        `json:"RequestID"`
	TraceID      string        `json:"TraceID"`
	Provider     string        `json:"Provider"`
	BaseURL      string        `json:"BaseURL"`
	ExecutorType string        `json:"ExecutorType"`
	Model        string        `json:"Model"`
	Alias        string        `json:"Alias"`
	APIKey       string        `json:"APIKey"`
	AuthID       string        `json:"AuthID"`
	AuthIndex    string        `json:"AuthIndex"`
	AuthType     string        `json:"AuthType"`
	Source       string        `json:"Source"`
	RequestedAt  time.Time     `json:"RequestedAt"`
	Latency      time.Duration `json:"Latency"`
	TTFT         time.Duration `json:"TTFT"`
	Failed       bool          `json:"Failed"`
	Failure      usageFailure  `json:"Failure"`
	Detail       usageDetail   `json:"Detail"`
}

func (a *appState) handleUsage(raw []byte) error {
	if len(strings.TrimSpace(string(raw))) == 0 {
		return nil
	}
	var rec usageRecord
	if err := json.Unmarshal(raw, &rec); err != nil {
		return fmt.Errorf("decode usage record: %w", err)
	}

	now := time.Now()
	when := rec.RequestedAt
	if when.IsZero() {
		when = now
	}

	a.mu.Lock()
	cfg := a.cfg
	loc := a.cfg.location
	if loc == nil {
		loc = time.Local
	}
	date := when.In(loc).Format(dateLayout)
	day := a.state.day(date, now)
	applyUsageToDay(day, rec)

	var events []alertEvent
	if cfg.requestFailuresEnabled() {
		events = a.evaluateFailureLocked(cfg, rec, now)
	}
	a.dirty = true
	a.mu.Unlock()

	a.enqueueAlerts(events)
	return nil
}

func applyUsageToDay(day *DayStats, rec usageRecord) {
	applyUsageBucket(&day.Total, rec)
	applyUsageBucket(bucketFor(day.ByModel, usageModelKey(rec)), rec)
	applyUsageBucket(bucketFor(day.ByProvider, usageProviderKey(rec)), rec)
	applyUsageBucket(bucketFor(day.ByAuth, usageAuthBucketKey(rec)), rec)
	if rec.Failed {
		status := "unknown"
		if rec.Failure.StatusCode > 0 {
			status = strconv.Itoa(rec.Failure.StatusCode)
		}
		day.FailureStatus[status]++
	}
}

func applyUsageBucket(b *Bucket, rec usageRecord) {
	b.Requests++
	if rec.Failed {
		b.Failed++
	} else {
		b.Success++
	}
	b.InputTokens += rec.Detail.InputTokens
	b.OutputTokens += rec.Detail.OutputTokens
	b.ReasoningTokens += rec.Detail.ReasoningTokens
	b.CachedTokens += rec.Detail.CachedTokens
	total := rec.Detail.TotalTokens
	if total == 0 {
		total = rec.Detail.InputTokens + rec.Detail.OutputTokens + rec.Detail.ReasoningTokens
	}
	b.TotalTokens += total
	if rec.Latency > 0 {
		b.LatencyMs += rec.Latency.Milliseconds()
		b.LatencyCount++
	}
	if rec.TTFT > 0 {
		b.TTFTMs += rec.TTFT.Milliseconds()
		b.TTFTCount++
	}
}

func usageModelKey(rec usageRecord) string {
	switch {
	case strings.TrimSpace(rec.Model) != "":
		return strings.TrimSpace(rec.Model)
	case strings.TrimSpace(rec.Alias) != "":
		return strings.TrimSpace(rec.Alias)
	default:
		return "unknown"
	}
}

func usageProviderKey(rec usageRecord) string {
	if strings.TrimSpace(rec.Provider) != "" {
		return strings.TrimSpace(rec.Provider)
	}
	if strings.TrimSpace(rec.ExecutorType) != "" {
		return strings.TrimSpace(rec.ExecutorType)
	}
	return "unknown"
}

func usageAuthKey(rec usageRecord) string {
	if strings.TrimSpace(rec.AuthIndex) != "" {
		return strings.TrimSpace(rec.AuthIndex)
	}
	if strings.TrimSpace(rec.AuthID) != "" {
		return strings.TrimSpace(rec.AuthID)
	}
	return "default"
}

func usageAuthBucketKey(rec usageRecord) string {
	return usageProviderKey(rec) + "|" + usageAuthKey(rec)
}

func splitAuthBucketKey(key string) (provider, authKey string) {
	parts := strings.SplitN(key, "|", 2)
	if len(parts) == 2 {
		return parts[0], parts[1]
	}
	return "", key
}

func (a *appState) authDisplayName(authKey string) string {
	if authKey == "" {
		return "unknown"
	}
	if name := a.state.AuthLabels[authKey]; name != "" {
		return name
	}
	return authKey
}

func failureStreakKey(rec usageRecord) string {
	// Group by credential: an OAuth/API failure affects every model on the account.
	return usageProviderKey(rec) + "|" + usageAuthKey(rec)
}

func failureBodyIsCooling(body string) bool {
	if strings.TrimSpace(body) == "" {
		return false
	}
	return containsAny(strings.ToLower(body), coolingKeywords)
}

func (a *appState) evaluateFailureLocked(cfg Config, rec usageRecord, now time.Time) []alertEvent {
	key := failureStreakKey(rec)
	if !rec.Failed {
		delete(a.state.Streaks, key)
		return nil
	}

	status := rec.Failure.StatusCode
	// 429 is rate limiting/cooldown, never a credential failure.
	if status == 429 || !cfg.statusAlerts(status) {
		return nil
	}
	// Some providers report throttling/quota with 401/403-like bodies; skip those too.
	if failureBodyIsCooling(rec.Failure.Body) {
		return nil
	}

	streak := a.state.Streaks[key]
	if streak == nil {
		streak = &FailureStreak{FirstAt: now}
		a.state.Streaks[key] = streak
	}
	if now.Sub(streak.FirstAt) > cfg.failureWindow {
		streak.Count = 0
		streak.FirstAt = now
	}
	streak.Count++
	streak.LastAt = now
	streak.StatusCode = status
	streak.Provider = usageProviderKey(rec)
	streak.AuthKey = usageAuthKey(rec)
	streak.AuthName = a.authDisplayName(streak.AuthKey)
	streak.Model = usageModelKey(rec)
	if cfg.Alerts.IncludeFailureBody {
		streak.LastBody = truncateBody(rec.Failure.Body, 200)
	} else {
		streak.LastBody = ""
	}

	if streak.Count < cfg.Alerts.FailureThreshold {
		return nil
	}
	alertKey := "failure:" + key
	if !a.allowAlertLocked(alertKey, cfg.cooldown, now) {
		return nil
	}

	ev := alertEvent{
		Kind:     "auth_failure",
		Title:    "账号鉴权异常",
		Template: "red",
		Lines: []string{
			fmt.Sprintf("**账号**：%s（%s）", streak.AuthName, streak.Provider),
			fmt.Sprintf("**鉴权状态码**：%d", streak.StatusCode),
			fmt.Sprintf("**最近模型**：%s", streak.Model),
			fmt.Sprintf("**连续失败**：%d 次 / %s", streak.Count, humanDuration(cfg.failureWindow)),
			fmt.Sprintf("**最近失败**：%s", now.In(cfg.location).Format("2006-01-02 15:04:05")),
		},
	}
	if streak.LastBody != "" {
		ev.Lines = append(ev.Lines, fmt.Sprintf("**响应摘要**：%s", streak.LastBody))
	}
	// Reset the counter after notifying so the next alert needs a fresh burst.
	streak.Count = 0
	streak.FirstAt = now
	return []alertEvent{ev}
}

func (a *appState) allowAlertLocked(key string, cooldown time.Duration, now time.Time) bool {
	if last, ok := a.state.AlertedAt[key]; ok && now.Sub(last) < cooldown {
		return false
	}
	a.state.AlertedAt[key] = now
	return true
}

func humanDuration(d time.Duration) string {
	if d <= 0 {
		return "0s"
	}
	if d%time.Hour == 0 {
		return fmt.Sprintf("%dh", int64(d/time.Hour))
	}
	if d < time.Hour && d%time.Minute == 0 {
		return fmt.Sprintf("%dm", int64(d/time.Minute))
	}
	if d%time.Minute == 0 {
		hours := int64(d / time.Hour)
		minutes := int64((d % time.Hour) / time.Minute)
		return fmt.Sprintf("%dh%dm", hours, minutes)
	}
	return d.String()
}

func truncateBody(body string, limit int) string {
	body = strings.TrimSpace(body)
	body = strings.ReplaceAll(body, "\r", " ")
	body = strings.ReplaceAll(body, "\n", " ")
	body = strings.Join(strings.Fields(body), " ")
	runes := []rune(body)
	if len(runes) > limit {
		return string(runes[:limit]) + "…"
	}
	return body
}

func (a *appState) pruneStreaks(cfg Config, now time.Time) {
	for key, streak := range a.state.Streaks {
		if streak == nil || now.Sub(streak.LastAt) > cfg.failureWindow*2 {
			delete(a.state.Streaks, key)
		}
	}
	for key, at := range a.state.AlertedAt {
		if now.Sub(at) > 24*time.Hour {
			delete(a.state.AlertedAt, key)
		}
	}
}
