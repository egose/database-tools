package backupserver

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/egose/database-tools/internal/postgresclient"
	"github.com/egose/database-tools/internal/toolconfig"
	"github.com/egose/database-tools/storage"
	"go.mongodb.org/mongo-driver/v2/x/mongo/driver/connstring"
	"gopkg.in/yaml.v2"
)

const (
	postgres = "postgres"
	mongodb  = "mongodb"
)

type config struct {
	ListenAddress       string                        `yaml:"listenAddress"`
	CheckInterval       time.Duration                 `yaml:"checkInterval"`
	CheckTimeout        time.Duration                 `yaml:"checkTimeout"`
	OperationTimeout    time.Duration                 `yaml:"operationTimeout"`
	NotificationTimeout time.Duration                 `yaml:"notificationTimeout"`
	Databases           map[string]databaseConfig     `yaml:"databases"`
	Storages            map[string]storageConfig      `yaml:"storages"`
	Notifications       map[string]notificationConfig `yaml:"notifications"`
	Schedules           map[string]scheduleConfig     `yaml:"schedules"`
}

type databaseConfig struct {
	Type         string `yaml:"type"`
	URI          string `yaml:"uri"`
	Database     string `yaml:"database"`
	AllowRestore bool   `yaml:"allowRestore"`
}

type storageConfig struct {
	DatabaseType   string            `yaml:"databaseType"`
	SourceDatabase string            `yaml:"sourceDatabase"`
	Settings       map[string]string `yaml:"settings"`
	options        toolconfig.StorageOptions
	backend        string
}

type scheduleConfig struct {
	Database      string   `yaml:"database"`
	Storage       string   `yaml:"storage"`
	Cron          string   `yaml:"cron"`
	TimeZone      string   `yaml:"timeZone"`
	ExpiryDays    int      `yaml:"expiryDays"`
	Notifications []string `yaml:"notifications"`
	location      *time.Location
}

