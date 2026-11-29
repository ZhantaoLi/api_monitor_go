package bootstrap

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"api_monitor/internal/admin"
	"api_monitor/internal/auth"
	"api_monitor/internal/channel"
	"api_monitor/internal/dashboard"
	"api_monitor/internal/monitor"
	"api_monitor/internal/proxy"
	storesqlite "api_monitor/internal/store/sqlite"
	"api_monitor/internal/view"
)

func bootstrapRepoRoot(t *testing.T) string {
	t.Helper()

	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
}

func TestSetupRoutesDoesNotExposeTemplateFiles(t *testing.T) {
	renderer, err := view.NewRenderer(os.DirFS(bootstrapRepoRoot(t)), view.RendererOptions{})
	if err != nil {
		t.Fatalf("NewRenderer() error = %v", err)
	}

	mux := http.NewServeMux()
	setupRoutes(
		mux,
		os.DirFS(bootstrapRepoRoot(t)),
		renderer,
		auth.NewAdminSessionManager("admin-token", time.Hour),
		dashboard.NewSSEBus(),
		&channel.Handler{},
		&admin.AdminHandler{},
		&proxy.Handler{},
	)

	t.Run("template files return 404", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/templates/pages/index.html", nil)
		rr := httptest.NewRecorder()

		mux.ServeHTTP(rr, req)

		if rr.Code != http.StatusNotFound {
			t.Fatalf("status=%d, want %d", rr.Code, http.StatusNotFound)
		}
	})

	t.Run("static route does not expose templates", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/static/templates/pages/index.html", nil)
		rr := httptest.NewRecorder()

		mux.ServeHTTP(rr, req)

		if rr.Code != http.StatusNotFound {
			t.Fatalf("status=%d, want %d", rr.Code, http.StatusNotFound)
		}
	})

	t.Run("favicon remains reachable", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/favicon.svg", nil)
		rr := httptest.NewRecorder()

		mux.ServeHTTP(rr, req)

		if rr.Code != http.StatusOK {
			t.Fatalf("status=%d, want %d", rr.Code, http.StatusOK)
		}
	})

	t.Run("static assets remain reachable", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/static/assets/js/dashboard.js", nil)
		rr := httptest.NewRecorder()

		mux.ServeHTTP(rr, req)

		if rr.Code != http.StatusOK {
			t.Fatalf("status=%d, want %d", rr.Code, http.StatusOK)
		}
	})
}

func TestAdminMonitorAdapterFetchModelsIncludesAPIKey(t *testing.T) {
	var gotAuth string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{{"id": "gpt-4o"}},
		})
	}))
	defer upstream.Close()

	db, err := storesqlite.NewDatabase(filepath.Join(t.TempDir(), "registry.db"))
	if err != nil {
		t.Fatalf("NewDatabase failed: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	created, err := db.CreateTarget(map[string]any{
		"name":     "ch-auth",
		"base_url": upstream.URL,
		"api_key":  "sk-upstream-token",
	})
	if err != nil {
		t.Fatalf("CreateTarget failed: %v", err)
	}

	mon := monitor.NewMonitorService(monitor.MonitorConfig{DB: db, LogDir: t.TempDir()})
	adapter := adminMonitorAdapter{db: db, monitor: mon}
	models, err := adapter.FetchModels(&admin.Target{
		ID:       created.ID,
		Name:     created.Name,
		BaseURL:  created.BaseURL,
		TimeoutS: created.TimeoutS,
	})
	if err != nil {
		t.Fatalf("FetchModels failed: %v", err)
	}
	if len(models) != 1 || models[0] != "gpt-4o" {
		t.Fatalf("models = %v, want [gpt-4o]", models)
	}
	if gotAuth != "Bearer sk-upstream-token" {
		t.Fatalf("upstream Authorization = %q, want %q", gotAuth, "Bearer sk-upstream-token")
	}
}
