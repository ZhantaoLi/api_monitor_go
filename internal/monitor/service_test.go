package monitor

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"

	"api_monitor/internal/store/sqlite"
)

func TestFilterModelsBySelection(t *testing.T) {
	all := []string{"gpt-4o", "gpt-4.1", "claude-3-7", "gemini-2.5-pro"}

	gotAll := filterModelsBySelection(all, nil)
	if len(gotAll) != len(all) {
		t.Fatalf("empty selection should keep all models, got=%d want=%d", len(gotAll), len(all))
	}

	got := filterModelsBySelection(all, []string{"gemini-2.5-pro", "gpt-4o"})
	want := []string{"gpt-4o", "gemini-2.5-pro"}
	if len(got) != len(want) {
		t.Fatalf("unexpected filtered length: got=%d want=%d", len(got), len(want))
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("unexpected filtered order/value at %d: got=%s want=%s", i, got[i], want[i])
		}
	}
}

func TestHTTPJSONReadsSmallResponseFully(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"message":"hello"}`))
	}))
	defer server.Close()

	res, err := httpJSON(server.Client(), http.MethodGet, server.URL, nil, nil)
	if err != nil {
		t.Fatalf("httpJSON failed: %v", err)
	}
	if res.Text != `{"ok":true,"message":"hello"}` {
		t.Fatalf("unexpected response text: %q", res.Text)
	}
	body, ok := res.JSONBody.(map[string]any)
	if !ok {
		t.Fatalf("expected parsed JSON body, got=%T", res.JSONBody)
	}
	if body["message"] != "hello" {
		t.Fatalf("unexpected message: %v", body["message"])
	}
}

func TestHTTPJSONLimitsLargeResponseBody(t *testing.T) {
	largeBody := strings.Repeat("a", (6 << 20))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte(largeBody))
	}))
	defer server.Close()

	res, err := httpJSON(server.Client(), http.MethodGet, server.URL, nil, nil)
	if err != nil {
		t.Fatalf("httpJSON failed: %v", err)
	}
	if len(res.Text) != 5<<20 {
		t.Fatalf("response length=%d, want=%d", len(res.Text), 5<<20)
	}
}

func TestChooseRoute_GPT5FamilyUsesResponses(t *testing.T) {
	ms := &MonitorService{}
	cases := []string{
		"share/gpt-5",
		"share/gpt-5-mini",
		"share/gpt-5.4-mini",
		"share/gpt-5-chat-latest",
	}

	for _, modelID := range cases {
		if got := ms.chooseRoute(modelID); got != "responses" {
			t.Fatalf("chooseRoute(%q)=%q, want responses", modelID, got)
		}
	}
}

func TestShouldRetryResponsesForChatFailure(t *testing.T) {
	if !shouldRetryResponsesForChatFailure("share/gpt-5-mini", 500, "chat endpoint disabled") {
		t.Fatalf("expected GPT-5 family to retry responses without hint text")
	}
	if !shouldRetryResponsesForChatFailure("share/gpt-4o", 400, "please use /v1/responses instead") {
		t.Fatalf("expected explicit responses hint to retry for non GPT-5 models")
	}
	if shouldRetryResponsesForChatFailure("share/gpt-4o", 500, "chat endpoint disabled") {
		t.Fatalf("did not expect retry for non GPT-5 model without responses hint")
	}
}

func TestDetectOne_GPT5FamilyUsesResponsesEndpoint(t *testing.T) {
	var chatCalls int
	var responsesCalls int

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/chat/completions":
			chatCalls++
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusInternalServerError)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"error": map[string]any{"message": "chat temporarily unavailable"},
			})
		case "/v1/responses":
			responsesCalls++
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"output": []map[string]any{{
					"type": "message",
					"content": []map[string]any{{
						"type": "output_text",
						"text": "OK",
					}},
				}},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	ms := &MonitorService{}
	target := &sqlite.Target{
		Name:                         "share",
		BaseURL:                      server.URL,
		APIKey:                       "secret",
		TimeoutS:                     5,
		VerifySSL:                    true,
		Prompt:                       "reply with OK",
		AnthropicVersion:             "2025-09-29",
		VisitorChannelActionsEnabled: false,
	}

	result := ms.detectOne(target, "share/gpt-5-mini", server.Client(), 0)

	if !result.Success {
		t.Fatalf("expected success via responses route, got error=%v", result.Error)
	}
	if chatCalls != 0 {
		t.Fatalf("did not expect chat endpoint to be used, calls=%d", chatCalls)
	}
	if responsesCalls == 0 {
		t.Fatalf("expected responses endpoint to be attempted")
	}
	if result.Route != "responses" {
		t.Fatalf("unexpected route=%q, want responses", result.Route)
	}
	if result.Endpoint != "responses" {
		t.Fatalf("unexpected endpoint=%q, want responses", result.Endpoint)
	}
}

func TestUTLSTransportPlainHTTPWithPort(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"gpt-4o"}]}`))
	}))
	defer server.Close()

	// httptest.NewServer listens on http://127.0.0.1:<port>; utlsTransport must not attempt TLS handshake.
	client := httpClient(5, true)
	res, err := httpJSON(client, http.MethodGet, server.URL+"/v1/models", nil, nil)
	if err != nil {
		t.Fatalf("plain http request with explicit port failed: %v", err)
	}
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status=%d, want 200", res.StatusCode)
	}
}

