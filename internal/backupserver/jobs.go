package backupserver

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const jobHistoryLimit = 100

var errJobBusy = errors.New("a backup or restore is already using this database or storage")

type job struct {
	Database   string
	Storage    string
	Schedule   string
	Object     string
	Status     string
	Detail     string
	StartedAt  time.Time
	FinishedAt time.Time
}

func (j job) Action() string {
	if j.Schedule != "" {
		return "Backup"
	}
	return "Restore"
}

func (s *server) submitScheduledBackup(name string, schedule scheduleConfig) {
	record := job{Schedule: name, Database: schedule.Database, Storage: schedule.Storage}
	if err := s.startJob(record); errors.Is(err, errJobBusy) {
		record.StartedAt = time.Now()
		record.FinishedAt = record.StartedAt
		record.Status = "Skipped"
		record.Detail = err.Error()
		s.mu.Lock()
		s.recordFinished(record)
		s.mu.Unlock()
		s.notifySchedule(record)
	}
}

func (s *server) startJob(record job) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ctx.Err(); err != nil {
		return err
	}
	for _, active := range s.active {
		if active.Database == record.Database || active.Storage == record.Storage {
			return errJobBusy
		}
	}
	record.StartedAt = time.Now()
	record.Status = "Running"
	s.active[record.Database] = record
	if record.Schedule != "" {
		s.lastRuns[record.Schedule] = record
	}
	s.workers.Go(func() { s.executeJob(record) })
	return nil
}

func (s *server) executeJob(record job) {
	ctx, cancel := context.WithTimeout(s.ctx, s.config.OperationTimeout)
	defer cancel()
	err := s.runTool(ctx, record)
	record.FinishedAt = time.Now()
	record.Status = "Succeeded"
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		record.Status, record.Detail = "Timed out", "Operation exceeded operationTimeout."
	case errors.Is(err, context.Canceled):
		record.Status, record.Detail = "Interrupted", "The server shut down during this operation."
	case err != nil:
		record.Status, record.Detail = "Failed", err.Error()
	}
	if record.Schedule == "" && err != nil {
		record.Detail += " The target database may contain partial changes."
	}
	s.mu.Lock()
	delete(s.active, record.Database)
	s.recordFinished(record)
	s.mu.Unlock()
	slog.Info("backup server job finished", "action", record.Action(), "schedule", record.Schedule,
		"database", record.Database, "storage", record.Storage, "status", record.Status, "detail", record.Detail)
	if record.Schedule != "" {
		s.notifySchedule(record)
		select {
		case s.refresh <- struct{}{}:
		default:
		}
	}
}

// recordFinished is called with mu held.
func (s *server) recordFinished(record job) {
	s.history = append(s.history, record)
	if len(s.history) > jobHistoryLimit {
		s.history = s.history[1:]
	}
	if record.Schedule != "" && !s.lastRuns[record.Schedule].StartedAt.After(record.StartedAt) {
		s.lastRuns[record.Schedule] = record
	}
}

func (s *server) runTool(ctx context.Context, record job) error {
	store := s.config.Storages[record.Storage]
	database := s.config.Databases[record.Database]
	archive := record.Schedule != ""
	command := archiveCommand(database.Type, archive)
	executable, err := findTool(command)
	if err != nil {
		return fmt.Errorf("%s is not installed next to backup-server or on PATH", command)
	}
	workspace, err := os.MkdirTemp("", "backup-server-")
	if err != nil {
		return errors.New("could not create a job workspace")
	}
	defer func() {
		if err := os.RemoveAll(workspace); err != nil {
			slog.Error("could not clean up backup server job workspace", "error", err)
		}
	}()

	child := exec.CommandContext(ctx, executable)
	child.Cancel = func() error { return child.Process.Signal(syscall.SIGTERM) }
	child.WaitDelay = 5 * time.Second
	child.Env = toolEnvironment(command, database, store, record, s.config.Schedules[record.Schedule], workspace)
	// The CLI can print credentials or database contents in provider errors.
	// Report the exit status without copying the child's output into HTTP or logs.
	if err := child.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return fmt.Errorf("%s failed (%s)", command, exit.ProcessState)
		}
		return fmt.Errorf("could not execute %s", command)
	}
	return nil
}

func archiveCommand(databaseType string, archive bool) string {
	family := databaseType
	if databaseType == mongodb {
		family = "mongo"
	}
	if archive {
		return family + "-archive"
	}
	return family + "-unarchive"
}

func findTool(name string) (string, error) {
	if ownPath, err := os.Executable(); err == nil {
		if path, err := exec.LookPath(filepath.Join(filepath.Dir(ownPath), name)); err == nil {
			return path, nil
		}
	}
	return exec.LookPath(name)
}

func toolEnvironment(command string, database databaseConfig, store storageConfig, record job, schedule scheduleConfig, workspace string) []string {
	// The CLI flags fall back to shared and unprefixed variables. Inherit only
	// process settings needed by the executables, TLS, proxies, and GCS ADC.
	var environment []string
	for _, item := range os.Environ() {
		key, _, _ := strings.Cut(item, "=")
		key = strings.ToUpper(key)
		switch key {
		case "PATH", "HOME", "USERPROFILE", "TMPDIR", "TMP", "TEMP", "SYSTEMROOT", "WINDIR",
			"LANG", "TZ", "ZONEINFO", "SSL_CERT_FILE", "SSL_CERT_DIR", "HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY",
			"GOOGLE_APPLICATION_CREDENTIALS", "GOOGLE_CLOUD_QUOTA_PROJECT", "GCE_METADATA_HOST", "GCE_METADATA_IP":
			environment = append(environment, item)
		default:
			if strings.HasPrefix(key, "LC_") {
				environment = append(environment, item)
			}
		}
	}
	// The existing storage flag names correspond to these environment suffixes.
	prefix := strings.ToUpper(strings.ReplaceAll(command, "-", "")) + "__"
	for name, value := range store.Settings {
		key := strings.ToUpper(strings.ReplaceAll(name, "-", "_"))
		environment = append(environment, prefix+key+"="+value)
	}
	environment = append(environment, prefix+"URI="+database.URI)
	if database.Type == mongodb {
		environment = append(environment, prefix+"DB="+database.Database)
	}
	if record.Schedule != "" {
		return append(environment, prefix+"DUMP_PATH="+workspace, prefix+"EXPIRY_DAYS="+strconv.Itoa(schedule.ExpiryDays))
	}
	if database.Type == mongodb {
		environment = append(environment, prefix+"DIR="+store.SourceDatabase, prefix+"STOP_ON_ERROR=true")
	}
	return append(environment, prefix+"RESTORE_PATH="+workspace, prefix+"OBJECT_NAME="+record.Object)
}
