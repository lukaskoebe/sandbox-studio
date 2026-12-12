package agentmem

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/lukaskoebe/sandbox-studio/internal/store"
	"github.com/lukaskoebe/sandbox-studio/internal/teammates"
)

// LLM is a provider's utility model as extraction uses it.
type LLM interface {
	Complete(ctx context.Context, r Request) (Response, error)
}

// Request is one completion.
type Request struct {
	System    string
	User      string
	Schema    map[string]any // the JSON schema of the answer; used where the API enforces it
	MaxTokens int
}

// Response is a completion's text and token usage.
type Response struct {
	Text         string
	InputTokens  int
	OutputTokens int
}

// UtilityModel is the small model extraction calls, with its price in USD per million
// tokens when known.
type UtilityModel struct {
	Provider     string  `json:"provider,omitempty" doc:"The provider's name"`
	Kind         string  `json:"kind"`
	Model        string  `json:"model"`
	PriceInPerM  float64 `json:"priceInPerM,omitempty"`
	PriceOutPerM float64 `json:"priceOutPerM,omitempty"`
	Priced       bool    `json:"priced"`
	Note         string  `json:"note,omitempty"`
}

// cost is the price of a call in USD × 10^6, rounded up: a call with tokens at a known price
// costs at least one, so no price makes calls free.
func (m UtilityModel) cost(in, out int) int64 {
	return int64(math.Ceil(float64(in)*m.PriceInPerM + float64(out)*m.PriceOutPerM))
}

// Cost is the price of a call in USD × 10^6; 0 for a model without a known price.
func (m UtilityModel) Cost(in, out int) int64 { return m.cost(in, out) }

// Priced is m with the environment's own price for its model (pricing.yaml of its repository,
// or Settings → Providers), when it has one and m is billed by the token: an API's model or an
// OpenAI-compatible endpoint's. A subscription's calls stay capped by number. The price takes the
// place of Studio's own, and prices a model Studio knows none for.
func Priced(ctx context.Context, st *store.Store, env string, m UtilityModel) UtilityModel {
	if st == nil || m.Model == "" || !billedByToken(m.Kind) {
		return m
	}
	prices, err := st.ModelPrices(ctx, env)
	if err != nil {
		return m
	}
	for _, p := range prices {
		if p.Model == m.Model {
			m.PriceInPerM, m.PriceOutPerM, m.Priced, m.Note = p.Input, p.Output, true, "the environment's price"
		}
	}
	return m
}

// ErrNoUtility means the provider has no utility model Studio can call.
var ErrNoUtility = errors.New("no utility model for this provider")

// ErrLowMemory means a call would start a utility VM the host has no memory for; it is tried
// again later.
var ErrLowMemory = errors.New("too little free memory to start the utility VM")

func billedByToken(kind string) bool {
	switch kind {
	case teammates.KindAnthropicAPI, teammates.KindOpenAIAPI, teammates.KindOpenAICompatible:
		return true
	}
	return false
}

// PricedModels are the models of the environment's providers that a price of its own applies
// to (Priced): those billed by the token, whether or not their key was added yet.
func PricedModels(ctx context.Context, st *store.Store, env string) (map[string]bool, error) {
	ps, err := st.Providers(ctx, env)
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, p := range ps {
		if m, ok := utilityModelOf(p); ok && billedByToken(m.Kind) {
			out[m.Model] = true
		}
	}
	return out, nil
}

// UtilityFor is the utility model of a provider; ok is false for a kind without one, for an
// endpoint without a model, and for a provider whose key or login was never added, since its
// calls would carry no credential.
func UtilityFor(p store.Provider) (UtilityModel, bool) {
	m, ok := utilityModelOf(p)
	if ok && p.SecretID == "" {
		return UtilityModel{Kind: p.Kind, Note: "the provider has no key yet"}, false
	}
	return m, ok
}

// utilityModelOf is the utility model of a provider kind, whether or not its key is there.
func utilityModelOf(p store.Provider) (UtilityModel, bool) {
	switch p.Kind {
	case teammates.KindAnthropicAPI:
		return UtilityModel{Kind: p.Kind, Model: "claude-haiku-4-5", PriceInPerM: 1, PriceOutPerM: 5, Priced: true}, true
	case teammates.KindOpenAIAPI:
		// TODO verify (S7): gpt-6-luna is OpenAI's small model per third-party listings;
		// confirm the ID and price against the API before relying on it. S7 needed no
		// credentials, so it couldn't; Codex 0.162.1 itself titles chats with gpt-5.6-luna.
		return UtilityModel{Kind: p.Kind, Model: "gpt-6-luna", PriceInPerM: 0.10, PriceOutPerM: 0.50, Priced: true}, true
	case teammates.KindOpenAICompatible:
		return UtilityModel{Kind: p.Kind, Model: p.Model, Note: "the endpoint's single model; price unknown, so calls are capped instead"}, p.Model != "" && p.BaseURL != ""
	case teammates.KindClaudeSubscription:
		// Called as `claude -p --model haiku` in the provider's utility VM (login package). The
		// subscription has no known price, so calls are capped by number instead.
		return UtilityModel{Kind: p.Kind, Model: "haiku", Note: "a one-shot Claude Code call in the utility VM; capped by calls"}, true
	case teammates.KindChatGPTSubscription:
		// Called as `codex exec -m gpt-6-luna` in the provider's utility VM (login package).
		return UtilityModel{Kind: p.Kind, Model: "gpt-6-luna", Note: "a one-shot Codex call in the utility VM; capped by calls"}, true
	default:
		return UtilityModel{Kind: p.Kind, Note: "no utility model for this kind"}, false
	}
}

