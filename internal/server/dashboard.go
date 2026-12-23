package server

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gallez-tech/kvm-eye/internal/boot"
	"github.com/gallez-tech/kvm-eye/internal/console"
	"github.com/gallez-tech/kvm-eye/internal/machines"
	"github.com/gallez-tech/kvm-eye/internal/vision"
)

// BuildMachine validates and assembles an idle server. Only a read-only
// connection test may borrow the current machine's receivers.
type BuildMachine func(machines.Profile, *console.Console) (*Server, error)

type Dashboard struct {
	ctx      context.Context
	store    machines.Store
	build    BuildMachine
	web      *Server
	edit     sync.Mutex
	mu       sync.RWMutex
	profiles machines.Inventory
	active   map[string]*Runtime
}

func NewDashboard(ctx context.Context, store machines.Store, build BuildMachine, auth, version string, log *slog.Logger) (*Dashboard, error) {
	profiles, err := store.Dashboard()
	if err != nil {
		return nil, err
	}
	d := &Dashboard{ctx: ctx, store: store, build: build, web: &Server{AuthToken: auth, Version: version, Log: log}, profiles: profiles, active: make(map[string]*Runtime)}
	for id, p := range profiles {
		if p.Broken {
			continue
		}
		s, err := build(p, nil)
		if err != nil {
			// Keep the editor available if an optional dependency went away.
			log.Warn("machine setup needs attention", "machine", id, "err", err)
			continue
		}
		d.active[id] = s.Start(ctx)
	}
	return d, nil
}

func (d *Dashboard) Close() {
	d.edit.Lock()
	defer d.edit.Unlock()
	d.mu.Lock()
	active := d.active
	d.active = nil
	d.mu.Unlock()
	for _, rt := range active {
		rt.Close()
	}
}

func (d *Dashboard) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /base.css", asset("base.css"))
	mux.HandleFunc("GET /{$}", asset("dashboard.html"))
	mux.HandleFunc("GET /dashboard.js", asset("dashboard.js"))
	mux.HandleFunc("GET /api/machines", d.list)
	mux.HandleFunc("POST /api/machines", d.editMachine)
	mux.HandleFunc("POST /api/machines/test", d.test)
	mux.HandleFunc("PUT /api/machines/{id}", d.editMachine)
	mux.HandleFunc("DELETE /api/machines/{id}", d.editMachine)
	mux.HandleFunc("/machines/{id}/", d.route)
	return d.web.protect(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// CrossOriginProtection covers writes. Also reject DNS rebinding and
		// cross-site embedding of the unauthenticated local dashboard.
		if d.web.AuthToken == "" && (!LocalAddress(r.Host) || !LocalAddress(r.RemoteAddr)) {
			http.Error(w, "local access only, configure -auth-file for network access", http.StatusForbidden)
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "frame-ancestors 'none'; base-uri 'none'; object-src 'none'")
		w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
		mux.ServeHTTP(w, r)
	}))
}

func LocalAddress(address string) bool {
	if host, _, err := net.SplitHostPort(address); err == nil {
		address = host
	}
	return strings.EqualFold(address, "localhost") || net.ParseIP(strings.Trim(address, "[]")).IsLoopback()
}

type summary struct {
	Health        *boot.Health `json:"health,omitempty"`
	SSHConfigured bool         `json:"sshConfigured,omitempty"`
	machines.Info
	Repair  bool           `json:"repair,omitempty"`
	Ready   bool           `json:"ready"`
	Control console.Status `json:"control"`
}

func (d *Dashboard) list(w http.ResponseWriter, r *http.Request) {
	_, role := identity(r)
	d.mu.RLock()
	items := make([]summary, 0, len(d.profiles))
	for _, id := range slices.Sorted(maps.Keys(d.profiles)) {
		rt := d.active[id]
		item := summary{SSHConfigured: d.profiles[id].Connections.SSHHost != "", Info: d.profiles[id].Info, Ready: rt != nil, Repair: d.profiles[id].Broken}
		if rt != nil {
			health := rt.server.Boot.Status()
			item.Health = &health
			item.Control = rt.server.Control.Status(console.Owner{})
		}
		items = append(items, item)
	}
	d.mu.RUnlock()
	writeJSON(w, map[string]any{"role": role, "machines": items, "version": d.web.Version, "vision": vision.Available, "authRequired": d.web.AuthToken != ""})
}

func (d *Dashboard) route(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	d.mu.RLock()
	rt, p := d.active[id], d.profiles[id]
	d.mu.RUnlock()
	if p.ID == "" {
		httpErr(w, errors.New("machine not found"), 404)
		return
	}
	if rt == nil {
		httpErr(w, errors.New("check this machine's configuration in the dashboard"), 503)
		return
	}
	prefix := "/machines/" + id
	// A previous tab must never control a replacement machine, even when
	// its reservation expired. MCP has a distinct session table per runtime.
	if r.URL.Path != prefix+"/mcp" {
		rev := r.Header.Get("X-KVM-Revision")
		if rev == "" && r.Method == http.MethodGet {
			rev = r.URL.Query().Get("revision")
		}
		if (rev != "" || r.Method != http.MethodGet && r.Method != http.MethodHead) && rev != p.Revision && rev != rt.server.Machine.Revision {
			httpErr(w, machines.ErrConflict, http.StatusPreconditionFailed)
			return
		}
	}
	http.StripPrefix(prefix, rt).ServeHTTP(w, r)
}

