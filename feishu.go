package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type hostHTTPRequest struct {
	Method  string              `json:"method"`
	URL     string              `json:"url"`
	Headers map[string][]string `json:"headers,omitempty"`
	Body    []byte              `json:"body,omitempty"`
}

type hostHTTPResponse struct {
	StatusCode int                 `json:"StatusCode"`
	Headers    map[string][]string `json:"Headers"`
	Body       []byte              `json:"Body"`
}

func sendCard(cfg Config, card map[string]any) error {
	if strings.TrimSpace(cfg.Webhook) == "" {
		return fmt.Errorf("webhook 未配置")
	}
	payload := map[string]any{
		"msg_type": "interactive",
		"card":     card,
	}
	if cfg.Secret != "" {
		timestamp := strconv.FormatInt(time.Now().Unix(), 10)
		payload["timestamp"] = timestamp
		payload["sign"] = feishuSign(timestamp, cfg.Secret)
	}

	var lastErr error
	backoff := time.Second
	for attempt := 1; attempt <= 3; attempt++ {
		lastErr = postWebhook(cfg.Webhook, payload)
		if lastErr == nil {
			return nil
		}
		if attempt < 3 {
			time.Sleep(backoff)
			backoff *= 2
		}
	}
	return lastErr
}

func postWebhook(webhook string, payload map[string]any) error {
	parsed, err := url.Parse(webhook)
	if err != nil || parsed.Host == "" {
		return fmt.Errorf("webhook 地址无效")
	}
	if parsed.Scheme != "https" && parsed.Scheme != "http" {
		return fmt.Errorf("webhook 仅支持 http/https")
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}

	raw, err := callHost("host.http.do", hostHTTPRequest{
		Method: "POST",
		URL:    webhook,
		Headers: map[string][]string{
			"Content-Type": {"application/json; charset=utf-8"},
		},
		Body: body,
	})
	if err != nil {
		return err
	}

	var resp hostHTTPResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		return fmt.Errorf("decode webhook response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("webhook HTTP %d: %s", resp.StatusCode, truncateBody(string(resp.Body), 200))
	}

	var parsedBody map[string]any
	if len(resp.Body) > 0 {
		_ = json.Unmarshal(resp.Body, &parsedBody)
	}
	if code, ok := numericField(parsedBody, "code", "StatusCode", "status_code"); ok && code != 0 {
		return fmt.Errorf("飞书返回错误 code=%d: %s", code, truncateBody(string(resp.Body), 200))
	}
	return nil
}

func numericField(body map[string]any, keys ...string) (int64, bool) {
	for _, key := range keys {
		value, ok := body[key]
		if !ok {
			continue
		}
		switch typed := value.(type) {
		case float64:
			return int64(typed), true
		case int64:
			return typed, true
		case int:
			return int64(typed), true
		case json.Number:
			if parsed, err := typed.Int64(); err == nil {
				return parsed, true
			}
		}
	}
	return 0, false
}

// feishuSign computes the Feishu custom bot signature:
// base64(hmac_sha256(key = timestamp + "\n" + secret, data = "")).
func feishuSign(timestamp, secret string) string {
	mac := hmac.New(sha256.New, []byte(timestamp+"\n"+secret))
	mac.Write([]byte{})
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}
