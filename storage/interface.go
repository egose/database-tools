package storage

import (
	"context"
	"io"
	"time"
)

type ArchiveStorage interface {
	Upload(context.Context, string, string) (string, error)
	DeleteOldObjects(context.Context, string) error
}

type RestoreStorage interface {
	Download(context.Context, string, string) error
	GetTargetObjectName(context.Context, string) (string, error)
}

type Lifecycle interface {
	Close() error
}

type BackendIdentifier interface {
	BackendName() string
}

type ArchiveBackend interface {
	ArchiveStorage
	Lifecycle
}

type RestoreBackend interface {
	RestoreStorage
	Lifecycle
	BackendIdentifier
}

// BackupObject is the metadata returned for a managed backup in storage.
type BackupObject struct {
	Name       string
	ModifiedAt time.Time
	SizeBytes  int64
}

type CatalogBackend interface {
	Lifecycle
	ListBackups(context.Context) ([]BackupObject, error)
	// OpenObject returns a stream and its length, or -1 for an unknown length.
	OpenObject(context.Context, string) (io.ReadCloser, int64, error)
}
