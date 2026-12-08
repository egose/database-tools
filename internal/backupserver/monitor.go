package backupserver

import (
	"context"
	"sync"
	"time"

	"github.com/egose/database-tools/internal/postgresclient"
	"github.com/egose/database-tools/storage"
	"go.mongodb.org/mongo-driver/v2/mongo"
	"go.mongodb.org/mongo-driver/v2/mongo/options"
)

type checkStatus struct {
	CheckedAt time.Time
	Problem   string
}

func (status checkStatus) Label() string {
	switch {
	case status.CheckedAt.IsZero():
		return "Pending"
	case status.Problem != "":
		return "Unavailable"
	default:
		return "Available"
	}
}

type storageStatus struct {
	checkStatus
	ListedAt time.Time
	Backups  []storage.BackupObject
}

func (s *server) monitorLoop() {
	ticker := time.NewTicker(s.config.CheckInterval)
	defer ticker.Stop()
	for s.ctx.Err() == nil {
		s.checkAll()
		select {
		case <-s.ctx.Done():
			return
		case <-ticker.C:
		case <-s.refresh:
		}
	}
}

func (s *server) checkAll() {
	var checks sync.WaitGroup
	for name, store := range s.config.Storages {
		checks.Go(func() { s.checkStorage(name, store) })
	}
	for name, database := range s.config.Databases {
		checks.Go(func() { s.checkDatabase(name, database) })
	}
	checks.Wait()
}

func (s *server) checkStorage(name string, store storageConfig) {
	ctx, cancel := context.WithTimeout(s.ctx, s.config.CheckTimeout)
	defer cancel()
	backups, err := listStorage(ctx, store)
	status := resultOfCheck(ctx, err, "Could not list backups; check storage access and connectivity.")

	s.mu.Lock()
	defer s.mu.Unlock()
	current := s.storages[name]
	current.checkStatus = status
	if status.Problem == "" {
		current.ListedAt = status.CheckedAt
		current.Backups = backups
	}
	s.storages[name] = current
}

func listStorage(ctx context.Context, store storageConfig) ([]storage.BackupObject, error) {
	backend, err := store.options.GetCatalogStorage(ctx, store.backend)
	if err != nil {
		return nil, err
	}
	defer backend.Close()
	return backend.ListBackups(ctx)
}

func (s *server) checkDatabase(name string, database databaseConfig) {
	ctx, cancel := context.WithTimeout(s.ctx, s.config.CheckTimeout)
	defer cancel()
	var err error
	if database.Type == postgres {
		err = postgresclient.NewRunner().Ping(ctx, postgresclient.ConnectionOptions{URI: database.URI})
	} else {
		err = pingMongo(ctx, database.URI)
	}
	status := resultOfCheck(ctx, err, "Could not connect; check endpoint credentials and connectivity.")
	s.mu.Lock()
	s.databases[name] = status
	s.mu.Unlock()
}

func pingMongo(ctx context.Context, uri string) error {
	client, err := mongo.Connect(options.Client().ApplyURI(uri))
	if err != nil {
		return err
	}
	defer func() {
		closeCtx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = client.Disconnect(closeCtx)
	}()
	return client.Ping(ctx, nil)
}

func resultOfCheck(ctx context.Context, err error, failure string) checkStatus {
	result := checkStatus{CheckedAt: time.Now()}
	// Provider errors may contain credentials or other connection details.
	if ctx.Err() == context.DeadlineExceeded {
		result.Problem = "Check timed out."
	} else if err != nil {
		result.Problem = failure
	}
	return result
}
