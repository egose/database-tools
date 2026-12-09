package backupserver

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"embed"
	"errors"
	"html/template"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/egose/database-tools/storage"
)

//go:embed web/*.html
var templates embed.FS

//go:embed web/style.css
var stylesheet string

type pageHeader struct {
	Title   string
	Refresh bool
}

type databaseView struct {
	Name         string
	Type         string
	Database     string
	AllowRestore bool
	Status       checkStatus
}

type storageView struct {
	Name    string
	Backend string
	Type    string
	Prefix  string
	Count   int
	Latest  time.Time
	Status  checkStatus
}

type scheduleView struct {
	Name string
	scheduleConfig
	NextRun time.Time
	LastRun job
}

type dashboardView struct {
	pageHeader
	Storages  []storageView
	Databases []databaseView
	Schedules []scheduleView
	Jobs      []job
}

type backupListView struct {
	pageHeader
	Name       string
	State      storageStatus
	Backups    []storage.BackupObject
	CanRestore bool
	Page       int
	Pages      int
	Previous   int
	Next       int
}

type restoreView struct {
	pageHeader
	Storage string
	File    string
	Targets []databaseView
	CSRF    string
	Problem string
}

func (s *server) handler() (http.Handler, error) {
	views, err := template.New("pages").Funcs(template.FuncMap{"formatTime": formatTime, "fileName": path.Base}).ParseFS(templates, "web/*.html")
	if err != nil {
		return nil, err
	}
	protected := http.NewServeMux()
	protected.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		render(w, views, "dashboard.html", http.StatusOK, s.dashboard())
	})
	protected.HandleFunc("GET /storages/{storage}", func(w http.ResponseWriter, r *http.Request) {
		s.renderBackups(w, r, views)
	})
	protected.HandleFunc("GET /storages/{storage}/backups/{file}/download", s.download)
	restore := func(w http.ResponseWriter, r *http.Request) {
		s.restore(w, r, views)
	}
	protected.HandleFunc("GET /storages/{storage}/backups/{file}/restore", restore)
	protected.HandleFunc("POST /storages/{storage}/backups/{file}/restore", restore)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "ok\n")
	})
	mux.HandleFunc("GET /static/style.css", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		_, _ = io.WriteString(w, stylesheet)
	})
	mux.Handle("/", s.requireAuth(http.NewCrossOriginProtection().Handler(protected)))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'self'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		mux.ServeHTTP(w, r)
	}), nil
}

func (s *server) requireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		username, password, ok := r.BasicAuth()
		userHash, passwordHash := sha256.Sum256([]byte(username)), sha256.Sum256([]byte(password))
		matched := subtle.ConstantTimeCompare(s.username[:], userHash[:]) & subtle.ConstantTimeCompare(s.password[:], passwordHash[:])
		if !ok || matched != 1 {
			w.Header().Set("WWW-Authenticate", `Basic realm="backup-server", charset="UTF-8"`)
			http.Error(w, "Admin credentials required", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *server) dashboard() dashboardView {
	view := dashboardView{pageHeader: pageHeader{Title: "Backup dashboard", Refresh: true}}
	s.mu.RLock()
	for name, store := range s.config.Storages {
		state := s.storages[name]
		row := storageView{Name: name, Type: store.DatabaseType, Backend: store.backend,
			Prefix: store.options.BackupPrefix, Status: state.checkStatus, Count: len(state.Backups)}
		if row.Count > 0 {
			row.Latest = state.Backups[0].ModifiedAt
		}
		view.Storages = append(view.Storages, row)
	}
	for name, db := range s.config.Databases {
		view.Databases = append(view.Databases, databaseView{
			Name: name, Type: db.Type, Database: db.Database, AllowRestore: db.AllowRestore, Status: s.databases[name],
		})
	}
	for name, schedule := range s.config.Schedules {
		view.Schedules = append(view.Schedules, scheduleView{Name: name, scheduleConfig: schedule, LastRun: s.lastRuns[name]})
	}
	view.Jobs = append(view.Jobs, s.history...)
	for _, record := range s.active {
		view.Jobs = append(view.Jobs, record)
	}
	s.mu.RUnlock()
	for i, schedule := range view.Schedules {
		view.Schedules[i].NextRun, _ = s.schedules[schedule.Name].NextRun()
	}
	slices.SortFunc(view.Storages, func(a, b storageView) int { return strings.Compare(a.Name, b.Name) })
	slices.SortFunc(view.Databases, func(a, b databaseView) int { return strings.Compare(a.Name, b.Name) })
	slices.SortFunc(view.Schedules, func(a, b scheduleView) int { return strings.Compare(a.Name, b.Name) })
	slices.SortFunc(view.Jobs, func(a, b job) int { return b.StartedAt.Compare(a.StartedAt) })
	return view
}

func (s *server) renderBackups(w http.ResponseWriter, r *http.Request, views *template.Template) {
	name := r.PathValue("storage")
	store, ok := s.config.Storages[name]
	if !ok {
		http.NotFound(w, r)
		return
	}
	s.mu.RLock()
	state := s.storages[name]
	s.mu.RUnlock()
	const pageSize = 50
	pages := max(1, (len(state.Backups)+pageSize-1)/pageSize)
	page := 1
	if raw := r.URL.Query().Get("page"); raw != "" {
		var err error
		page, err = strconv.Atoi(raw)
		if err != nil || page < 1 || page > pages {
			http.Error(w, "Invalid backup page", http.StatusBadRequest)
			return
		}
	}
	from := (page - 1) * pageSize
	view := backupListView{
		pageHeader: pageHeader{Title: "Backups: " + name}, Name: name, State: state,
		Backups: state.Backups[from:min(from+pageSize, len(state.Backups))], CanRestore: len(s.restoreTargets(store)) > 0,
		Page: page, Pages: pages, Previous: page - 1,
	}
	if page < pages {
		view.Next = page + 1
	}
	render(w, views, "backups.html", http.StatusOK, view)
}

func (s *server) backupForRequest(r *http.Request) (storageConfig, storage.BackupObject, bool) {
	name, file := r.PathValue("storage"), r.PathValue("file")
	store, ok := s.config.Storages[name]
	if ok {
		s.mu.RLock()
		backups := s.storages[name].Backups
		s.mu.RUnlock()
		for _, object := range backups {
			if path.Base(object.Name) == file {
				return store, object, true
			}
		}
	}
	return storageConfig{}, storage.BackupObject{}, false
}

func (s *server) download(w http.ResponseWriter, r *http.Request) {
	store, object, ok := s.backupForRequest(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), s.config.OperationTimeout)
	defer cancel()
	if deadline, ok := ctx.Deadline(); ok {
		_ = http.NewResponseController(w).SetWriteDeadline(deadline)
	}
	backend, err := store.options.GetCatalogStorage(ctx, store.backend)
	if err != nil {
		http.Error(w, "Could not open backup storage", http.StatusBadGateway)
		return
	}
	defer backend.Close()
	reader, size, err := backend.OpenObject(ctx, object.Name)
	if err != nil {
		http.Error(w, "Could not open backup; it may no longer be available", http.StatusBadGateway)
		return
	}
	defer reader.Close()
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": path.Base(object.Name)}))
	if size >= 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	}
	if r.Method == http.MethodHead {
		return
	}
	if written, err := io.Copy(w, reader); err != nil || (size >= 0 && written != size) {
		// Abort an incomplete stream so it cannot be mistaken for a successful download.
		panic(http.ErrAbortHandler)
	}
}

