package sqlite

import (
	"path/filepath"
	"testing"
)

func mustCreateTarget(t *testing.T, db *Database, name string, sortOrder int) *Target {
	t.Helper()

	target, err := db.CreateTarget(map[string]any{
		"name":       name,
		"base_url":   "https://example.com/" + name,
		"api_key":    "key-" + name,
		"sort_order": sortOrder,
	})
	if err != nil {
		t.Fatalf("CreateTarget(%s) failed: %v", name, err)
	}
	return target
}

func TestListTargetsOrdersBySortOrder(t *testing.T) {
	db, err := NewDatabase(filepath.Join(t.TempDir(), "registry.db"))
	if err != nil {
		t.Fatalf("NewDatabase failed: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	mustCreateTarget(t, db, "gamma", 30)
	mustCreateTarget(t, db, "alpha", 10)
	mustCreateTarget(t, db, "beta", 20)

	targets, err := db.ListTargets()
	if err != nil {
		t.Fatalf("ListTargets failed: %v", err)
	}
	if len(targets) != 3 {
		t.Fatalf("ListTargets len=%d, want 3", len(targets))
	}

	got := []string{targets[0].Name, targets[1].Name, targets[2].Name}
	want := []string{"alpha", "beta", "gamma"}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("ListTargets order=%v, want=%v", got, want)
		}
	}
}

func TestReorderTargetsPersistsSortOrder(t *testing.T) {
	db, err := NewDatabase(filepath.Join(t.TempDir(), "registry.db"))
	if err != nil {
		t.Fatalf("NewDatabase failed: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	first := mustCreateTarget(t, db, "first", 1)
	second := mustCreateTarget(t, db, "second", 2)
	third := mustCreateTarget(t, db, "third", 3)

	if err := db.ReorderTargets([]int{third.ID, first.ID, second.ID}); err != nil {
		t.Fatalf("ReorderTargets failed: %v", err)
	}

	targets, err := db.ListTargets()
	if err != nil {
		t.Fatalf("ListTargets failed: %v", err)
	}

	got := []string{targets[0].Name, targets[1].Name, targets[2].Name}
	want := []string{"third", "first", "second"}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("ListTargets after reorder=%v, want=%v", got, want)
		}
	}
}

func TestNewDatabaseAndSettingsRoundTrip(t *testing.T) {
	db, err := NewDatabase(filepath.Join(t.TempDir(), "registry.db"))
	if err != nil {
		t.Fatalf("NewDatabase failed: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	if err := db.SetSetting("hello", "world"); err != nil {
		t.Fatalf("SetSetting failed: %v", err)
	}

	got, ok, err := db.GetSetting("hello")
	if err != nil {
		t.Fatalf("GetSetting failed: %v", err)
	}
	if !ok {
		t.Fatalf("GetSetting did not find stored value")
	}
	if got != "world" {
		t.Fatalf("GetSetting = %q, want world", got)
	}
}

func TestGetLatestModelStatusesIgnoresRunningRun(t *testing.T) {
	db, err := NewDatabase(filepath.Join(t.TempDir(), "registry.db"))
	if err != nil {
		t.Fatalf("NewDatabase failed: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	target := mustCreateTarget(t, db, "alpha", 1)
	completedRunID, err := db.CreateRun(target.ID, 1000, "")
	if err != nil {
		t.Fatalf("CreateRun(completed) failed: %v", err)
	}
	if err := db.InsertModelRows(completedRunID, target.ID, []DetectionResult{{
		Protocol:  "openai",
		Model:     "gpt-4o",
		Success:   true,
		ToolCalls: "[]",
		Content:   "ok",
		Timestamp: 1000,
		Route:     "chat",
		Endpoint:  "chat",
	}}); err != nil {
		t.Fatalf("InsertModelRows failed: %v", err)
	}
	if err := db.FinishRun(completedRunID, "completed", 1001, 1, 1, 0, nil); err != nil {
		t.Fatalf("FinishRun failed: %v", err)
	}

	// Simulate an in-flight detection run with no model rows yet.
	if _, err := db.CreateRun(target.ID, 2000, ""); err != nil {
		t.Fatalf("CreateRun(running) failed: %v", err)
	}

	single, err := db.GetLatestModelStatuses(target.ID)
	if err != nil {
		t.Fatalf("GetLatestModelStatuses failed: %v", err)
	}
	if len(single) != 1 || single[0].Model != "gpt-4o" {
		t.Fatalf("single latest statuses = %+v, want [gpt-4o]", single)
	}

	batch, err := db.GetLatestModelStatusesBatch([]int{target.ID})
	if err != nil {
		t.Fatalf("GetLatestModelStatusesBatch failed: %v", err)
	}
	if len(batch[target.ID]) != 1 || batch[target.ID][0].Model != "gpt-4o" {
		t.Fatalf("batch latest statuses = %+v, want [gpt-4o]", batch[target.ID])
	}
}

func TestForeignKeyCascadeAcrossConnectionPool(t *testing.T) {
	db, err := NewDatabase(filepath.Join(t.TempDir(), "registry.db"))
	if err != nil {
		t.Fatalf("NewDatabase failed: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	target := mustCreateTarget(t, db, "cascade", 1)
	runID, err := db.CreateRun(target.ID, 1000, "")
	if err != nil {
		t.Fatalf("CreateRun failed: %v", err)
	}
	if err := db.InsertModelRows(runID, target.ID, []DetectionResult{{
		Protocol:  "openai",
		Model:     "gpt-4o",
		Success:   true,
		ToolCalls: "[]",
		Content:   "ok",
		Timestamp: 1000,
		Route:     "chat",
		Endpoint:  "chat",
	}}); err != nil {
		t.Fatalf("InsertModelRows failed: %v", err)
	}

	// Hold open multiple read transactions to force SQLite to open additional pooled connections.
	tx1, err := db.conn.Begin()
	if err != nil {
		t.Fatalf("Begin tx1 failed: %v", err)
	}
	defer func() { _ = tx1.Rollback() }()
	tx2, err := db.conn.Begin()
	if err != nil {
		t.Fatalf("Begin tx2 failed: %v", err)
	}
	defer func() { _ = tx2.Rollback() }()

	if _, err := tx1.Exec("SELECT 1"); err != nil {
		t.Fatalf("tx1 select failed: %v", err)
	}
	if _, err := tx2.Exec("SELECT 1"); err != nil {
		t.Fatalf("tx2 select failed: %v", err)
	}

	ok, err := db.DeleteTarget(target.ID)
	if err != nil || !ok {
		t.Fatalf("DeleteTarget failed: ok=%v err=%v", ok, err)
	}

	logs, err := db.ListLogs(target.ID, nil, 10)
	if err != nil {
		t.Fatalf("ListLogs failed: %v", err)
	}
	if len(logs) != 0 {
		t.Fatalf("expected cascade delete to remove run_models, got %d leftover rows", len(logs))
	}
}
