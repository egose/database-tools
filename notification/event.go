package notification

import (
	"context"
	"time"
)

// Event describes a notification independently of a specific delivery channel.
type Event struct {
	Success     bool
	Location    *time.Location
	Prefix      string
	Title       string
	DetailLabel string
	Detail      string
}

// EventSender is implemented by notification channels that accept structured events.
type EventSender interface {
	SendEvent(context.Context, Event) error
}

// BuildEventMessage builds the common representation used by all channels.
func BuildEventMessage(event Event) Message {
	timestamp := time.Now()
	if event.Location != nil {
		timestamp = timestamp.In(event.Location)
	}
	msg := Message{
		FilenameOrErrorLabel: event.DetailLabel,
		FilenameOrError:      redactSensitiveText(event.Detail),
		CurrentTime:          timestamp.Format("2006-01-02 15:04:05"),
	}
	msg.Text = joinPrefix(event.Prefix, event.Title)
	if event.Success {
		msg.Status = "Success"
		msg.Color = "#00AA00"
		return msg
	}
	msg.Status = "Failure"
	msg.Color = "#FF0000"
	return msg
}
