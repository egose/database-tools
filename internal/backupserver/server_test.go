package backupserver

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestDashboardListsAndDownloadsManagedBackups(t *testing.T) {
	root := filepath.Join(t.TempDir(), "backups")
	if err := os.MkdirAll(filepath.Join(root, "postgres-archive"), 0o700); err != nil {
		t.Fatal(err)
	}
	file := "9987654320999-2026-08-22T010203.456Z.tar.gz"
	content := "backup fixture"
	for name, data := range map[string]string{"postgres-archive/" + file: content, file: "outside the prefix"} {
		if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(name)), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	s, handler := dashboardFixture(t, root)
	s.checkAll()
	response := requestDashboard(handler, http.MethodGet, "/", nil, false, "")
	if response.Code != http.StatusUnauthorized || response.Header().Get("WWW-Authenticate") == "" {
		t.Fatalf("unauthenticated dashboard returned %d", response.Code)
	}
	if response := requestDashboard(handler, http.MethodGet, "/healthz", nil, false, ""); response.Code != http.StatusOK {
		t.Fatalf("health probe returned %d", response.Code)
	}
	response = requestDashboard(handler, http.MethodGet, "/", nil, true, "")
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "nightly") || strings.Contains(response.Body.String(), "postgresql://") {
		t.Fatalf("dashboard returned %d: %s", response.Code, response.Body)
	}
	response = requestDashboard(handler, http.MethodGet, "/storages/archive", nil, true, "")
	if response.Code != http.StatusOK || strings.Count(response.Body.String(), ">Download<") != 1 || !strings.Contains(response.Body.String(), ">Restore<") {
		t.Fatalf("backup list returned %d: %s", response.Code, response.Body)
	}
	download := "/storages/archive/backups/" + file + "/download"
	response = requestDashboard(handler, http.MethodGet, download, nil, true, "")
	if response.Code != http.StatusOK || response.Body.String() != content || !strings.Contains(response.Header().Get("Content-Disposition"), file) {
		t.Fatalf("download returned %d: %s, headers: %v", response.Code, response.Body, response.Header())
	}
	response = requestDashboard(handler, http.MethodGet, "/storages/archive/backups/postgres-archive%2F"+file+"/download", nil, true, "")
	if response.Code != http.StatusNotFound {
		t.Fatalf("non-catalog path returned %d", response.Code)
	}
	if err := os.Rename(root, root+"-offline"); err != nil {
		t.Fatal(err)
	}
	s.checkStorage("archive", s.config.Storages["archive"])
	response = requestDashboard(handler, http.MethodGet, "/storages/archive", nil, true, "")
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "Showing results from") || !strings.Contains(response.Body.String(), file) {
		t.Fatalf("stale list returned %d: %s", response.Code, response.Body)
	}
}

