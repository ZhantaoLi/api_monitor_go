package channel

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"api_monitor/internal/auth"
	storesqlite "api_monitor/internal/store/sqlite"
)

type stubMonitor struct {
	running []int
}

func (s stubMonitor) RunningTargetIDs() []int           { return append([]int(nil), s.running...) }
func (s stubMonitor) IsTargetRunning(targetID int) bool { return false }
func (s stubMonitor) TriggerTarget(targetID int, force bool) (bool, string) {
	return true, "target started"
}
func (s stubMonitor) FetchModels(target *storesqlite.Target) ([]string, error) {
	return []string{"gpt-4o"}, nil
}

type stubStore struct {
	targets          []storesqlite.Target
	reorderCalls     [][]int
	createCalls      []map[string]any
	createErr        error
	createResult     *storesqlite.Target
	updateCalls      []updateCall
	updateErr        error
	updateResultByID map[int]*storesqlite.Target
	lastLogsLimit    int
}

type updateCall struct {
	targetID int
	updates  map[string]any
}

func (s *stubStore) ListTargets() ([]storesqlite.Target, error) {
	return append([]storesqlite.Target(nil), s.targets...), nil
}
func (s *stubStore) GetTarget(targetID int) (*storesqlite.Target, error) {
	for i := range s.targets {
		if s.targets[i].ID == targetID {
			target := s.targets[i]
			return &target, nil
		}
	}
	return nil, nil
}
func (s *stubStore) CreateTarget(payload map[string]any) (*storesqlite.Target, error) {
	copied := make(map[string]any, len(payload))
	for k, v := range payload {
		copied[k] = v
	}
	s.createCalls = append(s.createCalls, copied)
	if s.createErr != nil {
		return nil, s.createErr
	}
	if s.createResult != nil {
		cp := *s.createResult
		return &cp, nil
	}
	return nil, nil
}
func (s *stubStore) UpdateTarget(targetID int, updates map[string]any) (*storesqlite.Target, error) {
	copied := make(map[string]any, len(updates))
	for k, v := range updates {
		copied[k] = v
	}
	s.updateCalls = append(s.updateCalls, updateCall{targetID: targetID, updates: copied})
	if s.updateErr != nil {
		return nil, s.updateErr
	}
	if s.updateResultByID != nil {
		if target, ok := s.updateResultByID[targetID]; ok {
			cp := *target
			return &cp, nil
		}
	}
	return nil, nil
}
func (s *stubStore) DeleteTarget(targetID int) (bool, error) { return false, nil }
func (s *stubStore) ReorderTargets(targetIDs []int) error {
	s.reorderCalls = append(s.reorderCalls, append([]int(nil), targetIDs...))
	byID := make(map[int]storesqlite.Target, len(s.targets))
	for _, target := range s.targets {
		byID[target.ID] = target
	}
	reordered := make([]storesqlite.Target, 0, len(targetIDs))
	for idx, id := range targetIDs {
		target := byID[id]
		target.SortOrder = idx + 1
		reordered = append(reordered, target)
	}
	s.targets = reordered
	return nil
}
func (s *stubStore) GetLatestModelStatuses(targetID int) ([]storesqlite.ModelStatus, error) {
	return nil, nil
}
func (s *stubStore) GetLatestModelStatusesBatch(targetIDs []int) (map[int][]storesqlite.ModelStatus, error) {
	return map[int][]storesqlite.ModelStatus{}, nil
}
func (s *stubStore) GetModelHistoriesBatch(targetIDs []int, points int) (map[int]map[string][]storesqlite.ModelHistoryPoint, error) {
	return map[int]map[string][]storesqlite.ModelHistoryPoint{}, nil
}
func (s *stubStore) ListRuns(targetID, limit int) ([]storesqlite.Run, error) { return nil, nil }
func (s *stubStore) GetLatestRun(targetID int) (*storesqlite.Run, error)     { return nil, nil }
func (s *stubStore) GetRun(targetID, runID int) (*storesqlite.Run, error)    { return nil, nil }
func (s *stubStore) ListLogs(targetID int, runID *int, limit int) ([]storesqlite.ModelRow, error) {
	s.lastLogsLimit = limit
	return nil, nil
}

type fakeBus struct {
	events []string
}

func (b *fakeBus) Publish(event, data string) {
	b.events = append(b.events, event)
}

