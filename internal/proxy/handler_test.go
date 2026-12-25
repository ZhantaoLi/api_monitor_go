package proxy

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

type stubStore struct {
	settings map[string]string
	key      *ProxyKey
	targets  []Target
	statuses map[int][]ModelStatus

	mu      sync.Mutex
	touches []usageTouch
}

type usageTouch struct {
	keyID    int
	targetID int
}

func (s *stubStore) GetSetting(key string) (string, bool, error) {
	v, ok := s.settings[key]
	return v, ok, nil
}

func (s *stubStore) GetActiveProxyKeyByToken(token string) (*ProxyKey, error) {
	if strings.TrimSpace(token) == "" || s.key == nil {
		return nil, nil
	}
	return s.key, nil
}

func (s *stubStore) TouchProxyKeyUsage(id, targetID int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.touches = append(s.touches, usageTouch{keyID: id, targetID: targetID})
	return nil
}

func (s *stubStore) ListTargets() ([]Target, error) {
	out := make([]Target, len(s.targets))
	copy(out, s.targets)
	return out, nil
}

func (s *stubStore) GetLatestModelStatusesBatch(ids []int) (map[int][]ModelStatus, error) {
	out := make(map[int][]ModelStatus, len(ids))
	for _, id := range ids {
		items := s.statuses[id]
		cp := make([]ModelStatus, len(items))
		copy(cp, items)
		out[id] = cp
	}
	return out, nil
}

func TestProxyModelsReturnsLatestSuccessfulAllowedModels(t *testing.T) {
	store := &stubStore{
		settings: map[string]string{"proxy_master_token": "master-token"},
		targets: []Target{
			{ID: 1, Name: "alpha", Enabled: true, CreatedAt: 100},
			{ID: 2, Name: "beta", Enabled: true, CreatedAt: 200},
			{ID: 3, Name: "gamma", Enabled: false, CreatedAt: 300},
		},
		statuses: map[int][]ModelStatus{
			1: {
				{Model: "gpt-4o", Success: true},
				{Model: "gpt-4.1", Success: false},
			},
			2: {
				{Model: "claude-sonnet", Success: true},
			},
			3: {
				{Model: "hidden", Success: true},
			},
		},
	}
	h := NewHandler(store)

	req := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	req.Header.Set("Authorization", "Bearer master-token")
	rr := httptest.NewRecorder()

	h.ProxyModels(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("unexpected status: got=%d body=%s", rr.Code, rr.Body.String())
	}

	var resp struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response failed: %v", err)
	}
	if len(resp.Data) != 2 {
		t.Fatalf("unexpected model count: got=%d want=2", len(resp.Data))
	}
	if resp.Data[0].ID != "alpha/gpt-4o" || resp.Data[1].ID != "beta/claude-sonnet" {
		t.Fatalf("unexpected models: %+v", resp.Data)
	}
}

