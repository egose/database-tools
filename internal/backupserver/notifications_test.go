package backupserver

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egose/database-tools/notification"
)

type eventSenderFunc func(context.Context, notification.Event) error

func (f eventSenderFunc) SendEvent(ctx context.Context, event notification.Event) error {
	return f(ctx, event)
}

type eventRecorder struct {
	events []notification.Event
}

func (r *eventRecorder) SendEvent(_ context.Context, event notification.Event) error {
	r.events = append(r.events, event)
	return nil
}

func TestExampleConfigNotifications(t *testing.T) {
	for name, value := range map[string]string{
		"OPS_SLACK_WEBHOOK_URL":        "https://hooks.slack.example/services/test",
		"BACKUP_SMTP_USERNAME":         "backups@example.com",
		"BACKUP_SMTP_PASSWORD":         "test-password", // pragma: allowlist secret
		"APP_SOURCE_URI":               "postgresql://localhost:1/source",
		"APP_RECOVERY_URI":             "postgresql://localhost:1/recovery",
		"MONGO_RECOVERY_URI":           "mongodb://localhost:1/recovery",
		"BACKUP_AWS_ACCESS_KEY_ID":     "test-access-key",
		"BACKUP_AWS_SECRET_ACCESS_KEY": "test-secret-key", // pragma: allowlist secret
	} {
		t.Setenv(name, value)
	}
	cfg, err := loadConfig(filepath.Join("..", "..", "examples", "backup-server.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Schedules["app-nightly"].Notifications; len(got) != 2 || got[0] != "ops-slack" || got[1] != "dba-email" {
		t.Fatalf("example schedule notifications: %v", got)
	}
}

func TestReadConfigNotifications(t *testing.T) {
	t.Setenv("BACKUP_SERVER_TEST_SLACK_URL", "https://hooks.slack.example/services/test")
	t.Setenv("BACKUP_SERVER_TEST_SMTP_PASSWORD", "test-password") // pragma: allowlist secret
	data := `notificationTimeout: 2s
notifications:
  ops-slack:
    type: slack
    webhookURL: ${BACKUP_SERVER_TEST_SLACK_URL}
    prefix: '[production]'
    notifyOnFailureOnly: true
  chat:
    type: rocketchat
    webhookURL: https://chat.example/hooks/test
  email:
    type: smtp
    host: smtp.example.com
    username: backups@example.com
    password: ${BACKUP_SERVER_TEST_SMTP_PASSWORD}
    from: backups@example.com
    to: [dba@example.com, ops@example.com]
  ses:
    type: ses
    region: us-east-1
    from: backups@example.com
    to: [dba@example.com]
databases:
  source: {type: postgres, uri: 'postgresql://localhost:1/source'}
storages:
  archive:
    databaseType: postgres
    settings: {local-path: /backups}
schedules:
  nightly:
    database: source
    storage: archive
    cron: '0 2 * * *'
    notifications: [ops-slack, email]
`
	cfg, err := readConfig(strings.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.NotificationTimeout != 2*time.Second || len(cfg.Notifications) != 4 {
		t.Fatalf("notification configuration: %+v", cfg)
	}
	for name, channel := range cfg.Notifications {
		if channel.sender == nil {
			t.Errorf("notification %q has no sender", name)
		}
	}
	if got := cfg.Notifications["email"].To; len(got) != 2 || got[1] != "ops@example.com" {
		t.Fatalf("SMTP recipients: %v", got)
	}
	if got := cfg.Schedules["nightly"].Notifications; len(got) != 2 || got[0] != "ops-slack" {
		t.Fatalf("schedule notifications: %v", got)
	}
}

func TestReadConfigRejectsInvalidNotifications(t *testing.T) {
	base := `notifications:
  ops:
    type: slack
    webhookURL: https://hooks.slack.example/services/test
databases:
  source: {type: postgres, uri: 'postgresql://localhost:1/source'}
storages:
  archive:
    databaseType: postgres
    settings: {local-path: /backups}
schedules:
  nightly: {database: source, storage: archive, cron: '0 2 * * *', notifications: [ops]}
`
	for _, test := range []struct{ name, from, to, want string }{
		{"unknown type", "type: slack", "type: email", "type must be"},
		{"insecure webhook", "webhookURL: https://", "webhookURL: http://", "must use HTTPS"},
		{"irrelevant setting", "webhookURL:", "host: smtp.example.com\n    webhookURL:", "not supported"},
		{"unknown reference", "notifications: [ops]", "notifications: [missing]", "unknown notification"},
		{"duplicate reference", "notifications: [ops]", "notifications: [ops, ops]", "repeats notification"},
		{"invalid name", "  ops:", "  'bad name':", "invalid notification name"},
	} {
		t.Run(test.name, func(t *testing.T) {
			data := strings.Replace(base, test.from, test.to, 1)
			_, err := readConfig(strings.NewReader(data))
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("error = %v, want %q", err, test.want)
			}
		})
	}
}

func TestScheduleNotificationsFollowJobOutcomes(t *testing.T) {
	var deliveries []string
	var events []notification.Event
	location, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	newSender := func(name string, sendErr error) notificationConfig {
		return notificationConfig{Type: "slack", sender: eventSenderFunc(func(_ context.Context, event notification.Event) error {
			deliveries = append(deliveries, name)
			events = append(events, event)
			return sendErr
		})}
	}
	cfg := config{
		NotificationTimeout: time.Second,
		Notifications: map[string]notificationConfig{
			"always":  newSender("always", nil),
			"failure": {Type: "slack", NotifyOnFailureOnly: true, sender: newSender("failure", nil).sender},
			"broken":  newSender("broken", errors.New("delivery unavailable")),
		},
		Schedules: map[string]scheduleConfig{
			"nightly": {Notifications: []string{"always", "failure", "broken"}, location: location},
		},
	}
	s := newServer(t.Context(), cfg, "admin", "test")
	s.notifySchedule(job{Schedule: "nightly", Database: "source", Storage: "archive", Status: "Succeeded"})
	if got := strings.Join(deliveries, ","); got != "always,broken" {
		t.Fatalf("success deliveries = %q", got)
	}
	if len(events) != 2 || !events[0].Success || events[0].Location != location || events[0].DetailLabel != "Backup" ||
		!strings.Contains(events[0].Title, `"nightly" completed successfully`) ||
		!strings.Contains(events[0].Detail, "Database: source\nStorage: archive") {
		t.Fatalf("success events: %+v", events)
	}

	deliveries, events = nil, nil
	s.notifySchedule(job{Schedule: "nightly", Database: "source", Storage: "archive", Status: "Failed", Detail: "backup command failed"})
	if got := strings.Join(deliveries, ","); got != "always,failure,broken" {
		t.Fatalf("failure deliveries = %q", got)
	}
	if len(events) != 3 || events[0].Success || !strings.Contains(events[0].Detail, "backup command failed") ||
		!strings.Contains(events[0].Detail, "Database: source\nStorage: archive") {
		t.Fatalf("failure events: %+v", events)
	}

	deliveries, events = nil, nil
	s.notifySchedule(job{Schedule: "nightly", Status: "Skipped", Detail: errJobBusy.Error()})
	if len(deliveries) != 3 || !strings.Contains(events[0].Title, "skipped") || events[0].Success {
		t.Fatalf("skipped event: %+v", events)
	}

	deliveries = nil
	s.config.Schedules["nightly"] = scheduleConfig{}
	s.notifySchedule(job{Schedule: "nightly", Status: "Succeeded"})
	if len(deliveries) != 0 {
		t.Fatalf("unconfigured schedule sent notifications: %v", deliveries)
	}
}

func TestNotificationErrorRedaction(t *testing.T) {
	channel := notificationConfig{
		WebhookURL: "https://hooks.example/secret-path", Password: "mail-password", // pragma: allowlist secret
		SecretAccessKey: "ses-secret", AccessKeyID: "ses-key", Endpoint: "https://ses.example/endpoint", // pragma: allowlist secret
	}
	err := errors.New("failed: https://hooks.example/secret-path mail-password ses-secret ses-key https://ses.example/endpoint")
	if got, want := redactNotificationError(err, channel), "failed: REDACTED REDACTED REDACTED REDACTED REDACTED"; got != want {
		t.Fatalf("redactNotificationError() = %q, want %q", got, want)
	}
}

func TestScheduleNotificationTimeoutDoesNotBlockOtherChannels(t *testing.T) {
	var delivered bool
	cfg := config{
		NotificationTimeout: 20 * time.Millisecond,
		Notifications: map[string]notificationConfig{
			"slow": {Type: "slack", sender: eventSenderFunc(func(ctx context.Context, _ notification.Event) error {
				<-ctx.Done()
				return ctx.Err()
			})},
			"next": {Type: "slack", sender: eventSenderFunc(func(context.Context, notification.Event) error {
				delivered = true
				return nil
			})},
		},
		Schedules: map[string]scheduleConfig{"nightly": {Notifications: []string{"slow", "next"}, location: time.UTC}},
	}
	s := newServer(t.Context(), cfg, "admin", "test")
	started := time.Now()
	s.notifySchedule(job{Schedule: "nightly", Status: "Failed", Detail: "failed"})
	if !delivered {
		t.Fatal("a timed-out channel blocked the next channel")
	}
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatal(fmt.Sprintf("notification timeout took %s", elapsed))
	}
}