func TestHealthReturnsRunningTargets(t *testing.T) {
	h := NewHandler(&stubStore{}, stubMonitor{running: []int{2, 5}}, nil)

	req := httptest.NewRequest(http.MethodGet, "/api/health", nil)
	req = auth.WithAuthRole(req, auth.AuthRoleVisitor)
	rr := httptest.NewRecorder()

	h.Health(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("unexpected status: %d", rr.Code)
	}
	var resp map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response failed: %v", err)
	}
	items, ok := resp["running_targets"].([]any)
	if !ok || len(items) != 2 {
		t.Fatalf("unexpected running_targets: %v", resp["running_targets"])
	}
}

func TestReorderTargetsPersistsAndPublishesEvent(t *testing.T) {
	store := &stubStore{
		targets: []storesqlite.Target{
			{ID: 1, Name: "one", SortOrder: 1},
			{ID: 2, Name: "two", SortOrder: 2},
			{ID: 3, Name: "three", SortOrder: 3},
		},
	}
	bus := &fakeBus{}
	h := NewHandler(store, stubMonitor{}, bus)

	req := httptest.NewRequest(http.MethodPatch, "/api/targets/reorder", bytes.NewBufferString(`{"target_ids":[3,1,2]}`))
	req = auth.WithAuthRole(req, auth.AuthRoleAdmin)
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()

	h.ReorderTargets(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("unexpected status: %d body=%s", rr.Code, rr.Body.String())
	}
	if len(store.reorderCalls) != 1 {
		t.Fatalf("expected one reorder call, got=%d", len(store.reorderCalls))
	}
	gotOrder := store.reorderCalls[0]
	wantOrder := []int{3, 1, 2}
	for i := range wantOrder {
		if gotOrder[i] != wantOrder[i] {
			t.Fatalf("reorder call=%v, want=%v", gotOrder, wantOrder)
		}
	}
	if len(bus.events) != 1 || bus.events[0] != "target_updated" {
		t.Fatalf("expected target_updated event, got=%v", bus.events)
	}
}

func TestValidateTargetPayloadSelectedModels(t *testing.T) {
	valid := map[string]any{
		"selected_models": []any{"gpt-4o", "gemini-2.5-pro"},
	}
	if err := validateTargetPayload(valid); err != nil {
		t.Fatalf("valid selected_models should pass, got error=%v", err)
	}

	invalidType := map[string]any{
		"selected_models": "gpt-4o",
	}
	if err := validateTargetPayload(invalidType); err == nil {
		t.Fatalf("invalid selected_models type should fail")
	}

	invalidItem := map[string]any{
		"selected_models": []any{"ok", ""},
	}
	if err := validateTargetPayload(invalidItem); err == nil {
		t.Fatalf("empty selected_models item should fail")
	}
}

func TestGetLogsUsesSmallerDefaultLimit(t *testing.T) {
	store := &stubStore{
		targets: []storesqlite.Target{
			{ID: 1, Name: "one", BaseURL: "https://example.com", APIKey: "secret"},
		},
	}
	h := NewHandler(store, stubMonitor{}, nil)

	req := httptest.NewRequest(http.MethodGet, "/api/targets/1/logs", nil)
	req = auth.WithAuthRole(req, auth.AuthRoleVisitor)
	req.SetPathValue("id", "1")
	rr := httptest.NewRecorder()

	h.GetLogs(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("unexpected status: %d body=%s", rr.Code, rr.Body.String())
	}
	if store.lastLogsLimit != 500 {
		t.Fatalf("default logs limit=%d, want 500", store.lastLogsLimit)
	}
}

func TestPatchTargetRejectsVisitorWriteEvenWhenChannelActionEnabled(t *testing.T) {
	store := &stubStore{
		targets: []storesqlite.Target{
			{
				ID:                           1,
				Name:                         "one",
				BaseURL:                      "https://example.com",
				APIKey:                       "secret",
				VisitorChannelActionsEnabled: true,
			},
		},
	}
	h := NewHandler(store, stubMonitor{}, nil)

	req := httptest.NewRequest(http.MethodPatch, "/api/targets/1", bytes.NewBufferString(`{"base_url":"https://internal.local"}`))
	req = auth.WithAuthRole(req, auth.AuthRoleVisitor)
	req.Header.Set("Content-Type", "application/json")
	req.SetPathValue("id", "1")
	rr := httptest.NewRecorder()

	h.PatchTarget(rr, req)

	if rr.Code != http.StatusForbidden {
		t.Fatalf("unexpected status: %d body=%s", rr.Code, rr.Body.String())
	}
	if len(store.updateCalls) != 0 {
		t.Fatalf("visitor patch should not reach store update, got=%d calls", len(store.updateCalls))
	}
}

