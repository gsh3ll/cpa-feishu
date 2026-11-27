package main

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func testConfig(t *testing.T, raw string) Config {
	t.Helper()
	cfg, err := parseConfig([]byte(raw))
	if err != nil {
		t.Fatalf("parse config: %v", err)
	}
	return cfg
}

func testApp(t *testing.T, cfg Config) *appState {
	t.Helper()
	if cfg.location == nil {
		cfg.normalize()
	}
	a := &appState{cfg: cfg, state: newState(), started: true}
	return a
}

func testUsage(provider, auth, model string, failed bool, status int) usageRecord {
	rec := usageRecord{
		Provider:    provider,
		AuthIndex:   auth,
		Model:       model,
		RequestedAt: time.Date(2026, 11, 26, 10, 0, 0, 0, time.UTC),
		Latency:     1500 * time.Millisecond,
		Detail: usageDetail{
			InputTokens:     100,
			OutputTokens:    50,
			ReasoningTokens: 10,
			CachedTokens:    20,
			TotalTokens:     160,
		},
	}
	if failed {
		body := "request failed"
		switch status {
		case 401, 403:
			body = "unauthorized\ninvalid token"
		case 429:
			body = "rate limited\nplease retry later"
		}
		rec.Failed = true
		rec.Failure = usageFailure{StatusCode: status, Body: body}
	}
	return rec
}

func TestParseConfigDefaultsAndOverrides(t *testing.T) {
	cfg := testConfig(t, `
enabled: true
priority: 3
webhook: "https://open.feishu.cn/open-apis/bot/v2/hook/abc"
daily_report:
  time: "21:30"
  timezone: "UTC"
alerts:
  failure_threshold: 5
  status_codes: [401, 500, 500, 999]
`)

	if !cfg.dailyEnabled() {
		t.Fatal("daily report should default to enabled")
	}
	if cfg.dailyHour != 21 || cfg.dailyMinute != 30 {
		t.Fatalf("clock = %02d:%02d, want 21:30", cfg.dailyHour, cfg.dailyMinute)
	}
	if cfg.location.String() != "UTC" {
		t.Fatalf("timezone = %s, want UTC", cfg.location.String())
	}
	if cfg.Alerts.FailureThreshold != 5 {
		t.Fatalf("threshold = %d, want 5", cfg.Alerts.FailureThreshold)
	}
	if len(cfg.Alerts.StatusCodes) != 2 {
		t.Fatalf("status codes = %v, want deduplicated [401 500]", cfg.Alerts.StatusCodes)
	}
	if cfg.StateFile != "cpa-feishu-state.json" {
		t.Fatalf("state file = %q", cfg.StateFile)
	}
}

func TestParseConfigBadValuesFallback(t *testing.T) {
	cfg := testConfig(t, `
daily_report:
  time: "not-a-time"
  timezone: "Not/AZone"
alerts:
  auth_check_interval: "bad"
  failure_window: ""
  cooldown: "0s"
`)
	if cfg.dailyHour != 9 || cfg.dailyMinute != 0 {
		t.Fatalf("clock fallback = %02d:%02d", cfg.dailyHour, cfg.dailyMinute)
	}
	if cfg.authInterval != 5*time.Minute {
		t.Fatalf("auth interval = %s", cfg.authInterval)
	}
	if cfg.failureWindow != 15*time.Minute || cfg.cooldown != 30*time.Minute {
		t.Fatalf("durations = %s / %s", cfg.failureWindow, cfg.cooldown)
	}
	if cfg.location == nil {
		t.Fatal("location must not be nil")
	}
}