func (d *Dashboard) test(w http.ResponseWriter, r *http.Request) {
	if _, role := identity(r); role != "admin" {
		httpErr(w, errors.New("administrator required"), 403)
		return
	}
	var draft machines.Draft
	if !readOptions(w, r, &draft) {
		return
	}
	d.mu.RLock()
	old, rt := d.profiles[draft.ID], d.active[draft.ID]
	d.mu.RUnlock()
	if draft.Revision != old.Revision {
		httpErr(w, machines.ErrConflict, 409)
		return
	}
	p, err := draft.Build(old)
	if err != nil {
		httpErr(w, err, 400)
		return
	}
	var borrow *console.Console
	if rt != nil {
		borrow = rt.server.Console
	}
	probe, err := d.build(p, borrow)
	if err != nil {
		httpErr(w, err, 400)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	wait := probe.StartFeeds(ctx, borrow)
	defer func() { cancel(); wait() }()
	probe.WaitReady(ctx)
	writeJSON(w, probe.Diagnose(ctx))
}

func (d *Dashboard) editMachine(w http.ResponseWriter, r *http.Request) {
	if _, role := identity(r); role != "admin" {
		httpErr(w, errors.New("administrator required"), 403)
		return
	}
	var draft machines.Draft
	if r.Method != http.MethodDelete && !readOptions(w, r, &draft) {
		return
	}
	id := r.PathValue("id")
	creating := r.Method == http.MethodPost
	if creating {
		id = draft.ID
	}
	d.edit.Lock()
	defer d.edit.Unlock()
	d.mu.RLock()
	current, old, rt := d.profiles, d.profiles[id], d.active[id]
	closed := d.active == nil
	d.mu.RUnlock()
	if closed || d.ctx.Err() != nil {
		httpErr(w, errors.New("dashboard is stopping"), 503)
		return
	}
	if !creating && old.ID == "" {
		httpErr(w, errors.New("machine not found"), 404)
		return
	}
	if creating && old.ID != "" {
		httpErr(w, errors.New("this machine ID is already in use"), 409)
		return
	}
	if !creating && r.Header.Get("If-Match") != `"`+old.Revision+`"` {
		httpErr(w, machines.ErrConflict, 412)
		return
	}
	var replacement *machines.Profile
	var srv *Server
	if r.Method != http.MethodDelete {
		if draft.ID != id {
			httpErr(w, errors.New("a machine ID cannot be changed"), 400)
			return
		}
		p, err := draft.Build(old)
		if err != nil {
			httpErr(w, err, 400)
			return
		}
		srv, err = d.build(p, nil)
		if err != nil {
			httpErr(w, err, 400)
			return
		}
		replacement = &p
	}

	next, err := d.store.Save(current, id, replacement)
	if errors.Is(err, machines.ErrConflict) {
		httpErr(w, err, 409)
		return
	}
	if err != nil {
		d.web.Log.Error("saving machine configuration", "err", err)
		httpErr(w, errors.New("could not save the machine configuration, check the server log"), 500)
		return
	}
	// Never hold the routing lock over disk I/O, device shutdown or setup.
	if rt != nil && replacement != nil && compatible(old, *replacement) {
		d.mu.Lock()
		rt.server.live.Store(&liveSettings{replacement.Info, srv.MaxUploadBytes})
		d.profiles = next
		d.mu.Unlock()
		metadata, _ := json.Marshal(replacement.Info)
		rt.server.Boot.Configuration(string(metadata))
		writeJSON(w, replacement.Info)
		return
	}
	if rt != nil {
		rt.Close()
	}
	// A removed or repointed machine must never serve the old screenshots.
	if oldID := old.Connections.ArchiveID; oldID != "" && (replacement == nil || oldID != replacement.Connections.ArchiveID) {
		path := filepath.Join(string(d.store)+".d", oldID+".sqlite")
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			d.web.Log.Warn("cannot remove retired archive", "machine", id, "err", err)
		}
	}
	var live *Runtime
	if srv != nil {
		if rt != nil && rt.server.Control.Status(console.Owner{}).Stopped {
			srv.Control.Stop(true)
		}
		live = srv.Start(d.ctx)
	}
	d.mu.Lock()
	d.profiles = next
	if live != nil {
		d.active[id] = live
	} else {
		delete(d.active, id)
	}
	d.mu.Unlock()
	if replacement == nil {
		w.WriteHeader(204)
		return
	}
	code := http.StatusOK
	if creating {
		code = http.StatusCreated
	}
	writeJSONStatus(w, code, replacement.Info)
}

// Keep the original console revision valid only while its devices and
// permissions are unchanged. Inventory revisions still guard concurrent edits.
func compatible(old, next machines.Profile) bool {

	old.Revision, old.Name, old.Settings.UploadMiB = next.Revision, next.Name, next.Settings.UploadMiB
	return old == next
}
