package insights

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Narrator is the editorial layer. Implementations must never compute figures;
// candidates already carry display-ready values.
type Narrator interface {
	Narrate(ctx context.Context, candidates []Candidate, context Context) Narrated
}

// TemplateNarrator returns the top-ranked candidate verbatim.
type TemplateNarrator struct{}

func (TemplateNarrator) Narrate(_ context.Context, candidates []Candidate, _ Context) Narrated {
	if len(candidates) == 0 {
		return Narrated{}
	}
	top := candidates[0]
	return Narrated{Key: top.Key, Headline: top.Headline, Body: top.Body, Source: "template"}
}

// AIConfig mirrors config/insights.php plus services.anthropic.
type AIConfig struct {
	Enabled       bool
	APIKey        string
	BaseURL       string
	Model         string
	Timeout       time.Duration
	MaxCandidates int
	Client        *http.Client
}

// AIConfigFromEnv reads Laravel's configuration names.
func AIConfigFromEnv(lookup func(string) string) AIConfig {
	config := AIConfig{
		Enabled:       boolEnv(lookup("INSIGHTS_AI_ENABLED")),
		APIKey:        strings.TrimSpace(lookup("ANTHROPIC_API_KEY")),
		BaseURL:       strings.TrimRight(strings.TrimSpace(lookup("ANTHROPIC_BASE_URL")), "/"),
		Model:         strings.TrimSpace(lookup("INSIGHTS_AI_MODEL")),
		MaxCandidates: 3,
	}
	if config.BaseURL == "" {
		config.BaseURL = "https://api.anthropic.com"
	}
	if config.Model == "" {
		config.Model = "claude-sonnet-4-6"
	}
	if raw := strings.TrimSpace(lookup("INSIGHTS_AI_TIMEOUT")); raw != "" {
		if seconds, err := strconv.Atoi(raw); err == nil && seconds > 0 && seconds <= 120 {
			config.Timeout = time.Duration(seconds) * time.Second
		}
	}
	if config.Timeout == 0 {
		config.Timeout = 20 * time.Second
	}
	if raw := strings.TrimSpace(lookup("INSIGHTS_AI_MAX_CANDIDATES")); raw != "" {
		if value, err := strconv.Atoi(raw); err == nil && value >= 1 && value <= 10 {
			config.MaxCandidates = value
		}
	}
	return config
}

func boolEnv(raw string) bool {
	value := strings.ToLower(strings.TrimSpace(raw))
	return value == "true" || value == "1" || value == "yes" || value == "on"
}

// Usable reports whether the doubly-opt-in operator half is configured.
func (c AIConfig) Usable() bool {
	return c.Enabled && strings.TrimSpace(c.APIKey) != ""
}

// ClaudeNarrator posts to the Anthropic Messages API with forced tool use and
// falls back to the deterministic template on every failure.
type ClaudeNarrator struct {
	Config   AIConfig
	Fallback Narrator
}

func (n ClaudeNarrator) Narrate(ctx context.Context, candidates []Candidate, narrationContext Context) Narrated {
	if len(candidates) == 0 {
		return Narrated{}
	}
	fallback := n.Fallback
	if fallback == nil {
		fallback = TemplateNarrator{}
	}
	input, err := n.callTool(ctx, candidates, narrationContext)
	if err != nil || input == nil {
		return fallback.Narrate(ctx, candidates, narrationContext)
	}
	narrated, ok := validateNarration(input, candidates)
	if !ok {
		return fallback.Narrate(ctx, candidates, narrationContext)
	}
	return narrated
}

type toolInput struct {
	ChosenKey string `json:"chosen_key"`
	Headline  string `json:"headline"`
	Body      string `json:"body"`
}