func TestApplyUsageAggregation(t *testing.T) {
	day := &DayStats{
		Date:          "2026-11-26",
		ByModel:       map[string]*Bucket{},
		ByProvider:    map[string]*Bucket{},
		ByAuth:        map[string]*Bucket{},
		FailureStatus: map[string]int64{},
	}
	applyUsageToDay(day, testUsage("codex", "auth-1", "gpt-5.5", false, 0))
	applyUsageToDay(day, testUsage("codex", "auth-1", "gpt-5.5", true, 429))

	if day.Total.Requests != 2 || day.Total.Success != 1 || day.Total.Failed != 1 {
		t.Fatalf("total = %+v", day.Total)
	}
	if day.Total.TotalTokens != 320 {
		t.Fatalf("tokens = %d, want 320", day.Total.TotalTokens)
	}
	if day.Total.LatencyMs != 3000 || day.Total.LatencyCount != 2 {
		t.Fatalf("latency = %d/%d", day.Total.LatencyMs, day.Total.LatencyCount)
	}
	if day.ByModel["gpt-5.5"].Requests != 2 {
		t.Fatalf("model bucket = %+v", day.ByModel["gpt-5.5"])
	}
	if day.ByProvider["codex"].Failed != 1 {
		t.Fatalf("provider bucket = %+v", day.ByProvider["codex"])
	}
	if day.ByAuth["codex|auth-1"].Requests != 2 {
		t.Fatalf("auth bucket = %+v", day.ByAuth)
	}
	if day.FailureStatus["429"] != 1 {
		t.Fatalf("failure status = %+v", day.FailureStatus)
	}
}

func TestFailureAlertThresholdAndCooldown(t *testing.T) {
	cfg := testConfig(t, `
alerts:
  failure_threshold: 3
  failure_window: "15m"
  cooldown: "30m"
  status_codes: [401]
`)
	a := testApp(t, cfg)
	a.state.AuthLabels["auth-1"] = "codex-main"
	now := time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)
	rec := testUsage("codex", "auth-1", "gpt-5.5", true, 401)

	var events []alertEvent
	for i := 0; i < 3; i++ {
		events = append(events, a.evaluateFailureLocked(cfg, rec, now)...)
	}
	if len(events) != 1 {
		t.Fatalf("events after 3 failures = %d, want 1", len(events))
	}
	if !strings.Contains(strings.Join(events[0].Lines, "\n"), "codex-main") {
		t.Fatalf("alert lines missing account: %v", events[0].Lines)
	}

	// Counter reset + cooldown keeps the next burst quiet.
	for i := 0; i < 3; i++ {
		if got := a.evaluateFailureLocked(cfg, rec, now.Add(time.Minute)); len(got) != 0 {
			t.Fatalf("unexpected alert inside cooldown: %+v", got)
		}
	}

	// A success clears the streak.
	success := testUsage("codex", "auth-1", "gpt-5.5", false, 0)
	a.evaluateFailureLocked(cfg, success, now.Add(2*time.Minute))
	if len(a.state.Streaks) != 0 {
		t.Fatalf("streak not cleared: %+v", a.state.Streaks)
	}
}

func TestFailureAlertIgnoresUnlistedStatus(t *testing.T) {
	cfg := testConfig(t, `
alerts:
  failure_threshold: 1
  status_codes: [401]
`)
	a := testApp(t, cfg)
	rec := testUsage("codex", "auth-1", "gpt-5.5", true, 404)
	if events := a.evaluateFailureLocked(cfg, rec, time.Now()); len(events) != 0 {
		t.Fatalf("404 should not alert: %+v", events)
	}
}

func TestRateLimitNeverAlerts(t *testing.T) {
	cfg := testConfig(t, `
alerts:
  failure_threshold: 1
  status_codes: [401, 403, 429]
`)
	a := testApp(t, cfg)
	now := time.Now()
	rec := testUsage("codex", "auth-1", "gpt-5.5", true, 429)
	for i := 0; i < 5; i++ {
		if events := a.evaluateFailureLocked(cfg, rec, now); len(events) != 0 {
			t.Fatalf("429 must never alert: %+v", events)
		}
	}

	quota := testUsage("codex", "auth-1", "gpt-5.5", true, 403)
	quota.Failure.Body = `{"error":{"type":"insufficient_quota","message":"quota exceeded"}}`
	if events := a.evaluateFailureLocked(cfg, quota, now); len(events) != 0 {
		t.Fatalf("quota body must not alert: %+v", events)
	}
}

func TestAuthFailureGroupsByAccount(t *testing.T) {
	cfg := testConfig(t, `
alerts:
  failure_threshold: 3
  status_codes: [401]
`)
	a := testApp(t, cfg)
	now := time.Now()
	first := testUsage("codex", "auth-1", "gpt-5.5", true, 401)
	second := testUsage("codex", "auth-1", "gpt-5.1", true, 401)
	var events []alertEvent
	events = append(events, a.evaluateFailureLocked(cfg, first, now)...)
	events = append(events, a.evaluateFailureLocked(cfg, second, now)...)
	events = append(events, a.evaluateFailureLocked(cfg, first, now)...)
	if len(events) != 1 {
		t.Fatalf("events = %d, want 1 account-level alert", len(events))
	}
}