func TestRestoreAndScheduleUseConfiguredTools(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("this test uses shell-based stand-ins for the companion binaries")
	}
	root := t.TempDir()
	s, handler := dashboardFixture(t, root)
	file := "9987654320999-2026-08-22T010203.456Z.tar.gz"
	key := "postgres-archive/" + file
	if err := os.Mkdir(filepath.Join(root, "postgres-archive"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(key)), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	s.checkStorage("archive", s.config.Storages["archive"])
	restore := "/storages/archive/backups/" + file + "/restore"
	response := requestDashboard(handler, http.MethodGet, restore, nil, true, "")
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), s.csrf) || strings.Contains(response.Body.String(), "value=\"source\"") {
		t.Fatalf("restore form returned %d: %s", response.Code, response.Body)
	}
	form := url.Values{"database": {"recovery"}, "confirm": {"recovery"}}
	if got := requestDashboard(handler, http.MethodPost, restore, form, true, "").Code; got != http.StatusForbidden {
		t.Fatalf("restore without CSRF token returned %d", got)
	}
	form.Set("csrf", s.csrf)
	if got := requestDashboard(handler, http.MethodPost, restore, form, true, "https://other.example").Code; got != http.StatusForbidden {
		t.Fatalf("cross-origin restore returned %d", got)
	}
	form.Set("database", "source")
	form.Set("confirm", "source")
	if got := requestDashboard(handler, http.MethodPost, restore, form, true, "").Code; got != http.StatusBadRequest {
		t.Fatalf("restore to disabled endpoint returned %d", got)
	}
	form.Set("database", "recovery")
	form.Set("confirm", "recovery")
	s.active["source"] = job{Database: "source", Storage: "archive"}
	if got := requestDashboard(handler, http.MethodPost, restore, form, true, "").Code; got != http.StatusConflict {
		t.Fatalf("overlapping restore returned %d", got)
	}
	recorder := new(eventRecorder)
	s.config.Notifications = map[string]notificationConfig{"test": {Type: "slack", sender: recorder}}
	nightly := s.config.Schedules["nightly"]
	nightly.Notifications = []string{"test"}
	s.config.Schedules["nightly"] = nightly
	s.submitScheduledBackup("nightly", s.config.Schedules["nightly"])
	if s.lastRuns["nightly"].Status != "Skipped" {
		t.Fatalf("overlapping backup status: %+v", s.lastRuns["nightly"])
	}
	if len(recorder.events) != 1 || !strings.Contains(recorder.events[0].Title, "skipped") {
		t.Fatalf("skipped backup notifications: %+v", recorder.events)
	}
	delete(s.active, "source")

	bin := t.TempDir()
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("POSTGRES__HOST", "unconfigured-host")
	t.Setenv("POSTGRESUNARCHIVE__OBJECT_NAME", "unconfigured-object")
	t.Setenv("KEEP", "true")
	for name, checks := range map[string]string{
		"postgres-unarchive": fmt.Sprintf(`
test "$POSTGRESUNARCHIVE__OBJECT_NAME" = '%s'
test "$POSTGRESUNARCHIVE__URI" = 'postgresql://localhost:1/recovery'
test "$POSTGRESUNARCHIVE__BACKUP_PREFIX" = 'postgres-archive/'
test -d "$POSTGRESUNARCHIVE__RESTORE_PATH"
`, key),
		"postgres-archive": `
test "$POSTGRESARCHIVE__EXPIRY_DAYS" = '2'
test "$POSTGRESARCHIVE__URI" = 'postgresql://localhost:1/source'
test -d "$POSTGRESARCHIVE__DUMP_PATH"
`,
	} {
		script := "#!/bin/sh\nset -eu\ntest -z \"${POSTGRES__HOST-}${KEEP-}\"\n" + checks
		if err := os.WriteFile(filepath.Join(bin, name), []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if got := requestDashboard(handler, http.MethodPost, restore, form, true, "").Code; got != http.StatusSeeOther {
		t.Fatalf("valid restore returned %d", got)
	}
	s.workers.Wait()
	s.submitScheduledBackup("nightly", s.config.Schedules["nightly"])
	s.workers.Wait()
	if len(s.history) != 3 || s.history[1].Status != "Succeeded" || s.history[2].Status != "Succeeded" {
		t.Fatalf("restore and backup job results: %+v", s.history)
	}
	if len(s.refresh) != 1 {
		t.Fatal("backup completion did not request a catalog refresh")
	}
	if len(recorder.events) != 2 || !recorder.events[1].Success || !strings.Contains(recorder.events[1].Detail, "Database: source") {
		t.Fatalf("completed backup notifications: %+v", recorder.events)
	}
}

func TestReadConfigValidatesStorageAndSchedule(t *testing.T) {
	mongoURI := "mongodb://first.example:27017,second.example/app?replicaSet=rs0"
	base := fmt.Sprintf(`databases:
  source: {type: mongodb, uri: '%s'}
storages:
  archive:
    databaseType: mongodb
    sourceDatabase: app
    settings:
      local-path: /backups
schedules:
  nightly: {database: source, storage: archive, cron: '0 2 * * *'}
`, mongoURI)
	cfg, err := readConfig(strings.NewReader(base))
	if err != nil || cfg.Storages["archive"].options.BackupPrefix != "mongo-archive/" || cfg.Schedules["nightly"].TimeZone != "UTC" {
		t.Fatalf("configuration defaults: %+v, err = %v", cfg, err)
	}
	for _, test := range []struct{ from, to, want string }{
		{"local-path: /backups", "local-path: /backups\n      backup-prefix: ../wrong", "backup-prefix"},
		{"local-path: /backups", "local-path: /backups\n      gcp-bucket: other", "exactly one backend"},
		{"local-path: /backups", "not-a-flag: /backups", "unknown storage setting"},
		{"database: source", "database: missing", "same database type"},
		{"sourceDatabase: app", "sourceDatabase: other", "must match"},
		{mongoURI, "${BACKUP_SERVER_TEST_UNSET}", "unset or empty"},
	} {
		data := strings.Replace(base, test.from, test.to, 1)
		if _, err := readConfig(strings.NewReader(data)); err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("replacing %q: got %v, want %q", test.from, err, test.want)
		}
	}
}

func dashboardFixture(t *testing.T, storageRoot string) (*server, http.Handler) {
	t.Helper()
	t.Setenv("BACKUP_SERVER_TEST_TARGET", "postgresql://localhost:1/recovery")
	data := fmt.Sprintf(`checkTimeout: 100ms
databases:
  source: {type: postgres, uri: 'postgresql://localhost:1/source'}
  recovery: {type: postgres, uri: '${BACKUP_SERVER_TEST_TARGET}', allowRestore: true}
storages:
  archive:
    databaseType: postgres
    settings: {local-path: %q}
schedules:
  nightly: {database: source, storage: archive, cron: '0 2 * * *', expiryDays: 2}
`, storageRoot)
	cfg, err := readConfig(strings.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	s := newServer(t.Context(), cfg, "admin", "dashboard-test")
	scheduler, err := s.registerSchedules()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = scheduler.Shutdown() })
	handler, err := s.handler()
	if err != nil {
		t.Fatal(err)
	}
	return s, handler
}

func requestDashboard(handler http.Handler, method, path string, form url.Values, auth bool, origin string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
	if auth {
		request.SetBasicAuth("admin", "dashboard-test")
	}
	if form != nil {
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if origin != "" {
		request.Header.Set("Origin", origin)
	}
	output := httptest.NewRecorder()
	handler.ServeHTTP(output, request)
	return output
}