var (
	configName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,62}$`)
	envRef     = regexp.MustCompile(`\$\{[A-Za-z_][A-Za-z0-9_]*\}`)
)

func loadConfig(path string) (config, error) {
	file, err := os.Open(path)
	if err != nil {
		return config{}, err
	}
	defer file.Close()
	return readConfig(file)
}

func readConfig(file io.Reader) (config, error) {
	cfg := config{
		ListenAddress: "127.0.0.1:8080", CheckInterval: 30 * time.Second,
		CheckTimeout: 10 * time.Second, OperationTimeout: 2 * time.Hour,
		NotificationTimeout: 30 * time.Second,
	}
	decoder := yaml.NewDecoder(file)
	decoder.SetStrict(true)
	if err := decoder.Decode(&cfg); err != nil {
		// YAML errors can include the original value, including credentials.
		return config{}, errors.New("invalid backup-server YAML: check for syntax errors, duplicate or unknown keys, and invalid value types")
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return config{}, errors.New("configuration must contain one YAML document")
	}
	if err := cfg.validate(); err != nil {
		return config{}, err
	}
	return cfg, nil
}

func (c *config) validate() error {
	if c.ListenAddress == "" || c.CheckInterval <= 0 || c.CheckTimeout <= 0 || c.OperationTimeout <= 0 || c.NotificationTimeout <= 0 {
		return errors.New("listenAddress must be nonempty and checkInterval, checkTimeout, operationTimeout and notificationTimeout must be positive")
	}
	if len(c.Storages) == 0 {
		return errors.New("configure at least one storage")
	}
	for name, db := range c.Databases {
		if !configName.MatchString(name) {
			return fmt.Errorf("invalid database name %q (use letters, digits, hyphens or underscores)", name)
		}
		if err := db.validate(); err != nil {
			return fmt.Errorf("database %q: %w", name, err)
		}
		c.Databases[name] = db
	}
	for name, store := range c.Storages {
		if !configName.MatchString(name) {
			return fmt.Errorf("invalid storage name %q (use letters, digits, hyphens or underscores)", name)
		}
		if err := store.validate(); err != nil {
			return fmt.Errorf("storage %q: %w", name, err)
		}
		c.Storages[name] = store
	}
	for name, channel := range c.Notifications {
		if !configName.MatchString(name) {
			return fmt.Errorf("invalid notification name %q (use letters, digits, hyphens or underscores)", name)
		}
		if err := channel.validate(); err != nil {
			return fmt.Errorf("notification %q: %w", name, err)
		}
		c.Notifications[name] = channel
	}
	storageSources := make(map[string]string)
	for name, schedule := range c.Schedules {
		if !configName.MatchString(name) {
			return fmt.Errorf("invalid schedule name %q (use letters, digits, hyphens or underscores)", name)
		}
		db, store := c.Databases[schedule.Database], c.Storages[schedule.Storage]
		if db.Type == "" || store.DatabaseType != db.Type {
			return fmt.Errorf("schedule %q must reference a configured database and storage of the same database type", name)
		}
		if db.Type == mongodb && store.SourceDatabase != db.Database {
			return fmt.Errorf("schedule %q: storage sourceDatabase must match the MongoDB database", name)
		}
		if source, ok := storageSources[schedule.Storage]; ok && source != schedule.Database {
			return fmt.Errorf("schedule %q: storage %q already has a different scheduled source; configure a separate backup prefix", name, schedule.Storage)
		}
		storageSources[schedule.Storage] = schedule.Database
		if schedule.ExpiryDays < 0 || strings.TrimSpace(schedule.Cron) == "" {
			return fmt.Errorf("schedule %q requires a cron expression and nonnegative expiryDays", name)
		}
		if schedule.TimeZone == "" {
			schedule.TimeZone = "UTC"
		}
		location, err := time.LoadLocation(schedule.TimeZone)
		if err != nil {
			return fmt.Errorf("schedule %q: invalid timeZone", name)
		}
		schedule.location = location
		seenNotifications := make(map[string]bool)
		for _, channel := range schedule.Notifications {
			if _, ok := c.Notifications[channel]; !ok {
				return fmt.Errorf("schedule %q references unknown notification %q", name, channel)
			}
			if seenNotifications[channel] {
				return fmt.Errorf("schedule %q repeats notification %q", name, channel)
			}
			seenNotifications[channel] = true
		}
		c.Schedules[name] = schedule
	}
	return nil
}

func (d *databaseConfig) validate() error {
	uri, err := expandEnv(d.URI)
	if err != nil {
		return err
	}
	if uri == "" || strings.ContainsRune(uri, '\x00') {
		return errors.New("a connection uri is required")
	}
	d.URI = uri
	switch d.Type {
	case postgres:
		if d.Database != "" {
			return errors.New("specify the PostgreSQL database in the uri path")
		}
		database, err := (postgresclient.ConnectionOptions{URI: uri}).DatabaseName()
		if err != nil || database == "" {
			return errors.New("requires a valid PostgreSQL uri with a database path")
		}
		// pg_restore treats --dbname values with this syntax as connection strings.
		if d.AllowRestore && (strings.Contains(database, "=") || strings.HasPrefix(database, "postgresql://") || strings.HasPrefix(database, "postgres://")) {
			return errors.New("the PostgreSQL database name cannot be a connection string")
		}
		d.Database = database
	case mongodb:
		uriDatabase, err := mongoDatabaseFromURI(uri)
		if err != nil {
			return err
		}
		if d.Database == "" {
			d.Database = uriDatabase
		}
		if !validMongoDatabase(d.Database) || (uriDatabase != "" && uriDatabase != d.Database) {
			return errors.New("a valid MongoDB database is required and must match the uri path when specified")
		}
	default:
		return errors.New("type must be postgres or mongodb")
	}
	return nil
}

func mongoDatabaseFromURI(uri string) (string, error) {
	if strings.HasPrefix(uri, "mongodb://") {
		// The MongoDB parser supports replica-set host lists and Unix sockets.
		parsed, err := connstring.ParseAndValidate(uri)
		if err == nil {
			return parsed.Database, nil
		}
	} else if strings.HasPrefix(uri, "mongodb+srv://") {
		// Leave SRV resolution to the health check and jobs so an unavailable
		// endpoint doesn't prevent the dashboard from starting.
		parsed, err := url.Parse(uri)
		if err == nil && parsed.Host != "" && parsed.Fragment == "" && parsed.Port() == "" && !strings.Contains(parsed.Host, ",") {
			return strings.TrimPrefix(parsed.Path, "/"), nil
		}
	}
	return "", errors.New("requires a valid MongoDB uri")
}

func (s *storageConfig) validate() error {
	var defaultPrefix string
	switch s.DatabaseType {
	case postgres:
		defaultPrefix = storage.PostgreSQLDefaultBackupPrefix
		if s.SourceDatabase != "" {
			return errors.New("sourceDatabase is only used for MongoDB storage")
		}
	case mongodb:
		defaultPrefix = storage.MongoDefaultBackupPrefix
		if s.SourceDatabase != "" && !validMongoDatabase(s.SourceDatabase) {
			return errors.New("sourceDatabase must be a valid MongoDB database name")
		}
	default:
		return errors.New("databaseType must be postgres or mongodb")
	}

	flags := flag.NewFlagSet("storage settings", flag.ContinueOnError)
	bindings := toolconfig.BindStorageFlagsWithDefaultPrefix(flags, nil, defaultPrefix)
	for name, raw := range s.Settings {
		setting := flags.Lookup(name)
		if setting == nil {
			return fmt.Errorf("unknown storage setting %q", name)
		}
		value, err := expandEnv(raw)
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		if strings.ContainsRune(value, '\x00') || (value != "" && setting.Value.Set(value) != nil) {
			return fmt.Errorf("invalid value for %s", name)
		}
		// Match the canonical values that the archive and restore commands parse.
		s.Settings[name] = setting.Value.String()
	}
	bindings.Apply(&s.options)
	s.options.BackupPrefix = storage.NormalizeBackupPrefixWithDefault(s.options.BackupPrefix, defaultPrefix)
	prefix := strings.TrimSuffix(s.options.BackupPrefix, "/")
	if !fs.ValidPath(prefix) || prefix == "." || strings.ContainsAny(prefix, "\\\r\n") {
		return errors.New("backup-prefix must be a relative path without empty, '.' or '..' components")
	}
	if err := s.options.Validate(); err != nil {
		return err
	}
	backends := map[string]string{
		storage.BackendLocal: s.options.LocalPath,
		storage.BackendAWS:   s.options.AWSBucket,
		storage.BackendAzure: s.options.AZContainerName,
		storage.BackendGCP:   s.options.GCPBucket,
	}
	for name, location := range backends {
		if location != "" {
			if s.backend != "" {
				return errors.New("configure exactly one backend per storage name")
			}
			s.backend = name
		}
	}
	if s.backend == "" {
		return errors.New("configure local-path, aws-bucket, az-container-name or gcp-bucket")
	}
	if s.backend == storage.BackendLocal {
		absolute, err := filepath.Abs(s.options.LocalPath)
		if err != nil {
			return errors.New("cannot resolve local-path")
		}
		s.options.LocalPath = absolute
		s.Settings["local-path"] = absolute
	}
	s.Settings["backup-prefix"] = s.options.BackupPrefix
	return nil
}

func validMongoDatabase(name string) bool {
	return name != "" && len(name) <= 63 && !strings.ContainsAny(name, "/\\.$\"*<>:|? \x00\t\r\n")
}

func expandEnv(value string) (string, error) {
	var missing string
	result := envRef.ReplaceAllStringFunc(value, func(reference string) string {
		key := reference[2 : len(reference)-1]
		resolved := os.Getenv(key)
		if resolved == "" {
			missing = key
		}
		return resolved
	})
	if missing != "" {
		return "", fmt.Errorf("environment variable %s is unset or empty", missing)
	}
	return result, nil
}