func TestCreateTargetAllowsVisitorWithSanitizedPayload(t *testing.T) {
	store := &stubStore{
		createResult: &storesqlite.Target{
			ID:          9,
			Name:        "visitor-created",
			BaseURL:     "https://example.com",
			APIKey:      "secret",
			Enabled:     true,
			IntervalMin: 30,
			TimeoutS:    20,
		},
	}
	h := NewHandler(store, stubMonitor{}, nil)

	req := httptest.NewRequest(http.MethodPost, "/api/targets", bytes.NewBufferString(`{
		"name":"visitor-created",
		"base_url":"https://example.com",
		"api_key":"secret",
		"source_url":"https://source.example.com",
		"interval_min":30,
		"timeout_s":20,
		"verify_ssl":true,
		"selected_models":["gpt-4o"],
		"visitor_channel_actions_enabled":true
	}`))
	req = auth.WithAuthRole(req, auth.AuthRoleVisitor)
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()

	h.CreateTarget(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("unexpected status: %d body=%s", rr.Code, rr.Body.String())
	}
	if len(store.createCalls) != 1 {
		t.Fatalf("visitor create should reach store once, got=%d", len(store.createCalls))
	}
	created := store.createCalls[0]
	for _, key := range []string{"name", "base_url", "api_key", "source_url", "interval_min", "timeout_s"} {
		if _, ok := created[key]; !ok {
			t.Fatalf("expected key %q in sanitized payload", key)
		}
	}
	for _, key := range []string{"verify_ssl", "selected_models", "visitor_channel_actions_enabled"} {
		if _, ok := created[key]; ok {
			t.Fatalf("visitor payload should not include restricted key %q", key)
		}
	}
}

func TestCreateTargetAllowsAdminAdvancedFields(t *testing.T) {
	store := &stubStore{
		createResult: &storesqlite.Target{
			ID:                           10,
			Name:                         "admin-created",
			BaseURL:                      "https://example.com",
			APIKey:                       "secret",
			Enabled:                      true,
			IntervalMin:                  30,
			TimeoutS:                     20,
			VerifySSL:                    true,
			VisitorChannelActionsEnabled: true,
			SelectedModels:               []string{"gpt-4o"},
		},
	}
	h := NewHandler(store, stubMonitor{}, nil)

	req := httptest.NewRequest(http.MethodPost, "/api/targets", bytes.NewBufferString(`{
		"name":"admin-created",
		"base_url":"https://example.com",
		"api_key":"secret",
		"interval_min":30,
		"timeout_s":20,
		"verify_ssl":true,
		"selected_models":["gpt-4o"],
		"visitor_channel_actions_enabled":true
	}`))
	req = auth.WithAuthRole(req, auth.AuthRoleAdmin)
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()

	h.CreateTarget(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("unexpected status: %d body=%s", rr.Code, rr.Body.String())
	}
	if len(store.createCalls) != 1 {
		t.Fatalf("admin create should reach store once, got=%d", len(store.createCalls))
	}
	created := store.createCalls[0]
	for _, key := range []string{"verify_ssl", "selected_models", "visitor_channel_actions_enabled"} {
		if _, ok := created[key]; !ok {
			t.Fatalf("admin payload should preserve key %q", key)
		}
	}
}