// DefaultUtility returns a client for the provider's utility model, calling the provider
// directly from the host with the real key. Subscriptions are not called this way: the login
// package runs their CLIs in a VM, and it supplies their client to the service's Utility.
func DefaultUtility(p store.Provider, key string) (LLM, UtilityModel, error) {
	m, ok := UtilityFor(p)
	if !ok {
		return nil, m, ErrNoUtility
	}
	hc := &http.Client{Timeout: 90 * time.Second}
	switch p.Kind {
	case teammates.KindAnthropicAPI:
		return &anthropicLLM{httpc: hc, url: "https://api.anthropic.com/v1/messages", key: key, model: m.Model}, m, nil
	case teammates.KindOpenAIAPI:
		return &openAILLM{httpc: hc, url: "https://api.openai.com/v1/responses", key: key, model: m.Model}, m, nil
	case teammates.KindOpenAICompatible:
		return &chatLLM{httpc: hc, url: strings.TrimRight(p.BaseURL, "/") + "/chat/completions", key: key, model: m.Model}, m, nil
	default:
		return nil, m, ErrNoUtility
	}
}

// post sends a JSON request and decodes the answer. The key never appears in an error:
// bodies are cut short and scrubbed.
func post(ctx context.Context, hc *http.Client, url, key string, header http.Header, body, out any) error {
	b, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header = header
	req.Header.Set("Content-Type", "application/json")
	resp, err := hc.Do(req)
	if err != nil {
		return errors.New(scrub(err.Error(), key))
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return errors.New(scrub(err.Error(), key))
	}
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("%s: %s", resp.Status, scrub(truncate(string(data), 300), key))
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("decoding the answer: %w", err)
	}
	return nil
}

func scrub(s, key string) string {
	if key != "" {
		s = strings.ReplaceAll(s, key, "[key]")
	}
	return s
}

type anthropicLLM struct {
	httpc      *http.Client
	url        string
	key, model string
}

func (l *anthropicLLM) Complete(ctx context.Context, r Request) (Response, error) {
	h := http.Header{}
	h.Set("x-api-key", l.key)
	h.Set("anthropic-version", "2023-06-01")
	var out struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		Usage struct {
			InputTokens  int `json:"input_tokens"`
			OutputTokens int `json:"output_tokens"`
		} `json:"usage"`
	}
	// The schema is in the prompt and enforced by validation; Messages API structured
	// outputs are not relied on.
	err := post(ctx, l.httpc, l.url, l.key, h, map[string]any{
		"model": l.model, "max_tokens": r.MaxTokens, "system": r.System,
		"messages": []map[string]any{{"role": "user", "content": r.User}},
	}, &out)
	res := Response{InputTokens: out.Usage.InputTokens, OutputTokens: out.Usage.OutputTokens}
	for _, c := range out.Content {
		if c.Type == "text" {
			res.Text += c.Text
		}
	}
	return res, err
}

type openAILLM struct {
	httpc      *http.Client
	url        string
	key, model string
}

func (l *openAILLM) Complete(ctx context.Context, r Request) (Response, error) {
	h := http.Header{}
	h.Set("Authorization", "Bearer "+l.key)
	var out struct {
		Output []struct {
			Type    string `json:"type"`
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		} `json:"output"`
		Usage struct {
			InputTokens  int `json:"input_tokens"`
			OutputTokens int `json:"output_tokens"`
		} `json:"usage"`
	}
	body := map[string]any{
		"model": l.model, "instructions": r.System, "input": r.User, "max_output_tokens": r.MaxTokens, "store": false,
	}
	if r.Schema != nil {
		body["text"] = map[string]any{"format": map[string]any{"type": "json_schema", "name": "facts", "schema": r.Schema, "strict": true}}
	}
	err := post(ctx, l.httpc, l.url, l.key, h, body, &out)
	res := Response{InputTokens: out.Usage.InputTokens, OutputTokens: out.Usage.OutputTokens}
	for _, o := range out.Output {
		for _, c := range o.Content {
			if c.Type == "output_text" {
				res.Text += c.Text
			}
		}
	}
	return res, err
}

// chatLLM is an OpenAI-compatible Chat Completions endpoint.
type chatLLM struct {
	httpc      *http.Client
	url        string
	key, model string
}

func (l *chatLLM) Complete(ctx context.Context, r Request) (Response, error) {
	h := http.Header{}
	if l.key != "" {
		h.Set("Authorization", "Bearer "+l.key)
	}
	var out struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
		Usage struct {
			PromptTokens     int `json:"prompt_tokens"`
			CompletionTokens int `json:"completion_tokens"`
		} `json:"usage"`
	}
	err := post(ctx, l.httpc, l.url, l.key, h, map[string]any{
		"model": l.model, "max_tokens": r.MaxTokens,
		"messages": []map[string]any{{"role": "system", "content": r.System}, {"role": "user", "content": r.User}},
	}, &out)
	res := Response{InputTokens: out.Usage.PromptTokens, OutputTokens: out.Usage.CompletionTokens}
	if len(out.Choices) > 0 {
		res.Text = out.Choices[0].Message.Content
	}
	return res, err
}
