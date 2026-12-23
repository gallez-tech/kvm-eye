package server

import (
	"context"
	"net/http"
	"sync"

	"github.com/gallez-tech/kvm-eye/internal/mcpserver"
)

// Runtime owns the goroutines and the MCP session table for exactly one
// console generation. Replacing a profile retires only that generation.
type Runtime struct {
	server  *Server
	ctx     context.Context
	stop    func()
	handler http.Handler
	thumb   thumbnail
}

func (s *Server) Start(parent context.Context) *Runtime {
	ctx, cancel := context.WithCancel(parent)
	s.UploadContext = ctx
	wait := s.StartFeeds(ctx, nil)
	var workers sync.WaitGroup
	workers.Go(func() { s.Eye.Run(ctx) })
	s.Boot = s.NewMonitor()
	workers.Go(func() { s.Boot.Run(ctx) })
	var id string
	if s.Machine != nil {
		id = s.Machine.ID
	}
	s.MCP = mcpserver.NewForMachine(ctx, s.Console, s.Media, s.Activity, s.Log, id)
	h := s.routes()
	return &Runtime{server: s, ctx: ctx, handler: h, stop: sync.OnceFunc(func() {
		cancel()
		s.Control.Reset()
		for ss := range s.MCP.Sessions() {
			_ = ss.Close()
		}
		wait()
		workers.Wait()
	})}
}

func (rt *Runtime) Close() { rt.stop() }

func (rt *Runtime) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithCancel(r.Context())
	detach := context.AfterFunc(rt.ctx, cancel)
	defer func() { detach(); cancel() }()
	if rt.ctx.Err() != nil {
		http.Error(w, "machine retired", http.StatusGone)
		return
	}
	if r.URL.Path == "/thumbnail.jpg" && r.Method == "GET" {
		rt.thumbnail(w, r.WithContext(ctx))
		return
	}
	rt.handler.ServeHTTP(w, r.WithContext(ctx))
}

func (rt *Runtime) Handler() http.Handler { return rt.server.protect(rt) }