func TestDetectOneSendsOfficialAPIKeyHeaders(t *testing.T) {
	var gotAnthropicKey string
	var gotGeminiKey string

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/v1/messages":
			gotAnthropicKey = r.Header.Get("x-api-key")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"content": []map[string]any{{"type": "text", "text": "OK"}},
			})
		case strings.HasPrefix(r.URL.Path, "/v1beta/models/"):
			gotGeminiKey = r.Header.Get("x-goog-api-key")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"candidates": []map[string]any{{
					"content": map[string]any{
						"parts": []map[string]any{{"text": "OK"}},
					},
				}},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	ms := &MonitorService{}
	target := &sqlite.Target{
		Name:             "provider",
		BaseURL:          server.URL,
		APIKey:           "sk-secret-key",
		TimeoutS:         5,
		VerifySSL:        true,
		Prompt:           "hi",
		AnthropicVersion: "2025-09-29",
	}

	resClaude := ms.detectOne(target, "claude-sonnet-4-5", server.Client(), 0)
	if !resClaude.Success {
		t.Fatalf("claude detection failed: %v", resClaude.Error)
	}
	if gotAnthropicKey != "sk-secret-key" {
		t.Fatalf("anthropic x-api-key = %q, want sk-secret-key", gotAnthropicKey)
	}

	resGemini := ms.detectOne(target, "gemini-2.5-pro", server.Client(), 0)
	if !resGemini.Success {
		t.Fatalf("gemini detection failed: %v", resGemini.Error)
	}
	if gotGeminiKey != "sk-secret-key" {
		t.Fatalf("gemini x-goog-api-key = %q, want sk-secret-key", gotGeminiKey)
	}
}

func TestTruncStrPreservesValidUTF8(t *testing.T) {
	in := "你好世界hello"
	out := truncStr(in, 5)
	if !utf8.ValidString(out) {
		t.Fatalf("truncStr produced invalid UTF-8: %q", out)
	}
	if len(out) > 5 {
		t.Fatalf("truncStr byte len=%d > 5", len(out))
	}
	if out != "你" {
		t.Fatalf("truncStr(%q, 5) = %q, want %q", in, out, "你")
	}
}

func TestDetectOneGeminiTrimsLeadingModelsPrefixAndUsesLargerTokenBudget(t *testing.T) {
	var gotPath string
	var gotMaxTokens float64

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		var payload map[string]any
		_ = json.NewDecoder(r.Body).Decode(&payload)
		if genCfg, ok := payload["generationConfig"].(map[string]any); ok {
			gotMaxTokens, _ = genCfg["maxOutputTokens"].(float64)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"candidates": []map[string]any{{
				"content": map[string]any{
					"parts": []map[string]any{{"text": "OK"}},
				},
			}},
		})
	}))
	defer server.Close()

	ms := &MonitorService{}
	target := &sqlite.Target{
		Name:      "gem",
		BaseURL:   server.URL,
		APIKey:    "sk-gem",
		TimeoutS:  5,
		VerifySSL: true,
		Prompt:    "hi",
	}

	res := ms.detectOne(target, "models/gemini-2.5-pro", server.Client(), 0)
	if !res.Success {
		t.Fatalf("gemini detection failed: %v", res.Error)
	}
	if gotPath != "/v1beta/models/gemini-2.5-pro:generateContent" {
		t.Fatalf("unexpected gemini path: %q", gotPath)
	}
	if gotMaxTokens < 256 {
		t.Fatalf("expected maxOutputTokens >= 256 for thinking models, got=%v", gotMaxTokens)
	}
}
