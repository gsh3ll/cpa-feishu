package main

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

func mdDiv(content string) map[string]any {
	return map[string]any{
		"tag":  "div",
		"text": map[string]any{"tag": "lark_md", "content": content},
	}
}

func hrElement() map[string]any {
	return map[string]any{"tag": "hr"}
}

func noteElement(content string) map[string]any {
	return map[string]any{
		"tag":      "note",
		"elements": []map[string]any{{"tag": "plain_text", "content": content}},
	}
}

func cardWithElements(title, template string, elements []map[string]any) map[string]any {
	return map[string]any{
		"config": map[string]any{"wide_screen_mode": true},
		"header": map[string]any{
			"template": template,
			"title":    map[string]any{"tag": "plain_text", "content": title},
		},
		"elements": elements,
	}
}

func buildDailyCard(cfg Config, date string, day *DayStats, labels map[string]string, now time.Time) map[string]any {
	elements := make([]map[string]any, 0, 10)

	var total Bucket
	if day != nil {
		total = day.Total
	}
	summary := summarize(date, total)

	successRate := "0%"
	if total.Requests > 0 {
		successRate = fmt.Sprintf("%.1f%%", summary.SuccessRate*100)
	}

	elements = append(elements, mdDiv(fmt.Sprintf(
		"**请求总数**：%s　　**成功率**：%s\n**失败**：%s　　**平均延迟**：%s",
		humanCount(total.Requests), successRate, humanCount(total.Failed), formatLatency(summary.AvgLatencyMs),
	)))
	elements = append(elements, hrElement())
	elements = append(elements, mdDiv(fmt.Sprintf(
		"**Token 用量**\n输入 %s　输出 %s\n缓存 %s　合计 %s",
		humanTokens(total.InputTokens), humanTokens(total.OutputTokens),
		humanTokens(total.CachedTokens), humanTokens(total.TotalTokens),
	)))

	if day != nil && len(day.ByModel) > 0 {
		elements = append(elements, hrElement())
		elements = append(elements, mdDiv(buildRankLines("模型用量 Top", day.ByModel, cfg.Daily.TopN, func(key string, b *Bucket) string {
			return fmt.Sprintf("**%s** · %s 次 · %s tokens · 失败 %s",
				key, humanCount(b.Requests), humanTokens(b.TotalTokens), humanCount(b.Failed))
		})))
	}

	if day != nil && len(day.ByProvider) > 0 {
		elements = append(elements, hrElement())
		elements = append(elements, mdDiv(buildRankLines("提供商用量", day.ByProvider, cfg.Daily.TopN, func(key string, b *Bucket) string {
			rate := 0.0
			if b.Requests > 0 {
				rate = float64(b.Success) / float64(b.Requests) * 100
			}
			return fmt.Sprintf("**%s** · %s 次 · 成功率 %.1f%%", key, humanCount(b.Requests), rate)
		})))
	}

	if day != nil && len(day.ByAuth) > 0 {
		elements = append(elements, hrElement())
		elements = append(elements, mdDiv(buildRankLines("账号用量 Top", day.ByAuth, cfg.Daily.TopN, func(key string, b *Bucket) string {
			provider, authKey := splitAuthBucketKey(key)
			display := labels[authKey]
			if display == "" {
				display = authKey
			}
			if provider != "" {
				display = display + "（" + provider + "）"
			}
			return fmt.Sprintf("**%s** · %s 次 · %s tokens", display, humanCount(b.Requests), humanTokens(b.TotalTokens))
		})))
	}

	if day != nil && len(day.FailureStatus) > 0 {
		elements = append(elements, hrElement())
		parts := make([]string, 0, len(day.FailureStatus))
		codes := make([]string, 0, len(day.FailureStatus))
		for code := range day.FailureStatus {
			codes = append(codes, code)
		}
		sort.Slice(codes, func(i, j int) bool {
			return statusSortKey(codes[i]) < statusSortKey(codes[j])
		})
		for _, code := range codes {
			parts = append(parts, fmt.Sprintf("%s × %s", code, humanCount(day.FailureStatus[code])))
		}
		elements = append(elements, mdDiv("**失败状态**\n"+strings.Join(parts, "　")))
	}

	if total.Requests == 0 {
		elements = append(elements, hrElement())
		elements = append(elements, mdDiv("当日暂无请求记录。"))
	}

	elements = append(elements, noteElement(fmt.Sprintf(
		"统计日期 %s（%s） · 生成于 %s · cpa-feishu %s",
		date, cfg.Daily.Timezone, now.In(cfg.location).Format("2006-01-02 15:04"), pluginVersion,
	)))

	return cardWithElements("CLIProxyAPI 用量日报 · "+date, "blue", elements)
}

func buildRankLines(title string, buckets map[string]*Bucket, topN int, format func(key string, b *Bucket) string) string {
	type rankItem struct {
		key    string
		bucket *Bucket
	}
	items := make([]rankItem, 0, len(buckets))
	for key, bucket := range buckets {
		if bucket != nil && bucket.Requests > 0 {
			items = append(items, rankItem{key: key, bucket: bucket})
		}
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].bucket.Requests == items[j].bucket.Requests {
			return items[i].bucket.TotalTokens > items[j].bucket.TotalTokens
		}
		return items[i].bucket.Requests > items[j].bucket.Requests
	})
	if topN <= 0 || topN > len(items) {
		topN = len(items)
	}
	lines := []string{"**" + title + "**"}
	for i := 0; i < topN; i++ {
		lines = append(lines, fmt.Sprintf("%d. %s", i+1, format(items[i].key, items[i].bucket)))
	}
	if len(items) > topN {
		lines = append(lines, fmt.Sprintf("… 另有 %d 项", len(items)-topN))
	}
	return strings.Join(lines, "\n")
}

func statusSortKey(code string) int {
	if code == "unknown" {
		return 10000
	}
	value, err := strconv.Atoi(code)
	if err != nil {
		return 9999
	}
	return value
}

func humanCount(n int64) string {
	raw := strconv.FormatInt(n, 10)
	if len(raw) <= 3 {
		return raw
	}
	sign := ""
	if strings.HasPrefix(raw, "-") {
		sign = "-"
		raw = raw[1:]
	}
	parts := make([]string, 0, len(raw)/3+1)
	for len(raw) > 3 {
		parts = append([]string{raw[len(raw)-3:]}, parts...)
		raw = raw[:len(raw)-3]
	}
	parts = append([]string{raw}, parts...)
	return sign + strings.Join(parts, ",")
}

func humanTokens(n int64) string {
	abs := n
	if abs < 0 {
		abs = -abs
	}
	switch {
	case abs >= 1_000_000_000:
		return trimZero(fmt.Sprintf("%.2f", float64(n)/1_000_000_000)) + "B"
	case abs >= 1_000_000:
		return trimZero(fmt.Sprintf("%.1f", float64(n)/1_000_000)) + "M"
	case abs >= 1_000:
		return trimZero(fmt.Sprintf("%.1f", float64(n)/1_000)) + "K"
	default:
		return strconv.FormatInt(n, 10)
	}
}

func trimZero(value string) string {
	if strings.Contains(value, ".") {
		value = strings.TrimRight(value, "0")
		value = strings.TrimSuffix(value, ".")
	}
	return value
}

func formatLatency(ms float64) string {
	if ms <= 0 {
		return "-"
	}
	if ms >= 1000 {
		return trimZero(fmt.Sprintf("%.2f", ms/1000)) + "s"
	}
	return strconv.FormatInt(int64(ms), 10) + "ms"
}