func TestAuthAnomalyTransitions(t *testing.T) {
	cfg := testConfig(t, "")
	a := testApp(t, cfg)
	now := time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)
	entry := authFileEntry{
		ID:        "id-1",
		AuthIndex: "auth-1",
		Name:      "claude.json",
		Provider:  "claude",
		Label:     "main@example.com",
		Status:    "active",
	}

	a.mu.Lock()
	if events := a.evaluateAuthsLocked(cfg, []authFileEntry{entry}, now, false); len(events) != 0 {
		t.Fatalf("healthy auth should not alert: %+v", events)
	}
	a.mu.Unlock()

	bad := entry
	bad.Unavailable = true
	bad.StatusMessage = "401 unauthorized"
	a.mu.Lock()
	events := a.evaluateAuthsLocked(cfg, []authFileEntry{bad}, now.Add(time.Minute), false)
	a.mu.Unlock()
	if len(events) != 1 || events[0].Kind != "auth_anomaly" {
		t.Fatalf("anomaly events = %+v", events)
	}

	// Same state again should be quiet.
	a.mu.Lock()
	events = a.evaluateAuthsLocked(cfg, []authFileEntry{bad}, now.Add(2*time.Minute), false)
	a.mu.Unlock()
	if len(events) != 0 {
		t.Fatalf("repeated anomaly should be quiet: %+v", events)
	}

	// Recovery.
	a.mu.Lock()
	events = a.evaluateAuthsLocked(cfg, []authFileEntry{entry}, now.Add(3*time.Minute), false)
	a.mu.Unlock()
	if len(events) != 1 || events[0].Kind != "auth_recovery" {
		t.Fatalf("recovery events = %+v", events)
	}
}

func TestAuthNotifyExistingDisabled(t *testing.T) {
	cfg := testConfig(t, `
alerts:
  notify_existing: false
`)
	a := testApp(t, cfg)
	entry := authFileEntry{ID: "id-1", AuthIndex: "auth-1", Name: "x", Provider: "codex", Status: "disabled", Disabled: true, StatusMessage: "disabled (invalid grant)"}
	a.mu.Lock()
	events := a.evaluateAuthsLocked(cfg, []authFileEntry{entry}, time.Now(), false)
	a.mu.Unlock()
	if len(events) != 0 {
		t.Fatalf("first-run anomaly should be suppressed: %+v", events)
	}
	if _, ok := a.state.Auths["id-1"]; !ok {
		t.Fatal("auth snapshot should still be recorded")
	}
}

func TestAuthCoolingDoesNotAlert(t *testing.T) {
	cfg := testConfig(t, "")
	now := time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)
	cases := []authFileEntry{
		{ID: "id-1", AuthIndex: "auth-1", Name: "a", Provider: "claude", Status: "error", Unavailable: true, NextRetryAfter: now.Add(10 * time.Minute), StatusMessage: "cooldown"},
		{ID: "id-2", AuthIndex: "auth-2", Name: "b", Provider: "codex", Status: "error", Unavailable: true, NextRetryAfter: now.Add(10 * time.Minute), StatusMessage: "rate limit exceeded"},
		{ID: "id-3", AuthIndex: "auth-3", Name: "c", Provider: "gemini", Status: "error", Unavailable: true, StatusMessage: "insufficient_quota"},
	}
	for _, entry := range cases {
		a := testApp(t, cfg)
		a.mu.Lock()
		events := a.evaluateAuthsLocked(cfg, []authFileEntry{entry}, now, false)
		snap := a.state.Auths[entry.ID]
		a.mu.Unlock()
		if len(events) != 0 {
			t.Fatalf("cooling entry %s should not alert: %+v", entry.ID, events)
		}
		if !snap.Cooling {
			t.Fatalf("entry %s should be marked cooling", entry.ID)
		}
		if snap.Problem {
			t.Fatalf("entry %s should not be marked problem", entry.ID)
		}
	}
}