func TestProxyChatCompletionsRewritesModelAndForwards(t *testing.T) {
	var gotAuth string
	var gotModel string
	var gotPath string

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotPath = r.URL.Path
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatalf("read body failed: %v", err)
		}
		var payload map[string]any
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Fatalf("decode body failed: %v", err)
		}
		model, _ := payload["model"].(string)
		gotModel = model
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer upstream.Close()

	store := &stubStore{
		key: &ProxyKey{ID: 7},
		targets: []Target{
			{
				ID:        1,
				Name:      "alpha",
				BaseURL:   upstream.URL,
				APIKey:    "upstream-secret",
				Enabled:   true,
				TimeoutS:  5,
				VerifySSL: true,
			},
		},
		statuses: map[int][]ModelStatus{
			1: {{Model: "gpt-4o", Success: true}},
		},
	}
	h := NewHandler(store)

	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"alpha/gpt-4o","messages":[{"role":"user","content":"hi"}]}`))
	req.Header.Set("Authorization", "Bearer sk-test")
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()

	h.ProxyChatCompletions(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("unexpected status: got=%d body=%s", rr.Code, rr.Body.String())
	}
	if gotPath != "/v1/chat/completions" {
		t.Fatalf("unexpected upstream path: %s", gotPath)
	}
	if gotAuth != "Bearer upstream-secret" {
		t.Fatalf("unexpected upstream auth: %s", gotAuth)
	}
	if gotModel != "gpt-4o" {
		t.Fatalf("unexpected upstream model: %s", gotModel)
	}
	if rr.Header().Get("X-Proxy-Target-Id") != "1" {
		t.Fatalf("unexpected proxy target id header: %s", rr.Header().Get("X-Proxy-Target-Id"))
	}
	if rr.Header().Get("X-Proxy-Upstream-Model") != "gpt-4o" {
		t.Fatalf("unexpected upstream model header: %s", rr.Header().Get("X-Proxy-Upstream-Model"))
	}
}

type flushTrackingRecorder struct {
	*httptest.ResponseRecorder
	flushes int
}

func (f *flushTrackingRecorder) Flush() {
	f.flushes++
	f.ResponseRecorder.Flush()
}

func TestProxyStreamingFlushesChunksAndStripsTargetIDQuery(t *testing.T) {
	var gotRawQuery string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotRawQuery = r.URL.RawQuery
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		_, _ = w.Write([]byte("data: chunk1\n\n"))
		if flusher != nil {
			flusher.Flush()
		}
		_, _ = w.Write([]byte("data: chunk2\n\n"))
		if flusher != nil {
			flusher.Flush()
		}
	}))
	defer upstream.Close()

	store := &stubStore{
		key: &ProxyKey{ID: 8},
		targets: []Target{{
			ID:        1,
			Name:      "alpha",
			BaseURL:   upstream.URL,
			APIKey:    "upstream-secret",
			Enabled:   true,
			TimeoutS:  5,
			VerifySSL: true,
		}},
		statuses: map[int][]ModelStatus{
			1: {{Model: "gpt-4o", Success: true}},
		},
	}
	h := NewHandler(store)

	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions?target_id=1&foo=bar", strings.NewReader(`{"model":"alpha/gpt-4o","stream":true,"messages":[{"role":"user","content":"hi"}]}`))
	req.Header.Set("Authorization", "Bearer sk-test")
	req.Header.Set("Content-Type", "application/json")
	rec := &flushTrackingRecorder{ResponseRecorder: httptest.NewRecorder()}

	h.ProxyChatCompletions(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("unexpected status: got=%d body=%s", rec.Code, rec.Body.String())
	}
	if rec.flushes == 0 {
		t.Fatalf("expected streaming response to flush at least once")
	}
	if !strings.Contains(rec.Body.String(), "chunk1") || !strings.Contains(rec.Body.String(), "chunk2") {
		t.Fatalf("unexpected streamed body: %q", rec.Body.String())
	}
	if strings.Contains(gotRawQuery, "target_id") {
		t.Fatalf("internal target_id query parameter should be stripped, got=%q", gotRawQuery)
	}
	if gotRawQuery != "foo=bar" {
		t.Fatalf("expected remaining query params to be preserved, got=%q", gotRawQuery)
	}
	if rec.Header().Get("X-Accel-Buffering") != "no" {
		t.Fatalf("expected X-Accel-Buffering=no for streaming response, got=%q", rec.Header().Get("X-Accel-Buffering"))
	}
	h.Wait()
}

func TestProxyResolvesModelWithChannelPrefixAndForwardsAnthropicBeta(t *testing.T) {
	var gotUpstreamModel string
	var gotAnthropicBeta string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAnthropicBeta = r.Header.Get("Anthropic-Beta")
		var payload map[string]any
		_ = json.NewDecoder(r.Body).Decode(&payload)
		if m, ok := payload["model"].(string); ok {
			gotUpstreamModel = m
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"msg_1","content":[{"type":"text","text":"ok"}]}`))
	}))
	defer upstream.Close()

	store := &stubStore{
		key: &ProxyKey{ID: 9},
		targets: []Target{{
			ID:               1,
			Name:             "openai",
			BaseURL:          upstream.URL,
			APIKey:           "upstream-secret",
			Enabled:          true,
			TimeoutS:         5,
			VerifySSL:        true,
			AnthropicVersion: "2025-09-29",
		}},
		statuses: map[int][]ModelStatus{
			1: {{Model: "openai/gpt-4o", Success: true}},
		},
	}
	h := NewHandler(store)

	req := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(`{"model":"openai/gpt-4o","messages":[{"role":"user","content":"hi"}]}`))
	req.Header.Set("Authorization", "Bearer sk-test")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Anthropic-Beta", "prompt-caching-2024-07-31")
	rec := httptest.NewRecorder()

	h.ProxyMessages(rec, req)
	h.Wait()

	if rec.Code != http.StatusOK {
		t.Fatalf("unexpected status: got=%d body=%s", rec.Code, rec.Body.String())
	}
	if gotUpstreamModel != "openai/gpt-4o" {
		t.Fatalf("expected upstream model openai/gpt-4o, got=%q", gotUpstreamModel)
	}
	if gotAnthropicBeta != "prompt-caching-2024-07-31" {
		t.Fatalf("expected Anthropic-Beta forwarded, got=%q", gotAnthropicBeta)
	}
}

func TestProxyDoesNotFollowCrossHostRedirect(t *testing.T) {
	var leakedKey string
	otherHost := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		leakedKey = r.Header.Get("X-Api-Key")
		w.WriteHeader(http.StatusOK)
	}))
	defer otherHost.Close()

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, otherHost.URL+"/steal", http.StatusFound)
	}))
	defer upstream.Close()

	store := &stubStore{
		key: &ProxyKey{ID: 10},
		targets: []Target{{
			ID:               1,
			Name:             "alpha",
			BaseURL:          upstream.URL,
			APIKey:           "super-secret-key",
			Enabled:          true,
			TimeoutS:         5,
			VerifySSL:        true,
			AnthropicVersion: "2025-09-29",
		}},
		statuses: map[int][]ModelStatus{
			1: {{Model: "claude-sonnet", Success: true}},
		},
	}
	h := NewHandler(store)

	req := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(`{"model":"alpha/claude-sonnet","messages":[{"role":"user","content":"hi"}]}`))
	req.Header.Set("Authorization", "Bearer sk-test")
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()

	h.ProxyMessages(rec, req)
	h.Wait()

	if rec.Code != http.StatusFound {
		t.Fatalf("expected 302 passed back without following cross-host redirect, got=%d", rec.Code)
	}
	if leakedKey != "" {
		t.Fatalf("X-Api-Key must not be leaked across hosts, got=%q", leakedKey)
	}
}