func (s *server) restoreTargets(store storageConfig) []databaseView {
	var targets []databaseView
	for name, db := range s.config.Databases {
		if canRestore(store, db) {
			targets = append(targets, databaseView{Name: name, Database: db.Database})
		}
	}
	slices.SortFunc(targets, func(a, b databaseView) int { return strings.Compare(a.Name, b.Name) })
	return targets
}

func canRestore(store storageConfig, db databaseConfig) bool {
	return db.AllowRestore && db.Type == store.DatabaseType && (db.Type != mongodb || store.SourceDatabase != "")
}

func (s *server) restore(w http.ResponseWriter, r *http.Request, views *template.Template) {
	store, object, ok := s.backupForRequest(r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	view := restoreView{
		pageHeader: pageHeader{Title: "Restore backup"}, Storage: r.PathValue("storage"), File: path.Base(object.Name),
		Targets: s.restoreTargets(store), CSRF: s.csrf,
	}
	if r.Method != http.MethodPost {
		render(w, views, "restore.html", http.StatusOK, view)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8<<10)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid restore form", http.StatusBadRequest)
		return
	}
	if subtle.ConstantTimeCompare([]byte(s.csrf), []byte(r.PostForm.Get("csrf"))) != 1 {
		http.Error(w, "Invalid restore form token; reload the form", http.StatusForbidden)
		return
	}
	target := r.PostForm.Get("database")
	if !canRestore(store, s.config.Databases[target]) || target != r.PostForm.Get("confirm") {
		view.Problem = "Select an eligible target and type its endpoint name to confirm."
		render(w, views, "restore.html", http.StatusBadRequest, view)
		return
	}
	if err := s.startJob(job{Database: target, Storage: view.Storage, Object: object.Name}); err != nil {
		if errors.Is(err, errJobBusy) {
			view.Problem = err.Error()
			render(w, views, "restore.html", http.StatusConflict, view)
			return
		}
		http.Error(w, "Server is shutting down", http.StatusServiceUnavailable)
		return
	}
	http.Redirect(w, r, "/#jobs", http.StatusSeeOther)
}

func render(w http.ResponseWriter, views *template.Template, page string, status int, data any) {
	var output bytes.Buffer
	if err := views.ExecuteTemplate(&output, page, data); err != nil {
		slog.Error("render backup server page", "page", page, "error", err)
		http.Error(w, "Could not render page", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = output.WriteTo(w)
}

func formatTime(value time.Time) string {
	if value.IsZero() {
		return "—"
	}
	return value.UTC().Format("2006-01-02 15:04:05 MST")
}