func TestAuthCoolingOptIn(t *testing.T) {
	cfg := testConfig(t, `
alerts:
  auth_cooling: true
`)
	a := testApp(t, cfg)
	now := time.Date(2026, 11, 26, 12, 0, 0, 0, time.UTC)
	entry := authFileEntry{ID: "id-1", AuthIndex: "auth-1", Name: "a", Provider: "claude", Status: "error", Unavailable: true, NextRetryAfter: now.Add(10 * time.Minute), StatusMessage: "cooldown"}
	a.mu.Lock()
	events := a.evaluateAuthsLocked(cfg, []authFileEntry{entry}, now, false)
	a.mu.Unlock()
	if len(events) != 1 || events[0].Kind != "auth_anomaly" {
		t.Fatalf("auth_cooling opt-in events = %+v", events)
	}
}

func TestOperatorDisabledDoesNotAlert(t *testing.T) {
	cfg := testConfig(t, "")
	a := testApp(t, cfg)
	entry := authFileEntry{ID: "id-1", AuthIndex: "auth-1", Name: "a", Provider: "claude", Status: "disabled", Disabled: true, StatusMessage: "disabled"}
	a.mu.Lock()
	events := a.evaluateAuthsLocked(cfg, []authFileEntry{entry}, time.Now(), false)
	snap := a.state.Auths["id-1"]
	a.mu.Unlock()
	if len(events) != 0 {
		t.Fatalf("operator disable should not alert: %+v", events)
	}
	if snap.Problem {
		t.Fatal("operator disable should not be marked as a problem")
	}
}

func TestInvalidGrantDisabledAlerts(t *testing.T) {
	cfg := testConfig(t, "")
	a := testApp(t, cfg)
	entry := authFileEntry{ID: "id-1", AuthIndex: "auth-1", Name: "a", Provider: "claude", Status: "disabled", Disabled: true, StatusMessage: "disabled (invalid grant)"}
	a.mu.Lock()
	events := a.evaluateAuthsLocked(cfg, []authFileEntry{entry}, time.Now(), false)
	a.mu.Unlock()
	if len(events) != 1 || events[0].Kind != "auth_anomaly" {
		t.Fatalf("invalid_grant disabled events = %+v", events)
	}
}

func TestDailyCardContainsUsage(t *testing.T) {
	cfg := testConfig(t, "")
	day := &DayStats{
		Date:       "2026-11-26",
		Total:      Bucket{Requests: 1234, Success: 1230, Failed: 4, InputTokens: 1_200_000, OutputTokens: 300_000, CachedTokens: 50_000, TotalTokens: 1_500_000, LatencyMs: 1234, LatencyCount: 1000},
		ByModel:    map[string]*Bucket{"claude-sonnet-4-5": {Requests: 900, Success: 898, Failed: 2, TotalTokens: 1_000_000}},
		ByProvider: map[string]*Bucket{"claude": {Requests: 1234, Success: 1230, Failed: 4}},
		ByAuth:     map[string]*Bucket{"claude|auth-1": {Requests: 1234, TotalTokens: 1_500_000}},
		FailureStatus: map[string]int64{
			"429": 3,
			"500": 1,
		},
	}
	now := time.Date(2026, 11, 27, 9, 0, 0, 0, time.UTC)
	card := buildDailyCard(cfg, "2026-11-26", day, map[string]string{"auth-1": "main@example.com"}, now)
	raw, err := json.Marshal(card)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	for _, want := range []string{"2026-11-26", "claude-sonnet-4-5", "main@example.com", "1,234", "99.7%"} {
		if !strings.Contains(text, want) {
			t.Fatalf("card missing %q: %s", want, text)
		}
	}
}

func TestStateRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")
	state := newState()
	state.day("2026-11-26", time.Now()).Total.Requests = 7
	state.AuthLabels["auth-1"] = "main@example.com"
	state.LastReportDate = "2026-11-26"

	if err := state.save(path); err != nil {
		t.Fatal(err)
	}
	loaded := loadState(path)
	if loaded.Days["2026-11-26"].Total.Requests != 7 {
		t.Fatalf("requests = %d", loaded.Days["2026-11-26"].Total.Requests)
	}
	if loaded.AuthLabels["auth-1"] != "main@example.com" {
		t.Fatalf("labels = %+v", loaded.AuthLabels)
	}
	if loaded.LastReportDate != "2026-11-26" {
		t.Fatalf("last report = %q", loaded.LastReportDate)
	}
}