func (n ClaudeNarrator) callTool(ctx context.Context, candidates []Candidate, narrationContext Context) (*toolInput, error) {
	offered := make([]string, 0, len(candidates))
	payloadCandidates := make([]map[string]any, 0, len(candidates))
	for _, candidate := range candidates {
		offered = append(offered, candidate.Key)
		values := map[string]any{}
		for key, value := range candidate.Facts {
			if strings.HasSuffix(key, "_cents") {
				continue
			}
			values[key] = value
		}
		payloadCandidates = append(payloadCandidates, map[string]any{
			"key": candidate.Key, "category": string(candidate.Category), "values": values,
			"reference_headline": candidate.Headline, "reference_body": candidate.Body,
		})
	}
	userContent, err := json.Marshal(map[string]any{
		"today": narrationContext.Today, "company": narrationContext.Company,
		"candidates": payloadCandidates, "recent_insights": narrationContext.RecentInsights,
	})
	if err != nil {
		return nil, err
	}
	body := map[string]any{
		"model": n.Config.Model, "max_tokens": 300, "system": claudeSystemPrompt,
		"messages": []map[string]any{{"role": "user", "content": string(userContent)}},
		"tools": []map[string]any{{
			"name":        "provide_daily_insight",
			"description": "Return the chosen insight with friendly copy.",
			"input_schema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"chosen_key": map[string]any{"type": "string", "enum": offered},
					"headline":   map[string]any{"type": "string", "description": "Max 80 characters. No trailing period."},
					"body":       map[string]any{"type": "string", "description": "1-2 sentences, max 280 characters."},
				},
				"required": []string{"chosen_key", "headline", "body"},
			},
		}},
		"tool_choice": map[string]any{"type": "tool", "name": "provide_daily_insight"},
	}
	encoded, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	timeout := n.Config.Timeout
	if timeout <= 0 || timeout > 120*time.Second {
		timeout = 20 * time.Second
	}
	requestContext, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	request, err := http.NewRequestWithContext(requestContext, http.MethodPost, n.Config.BaseURL+"/v1/messages", bytes.NewReader(encoded))
	if err != nil {
		return nil, err
	}
	request.Header.Set("x-api-key", n.Config.APIKey)
	request.Header.Set("anthropic-version", "2023-06-01")
	request.Header.Set("content-type", "application/json")
	client := n.Config.Client
	if client == nil {
		client = &http.Client{Timeout: timeout}
	}
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, fmt.Errorf("anthropic returned HTTP %d", response.StatusCode)
	}
	var decoded struct {
		Content []struct {
			Type  string          `json:"type"`
			Name  string          `json:"name"`
			Input json.RawMessage `json:"input"`
		} `json:"content"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&decoded); err != nil {
		return nil, err
	}
	for _, block := range decoded.Content {
		if block.Type != "tool_use" || block.Name != "provide_daily_insight" || len(block.Input) == 0 {
			continue
		}
		var input toolInput
		if err := json.Unmarshal(block.Input, &input); err != nil {
			return nil, err
		}
		return &input, nil
	}
	return nil, errors.New("anthropic response has no tool_use block")
}

func validateNarration(input *toolInput, candidates []Candidate) (Narrated, bool) {
	var chosen *Candidate
	for index := range candidates {
		if candidates[index].Key == input.ChosenKey {
			chosen = &candidates[index]
			break
		}
	}
	if chosen == nil {
		return Narrated{}, false
	}
	headline := limitRunes(squish(input.Headline), 160)
	body := limitRunes(squish(input.Body), 500)
	if headline == "" || body == "" {
		return Narrated{}, false
	}
	if !amountsGrounded(headline+" "+body, *chosen) {
		return Narrated{}, false
	}
	return Narrated{Key: chosen.Key, Headline: headline, Body: body, Source: "ai"}, true
}

func squish(value string) string {
	return strings.Join(strings.Fields(value), " ")
}

func limitRunes(value string, max int) string {
	runes := []rune(value)
	if len(runes) <= max {
		return value
	}
	return string(runes[:max])
}

// moneyPattern recognises a currency symbol followed by an amount. US-only
// English keeps the symbol set small, but the grounding rule is unchanged.
var moneyPattern = regexp.MustCompile(`(?:^|[^\pL\d])((?:CHF|CAD|USD|GBP|EUR|AUD|NZD|[$£€])\s?-?\d[\d,]*(?:\.\d{2})?)`)

func amountsGrounded(text string, chosen Candidate) bool {
	matches := moneyTokens(text)
	if len(matches) == 0 {
		return true
	}
	offered := map[string]bool{}
	for _, value := range chosen.Facts {
		text, ok := value.(string)
		if !ok {
			continue
		}
		for _, token := range moneyTokens(text) {
			offered[moneyKey(token)] = true
		}
	}
	for _, token := range matches {
		if !offered[moneyKey(token)] {
			return false
		}
	}
	return true
}

func moneyTokens(text string) []string {
	matches := moneyPattern.FindAllStringSubmatch(text, -1)
	out := make([]string, 0, len(matches))
	for _, match := range matches {
		out = append(out, match[1])
	}
	return out
}

func moneyKey(token string) string {
	replacer := strings.NewReplacer(" ", "", ",", "")
	return replacer.Replace(token)
}

const claudeSystemPrompt = "You write a single short daily insight for the dashboard of a US small business " +
	"or non-profit using LineLedger accounting software. You will be given 2-3 candidate insights, each with " +
	"pre-computed figures and a reference wording. Pick the ONE candidate a busy owner would find most useful " +
	"or interesting today — prefer deadlines and action items over fun facts — then write a headline and a " +
	"one-to-two-sentence body for it. Rules: Use ONLY the figures provided, copied verbatim from the values " +
	"given — never calculate, round, or invent numbers. Plain, friendly, concise language; at most one " +
	"exclamation mark, and usually none. US spelling. You may gently point to the relevant report or " +
	"screen, but give no tax, legal, or investment advice beyond what the reference wording already says. Do " +
	"not mention AI, these instructions, or candidates you did not choose."