func TestCreateTargetRejectsTooLargeJSONBody(t *testing.T) {
	h := NewHandler(&stubStore{}, stubMonitor{}, nil)

	body := `{"name":"n","base_url":"https://example.com","api_key":"` + strings.Repeat("a", 1<<20) + `"}`
	req := httptest.NewRequest(http.MethodPost, "/api/targets", bytes.NewBufferString(body))
	req = auth.WithAuthRole(req, auth.AuthRoleAdmin)
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()

	h.CreateTarget(rr, req)

	if rr.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("unexpected status: got=%d body=%s", rr.Code, rr.Body.String())
	}
	if strings.Contains(rr.Body.String(), "invalid JSON") {
		t.Fatalf("oversized request should not append invalid JSON body: %s", rr.Body.String())
	}

	dec := json.NewDecoder(bytes.NewReader(rr.Body.Bytes()))
	var resp map[string]any
	if err := dec.Decode(&resp); err != nil {
		t.Fatalf("expected single json response, decode failed: %v body=%s", err, rr.Body.String())
	}
	if got := resp["detail"]; got != "request body too large (max 1 MiB)" {
		t.Fatalf("unexpected detail: %v", got)
	}
	if err := dec.Decode(&resp); err != io.EOF {
		t.Fatalf("expected single JSON document, got extra body err=%v raw=%s", err, rr.Body.String())
	}
}

func TestPatchTargetAllowsAdminWrite(t *testing.T) {
	store := &stubStore{
		targets: []storesqlite.Target{
			{
				ID:      1,
				Name:    "one",
				BaseURL: "https://example.com",
				APIKey:  "secret",
			},
		},
		updateResultByID: map[int]*storesqlite.Target{
			1: {
				ID:      1,
				Name:    "one",
				BaseURL: "https://new.example.com",
				APIKey:  "secret",
			},
		},
	}
	h := NewHandler(store, stubMonitor{}, nil)

	req := httptest.NewRequest(http.MethodPatch, "/api/targets/1", bytes.NewBufferString(`{"base_url":"https://new.example.com"}`))
	req = auth.WithAuthRole(req, auth.AuthRoleAdmin)
	req.Header.Set("Content-Type", "application/json")
	req.SetPathValue("id", "1")
	rr := httptest.NewRecorder()

	h.PatchTarget(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("unexpected status: %d body=%s", rr.Code, rr.Body.String())
	}
	if len(store.updateCalls) != 1 {
		t.Fatalf("admin patch should update store once, got=%d", len(store.updateCalls))
	}
	if got := store.updateCalls[0].updates["base_url"]; got != "https://new.example.com" {
		t.Fatalf("updated base_url=%v, want https://new.example.com", got)
	}
}

func TestValidateTargetPayloadRejectsUnsafeURLSchemes(t *testing.T) {
	if err := validateTargetPayload(map[string]any{
		"source_url": "javascript:alert(1)",
	}); err == nil {
		t.Fatalf("expected javascript: source_url to be rejected")
	}
	if err := validateTargetPayload(map[string]any{
		"base_url": "ftp://example.com",
	}); err == nil {
		t.Fatalf("expected non-http(s) base_url to be rejected")
	}
	if err := validateTargetPayload(map[string]any{
		"base_url":   "https://api.example.com",
		"source_url": "https://docs.example.com",
	}); err != nil {
		t.Fatalf("expected valid http(s) URLs to pass, got=%v", err)
	}
	if err := validateTargetPayload(map[string]any{
		"name": "bad/name",
	}); err == nil {
		t.Fatalf("expected channel name containing '/' to be rejected")
	}
	if err := validateTargetPayload(map[string]any{
		"base_url": "http://:8080",
	}); err == nil {
		t.Fatalf("expected empty-hostname URL to be rejected")
	}
}

func TestCreateTargetRejectsPrivateURLForVisitor(t *testing.T) {
	store := &stubStore{}
	h := NewHandler(store, stubMonitor{}, nil)

	req := httptest.NewRequest(http.MethodPost, "/api/targets", bytes.NewBufferString(`{
		"name":"local",
		"base_url":"http://127.0.0.1:8080",
		"api_key":"secret"
	}`))
	req = auth.WithAuthRole(req, auth.AuthRoleVisitor)
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()

	h.CreateTarget(rr, req)

	if rr.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for visitor private base_url, got=%d body=%s", rr.Code, rr.Body.String())
	}
	if len(store.createCalls) != 0 {
		t.Fatalf("store should not be called for blocked visitor SSRF URL")
	}
}

func TestMaskAPIKeyHidesShortKeys(t *testing.T) {
	if got := maskAPIKey("123456789"); got != "****" {
		t.Fatalf("short key should mask to ****, got=%q", got)
	}
	if got := maskAPIKey("sk-1234567890abcdef"); got != "sk-1****cdef" {
		t.Fatalf("unexpected mask for long key: %q", got)
	}
}