func TestFeishuSign(t *testing.T) {
	sign := feishuSign("1599360473", "demo-secret")
	if sign == "" {
		t.Fatal("empty sign")
	}
	if sign != feishuSign("1599360473", "demo-secret") {
		t.Fatal("sign is not deterministic")
	}
	if sign == feishuSign("1599360474", "demo-secret") {
		t.Fatal("sign should depend on timestamp")
	}
}

func TestHumanFormatting(t *testing.T) {
	cases := map[int64]string{0: "0", 999: "999", 1000: "1K", 1500: "1.5K", 1_500_000: "1.5M", 2_000_000_000: "2B"}
	for input, want := range cases {
		if got := humanTokens(input); got != want {
			t.Fatalf("humanTokens(%d) = %q, want %q", input, got, want)
		}
	}
	if got := humanCount(1234567); got != "1,234,567" {
		t.Fatalf("humanCount = %q", got)
	}
	if got := formatLatency(1500); got != "1.5s" {
		t.Fatalf("formatLatency = %q", got)
	}
	if got := truncateBody("a\nb\r\nc", 10); got != "a b c" {
		t.Fatalf("truncateBody = %q", got)
	}
	if got := humanDuration(15 * time.Minute); got != "15m" {
		t.Fatalf("humanDuration = %q", got)
	}
	if got := humanDuration(90 * time.Minute); got != "1h30m" {
		t.Fatalf("humanDuration = %q", got)
	}
}

func TestConcurrentUsageAndSnapshot(t *testing.T) {
	cfg := testConfig(t, `
alerts:
  enabled: false
daily_report:
  enabled: false
`)
	a := testApp(t, cfg)
	rec := testUsage("codex", "auth-1", "gpt-5.5", false, 0)
	raw, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	const workers = 8
	const iterations = 200
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < iterations; j++ {
				if err := a.handleUsage(raw); err != nil {
					t.Errorf("handle usage: %v", err)
					return
				}
			}
		}()
	}
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < iterations; j++ {
				a.mu.Lock()
				snapshot := cloneState(a.state)
				a.mu.Unlock()
				if snapshot == nil {
					t.Error("nil snapshot")
					return
				}
			}
		}()
	}
	wg.Wait()

	date := rec.RequestedAt.In(cfg.location).Format(dateLayout)
	day := a.state.Days[date]
	if day == nil || day.Total.Requests != workers*iterations {
		t.Fatalf("requests = %+v", day)
	}
}

func TestStatusSnapshot(t *testing.T) {
	cfg := testConfig(t, `webhook: "https://open.feishu.cn/open-apis/bot/v2/hook/secret-token-1234"`)
	a := testApp(t, cfg)
	now := time.Date(2026, 11, 26, 8, 0, 0, 0, cfg.location)
	a.state.day("2026-11-26", now).Total.Requests = 3
	a.state.Auths["auth-1"] = AuthSnap{Name: "main", Provider: "codex", Status: "active"}

	status := a.statusSnapshot(now)
	if status.Today.Requests != 3 {
		t.Fatalf("today requests = %d", status.Today.Requests)
	}
	if len(status.Auths) != 1 {
		t.Fatalf("auths = %+v", status.Auths)
	}
	if strings.Contains(status.Webhook, "secret-token") {
		t.Fatalf("webhook should be masked: %s", status.Webhook)
	}
	if strings.Contains(status.Webhook, "%2A") {
		t.Fatalf("masked webhook should not be URL-escaped: %s", status.Webhook)
	}
	if status.DailyReport.NextRun == "" {
		t.Fatal("next run should be set")
	}
}

func TestSchemaNegotiation(t *testing.T) {
	if got := negotiateSchemaVersion(0); got != 1 {
		t.Fatalf("zero host schema = %d, want 1", got)
	}
	if got := negotiateSchemaVersion(3); got != 3 {
		t.Fatalf("host schema 3 = %d, want 3", got)
	}
	if got := negotiateSchemaVersion(99); got != maxSchemaVersion {
		t.Fatalf("future host schema = %d, want %d", got, maxSchemaVersion)
	}
}
