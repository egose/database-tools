package backupserver

import (
	"fmt"
	"log/slog"
	"strings"

	"github.com/egose/database-tools/internal/toolruntime"
	"github.com/egose/database-tools/notification"
)

type notificationConfig struct {
	Type                            string   `yaml:"type"`
	Prefix                          string   `yaml:"prefix"`
	NotifyOnFailureOnly             bool     `yaml:"notifyOnFailureOnly"`
	WebhookURL                      string   `yaml:"webhookURL"`
	Host                            string   `yaml:"host"`
	Port                            string   `yaml:"port"`
	Username                        string   `yaml:"username"`
	Password                        string   `yaml:"password"`
	From                            string   `yaml:"from"`
	To                              []string `yaml:"to"`
	Region                          string   `yaml:"region"`
	Endpoint                        string   `yaml:"endpoint"`
	AccessKeyID                     string   `yaml:"accessKeyID"`
	SecretAccessKey                 string   `yaml:"secretAccessKey"`
	AllowInsecureHTTPInDevelopment  bool     `yaml:"allowInsecureHTTPInDevelopment"`
	AllowInsecureNoTLSInDevelopment bool     `yaml:"allowInsecureNoTLSInDevelopment"`
	sender                          notification.EventSender
}

func (n *notificationConfig) validate() error {
	for _, value := range []*string{
		&n.Type, &n.Prefix, &n.WebhookURL, &n.Host, &n.Port, &n.Username, &n.Password,
		&n.From, &n.Region, &n.Endpoint, &n.AccessKeyID, &n.SecretAccessKey,
	} {
		expanded, err := expandEnv(*value)
		if err != nil {
			return err
		}
		*value = expanded
	}
	for index, recipient := range n.To {
		expanded, err := expandEnv(recipient)
		if err != nil {
			return fmt.Errorf("to: %w", err)
		}
		n.To[index] = expanded
	}

	allowed := map[string]bool{"prefix": true}
	switch n.Type {
	case "slack", "rocketchat":
		allowed["webhookURL"] = true
		allowed["allowInsecureHTTPInDevelopment"] = true
		if n.WebhookURL == "" {
			return fmt.Errorf("%s webhookURL is required", n.Type)
		}
	case "smtp":
		for _, name := range []string{"host", "port", "username", "password", "from", "to", "allowInsecureNoTLSInDevelopment"} {
			allowed[name] = true
		}
	case "ses":
		for _, name := range []string{"from", "to", "region", "endpoint", "accessKeyID", "secretAccessKey", "allowInsecureHTTPInDevelopment"} {
			allowed[name] = true
		}
	default:
		return fmt.Errorf("type must be slack, rocketchat, smtp or ses")
	}
	if err := n.rejectUnexpectedFields(allowed); err != nil {
		return err
	}

	var sender notification.EventSender
	var err error
	switch n.Type {
	case "slack":
		item := new(notification.Slack)
		err = item.Init(n.WebhookURL, n.Prefix, n.NotifyOnFailureOnly, n.AllowInsecureHTTPInDevelopment)
		sender = item
	case "rocketchat":
		item := new(notification.RocketChat)
		err = item.Init(n.WebhookURL, n.Prefix, n.NotifyOnFailureOnly, n.AllowInsecureHTTPInDevelopment)
		sender = item
	case "smtp":
		item := new(notification.SMTP)
		err = item.Init(n.Host, n.Port, n.Username, n.Password, n.From, strings.Join(n.To, ","), n.Prefix, n.NotifyOnFailureOnly, n.AllowInsecureNoTLSInDevelopment)
		sender = item
	case "ses":
		item := new(notification.SES)
		err = item.Init(n.Endpoint, n.Region, n.AccessKeyID, n.SecretAccessKey, n.From, strings.Join(n.To, ","), n.Prefix, n.NotifyOnFailureOnly, n.AllowInsecureHTTPInDevelopment)
		sender = item
	}
	if err != nil {
		return err
	}
	n.sender = sender
	return nil
}

func (n *notificationConfig) rejectUnexpectedFields(allowed map[string]bool) error {
	fields := []struct {
		name  string
		value string
	}{
		{"prefix", n.Prefix}, {"webhookURL", n.WebhookURL}, {"host", n.Host}, {"port", n.Port},
		{"username", n.Username}, {"password", n.Password}, {"from", n.From}, {"to", strings.Join(n.To, "")},
		{"region", n.Region}, {"endpoint", n.Endpoint}, {"accessKeyID", n.AccessKeyID}, {"secretAccessKey", n.SecretAccessKey},
	}
	for _, field := range fields {
		if field.value != "" && !allowed[field.name] {
			return fmt.Errorf("%s is not supported by %s notifications", field.name, n.Type)
		}
	}
	if n.AllowInsecureHTTPInDevelopment && !allowed["allowInsecureHTTPInDevelopment"] {
		return fmt.Errorf("allowInsecureHTTPInDevelopment is not supported by %s notifications", n.Type)
	}
	if n.AllowInsecureNoTLSInDevelopment && !allowed["allowInsecureNoTLSInDevelopment"] {
		return fmt.Errorf("allowInsecureNoTLSInDevelopment is not supported by %s notifications", n.Type)
	}
	return nil
}

func (s *server) notifySchedule(record job) {
	schedule := s.config.Schedules[record.Schedule]
	success := record.Status == "Succeeded"
	event := notification.Event{
		Success: success, Location: schedule.location,
		Title:       fmt.Sprintf("Scheduled backup %q %s", record.Schedule, strings.ToLower(record.Status)),
		DetailLabel: "Error",
		Detail:      fmt.Sprintf("Database: %s\nStorage: %s\n%s", record.Database, record.Storage, record.Detail),
	}
	if success {
		event.Title = fmt.Sprintf("Scheduled backup %q completed successfully", record.Schedule)
		event.DetailLabel = "Backup"
		event.Detail = fmt.Sprintf("Database: %s\nStorage: %s", record.Database, record.Storage)
	}
	for _, name := range schedule.Notifications {
		channel := s.config.Notifications[name]
		if success && channel.NotifyOnFailureOnly {
			continue
		}
		ctx, cancel := toolruntime.OperationContext(s.ctx, s.config.NotificationTimeout)
		err := channel.sender.SendEvent(ctx, event)
		cancel()
		if err != nil {
			slog.Error("backup server notification failed", "schedule", record.Schedule, "channel", name, "type", channel.Type, "error", redactNotificationError(err, channel))
		}
	}
}

func redactNotificationError(err error, channel notificationConfig) string {
	message := err.Error()
	for _, secret := range []string{channel.WebhookURL, channel.Password, channel.SecretAccessKey, channel.AccessKeyID, channel.Endpoint} {
		if secret != "" {
			message = strings.ReplaceAll(message, secret, "REDACTED")
		}
	}
	return message
}
