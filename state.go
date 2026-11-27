package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"
)

const stateVersion = 1

// Bucket aggregates usage for one dimension.
type Bucket struct {
	Requests        int64 `json:"requests"`
	Success         int64 `json:"success"`
	Failed          int64 `json:"failed"`
	InputTokens     int64 `json:"input_tokens"`
	OutputTokens    int64 `json:"output_tokens"`
	ReasoningTokens int64 `json:"reasoning_tokens"`
	CachedTokens    int64 `json:"cached_tokens"`
	TotalTokens     int64 `json:"total_tokens"`
	LatencyMs       int64 `json:"latency_ms"`
	LatencyCount    int64 `json:"latency_count"`
	TTFTMs          int64 `json:"ttft_ms"`
	TTFTCount       int64 `json:"ttft_count"`
}

func (b *Bucket) addSuccess(latency time.Duration) {
	b.Requests++
	b.Success++
	if latency > 0 {
		b.LatencyMs += latency.Milliseconds()
		b.LatencyCount++
	}
}

// DayStats stores one day of usage.
type DayStats struct {
	Date          string             `json:"date"`
	Total         Bucket             `json:"total"`
	ByModel       map[string]*Bucket `json:"by_model"`
	ByProvider    map[string]*Bucket `json:"by_provider"`
	ByAuth        map[string]*Bucket `json:"by_auth"`
	FailureStatus map[string]int64   `json:"failure_status"`
	StartedAt     time.Time          `json:"started_at"`
	UpdatedAt     time.Time          `json:"updated_at"`
}

// AuthSnap is the last observed credential state.
type AuthSnap struct {
	Name           string    `json:"name"`
	Provider       string    `json:"provider"`
	Status         string    `json:"status"`
	StatusMessage  string    `json:"status_message"`
	Disabled       bool      `json:"disabled"`
	Unavailable    bool      `json:"unavailable"`
	Cooling        bool      `json:"cooling"`
	Problem        bool      `json:"problem"`
	ProblemText    string    `json:"problem_text,omitempty"`
	NextRetryAfter time.Time `json:"next_retry_after,omitempty"`
	Email          string    `json:"email,omitempty"`
}

// FailureStreak tracks consecutive failures for provider/auth/model.
type FailureStreak struct {
	Count      int       `json:"count"`
	FirstAt    time.Time `json:"first_at"`
	LastAt     time.Time `json:"last_at"`
	StatusCode int       `json:"status_code"`
	Provider   string    `json:"provider"`
	AuthKey    string    `json:"auth_key"`
	AuthName   string    `json:"auth_name"`
	Model      string    `json:"model"`
	LastBody   string    `json:"last_body,omitempty"`
}

// State is persisted between plugin reloads and service restarts.
type State struct {
	Version           int                       `json:"version"`
	Days              map[string]*DayStats      `json:"days"`
	LastReportDate    string                    `json:"last_report_date,omitempty"`
	LastReportAttempt time.Time                 `json:"last_report_attempt,omitempty"`
	LastAuthCheck     time.Time                 `json:"last_auth_check,omitempty"`
	Auths             map[string]AuthSnap       `json:"auths"`
	AuthLabels        map[string]string         `json:"auth_labels"`
	AlertedAt         map[string]time.Time      `json:"alerted_at"`
	Streaks           map[string]*FailureStreak `json:"streaks"`
}

func newState() *State {
	return &State{
		Version:    stateVersion,
		Days:       make(map[string]*DayStats),
		Auths:      make(map[string]AuthSnap),
		AuthLabels: make(map[string]string),
		AlertedAt:  make(map[string]time.Time),
		Streaks:    make(map[string]*FailureStreak),
	}
}

func (s *State) ensureMaps() {
	if s.Days == nil {
		s.Days = make(map[string]*DayStats)
	}
	if s.Auths == nil {
		s.Auths = make(map[string]AuthSnap)
	}
	if s.AuthLabels == nil {
		s.AuthLabels = make(map[string]string)
	}
	if s.AlertedAt == nil {
		s.AlertedAt = make(map[string]time.Time)
	}
	if s.Streaks == nil {
		s.Streaks = make(map[string]*FailureStreak)
	}
}

func (s *State) day(date string, now time.Time) *DayStats {
	d := s.Days[date]
	if d == nil {
		d = &DayStats{
			Date:          date,
			ByModel:       make(map[string]*Bucket),
			ByProvider:    make(map[string]*Bucket),
			ByAuth:        make(map[string]*Bucket),
			FailureStatus: make(map[string]int64),
			StartedAt:     now,
		}
		s.Days[date] = d
	}
	if d.ByModel == nil {
		d.ByModel = make(map[string]*Bucket)
	}
	if d.ByProvider == nil {
		d.ByProvider = make(map[string]*Bucket)
	}
	if d.ByAuth == nil {
		d.ByAuth = make(map[string]*Bucket)
	}
	if d.FailureStatus == nil {
		d.FailureStatus = make(map[string]int64)
	}
	d.UpdatedAt = now
	return d
}

func bucketFor(m map[string]*Bucket, key string) *Bucket {
	b := m[key]
	if b == nil {
		b = &Bucket{}
		m[key] = b
	}
	return b
}

func (s *State) prune(days int, now time.Time) {
	if days <= 0 || len(s.Days) <= days {
		return
	}
	keys := make([]string, 0, len(s.Days))
	for key := range s.Days {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	cutoff := now.AddDate(0, 0, -days).Format(dateLayout)
	for _, key := range keys {
		if key < cutoff {
			delete(s.Days, key)
		}
	}
}

func loadState(path string) *State {
	state := newState()
	if path == "" {
		return state
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			logWarn("读取状态文件失败，将从空状态开始", map[string]any{"path": path, "error": err.Error()})
		}
		return state
	}
	if err := json.Unmarshal(raw, state); err != nil {
		backup := fmt.Sprintf("%s.bak-%d", path, time.Now().Unix())
		_ = os.Rename(path, backup)
		logWarn("状态文件损坏，已备份并重置", map[string]any{"path": path, "backup": backup, "error": err.Error()})
		return newState()
	}
	state.ensureMaps()
	state.Version = stateVersion
	return state
}

func (s *State) save(path string) error {
	if path == "" {
		return nil
	}
	raw, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		// Windows cannot atomically rename over an existing file.
		if removeErr := os.Remove(path); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
			return err
		}
		return os.Rename(tmp, path)
	}
	return nil
}

type daySummary struct {
	Date            string  `json:"date"`
	Requests        int64   `json:"requests"`
	Success         int64   `json:"success"`
	Failed          int64   `json:"failed"`
	SuccessRate     float64 `json:"success_rate"`
	InputTokens     int64   `json:"input_tokens"`
	OutputTokens    int64   `json:"output_tokens"`
	ReasoningTokens int64   `json:"reasoning_tokens"`
	CachedTokens    int64   `json:"cached_tokens"`
	TotalTokens     int64   `json:"total_tokens"`
	AvgLatencyMs    float64 `json:"avg_latency_ms"`
}

func cloneState(src *State) *State {
	if src == nil {
		return nil
	}
	out := *src
	out.Days = make(map[string]*DayStats, len(src.Days))
	for key, day := range src.Days {
		out.Days[key] = cloneDay(day)
	}
	out.Auths = make(map[string]AuthSnap, len(src.Auths))
	for key, snap := range src.Auths {
		out.Auths[key] = snap
	}
	out.AuthLabels = make(map[string]string, len(src.AuthLabels))
	for key, value := range src.AuthLabels {
		out.AuthLabels[key] = value
	}
	out.AlertedAt = make(map[string]time.Time, len(src.AlertedAt))
	for key, value := range src.AlertedAt {
		out.AlertedAt[key] = value
	}
	out.Streaks = make(map[string]*FailureStreak, len(src.Streaks))
	for key, streak := range src.Streaks {
		if streak == nil {
			continue
		}
		copied := *streak
		out.Streaks[key] = &copied
	}
	return &out
}

func cloneDay(src *DayStats) *DayStats {
	if src == nil {
		return nil
	}
	out := *src
	out.ByModel = cloneBucketMap(src.ByModel)
	out.ByProvider = cloneBucketMap(src.ByProvider)
	out.ByAuth = cloneBucketMap(src.ByAuth)
	out.FailureStatus = make(map[string]int64, len(src.FailureStatus))
	for key, value := range src.FailureStatus {
		out.FailureStatus[key] = value
	}
	return &out
}

func cloneBucketMap(src map[string]*Bucket) map[string]*Bucket {
	out := make(map[string]*Bucket, len(src))
	for key, bucket := range src {
		if bucket == nil {
			continue
		}
		copied := *bucket
		out[key] = &copied
	}
	return out
}

func summarize(date string, b Bucket) daySummary {
	out := daySummary{
		Date:            date,
		Requests:        b.Requests,
		Success:         b.Success,
		Failed:          b.Failed,
		InputTokens:     b.InputTokens,
		OutputTokens:    b.OutputTokens,
		ReasoningTokens: b.ReasoningTokens,
		CachedTokens:    b.CachedTokens,
		TotalTokens:     b.TotalTokens,
	}
	if b.Requests > 0 {
		out.SuccessRate = float64(b.Success) / float64(b.Requests)
	}
	if b.LatencyCount > 0 {
		out.AvgLatencyMs = float64(b.LatencyMs) / float64(b.LatencyCount)
	}
	return out
}
