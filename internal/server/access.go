package server

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/gallez-tech/kvm-eye/internal/activity"
	"github.com/gallez-tech/kvm-eye/internal/console"
	"github.com/modelcontextprotocol/go-sdk/auth"
)

type account struct{ Name, Role, Token string }

func accounts(raw string) ([]account, error) {
	if !strings.HasPrefix(raw, "{") {
		if strings.ContainsAny(raw, " \t\n\r") || strings.HasPrefix(raw, "[") || strings.HasPrefix(raw, "\"") || strings.HasPrefix(raw, "\ufeff") || strings.HasPrefix(raw, "#") {
			return nil, errors.New("expected a single token without whitespace or a JSON accounts object")
		}
		return []account{{"local", "admin", raw}}, nil
	}
	var cfg struct{ Accounts []account }
	bad := errors.New("invalid access list: use unique names and tokens (at least 24 characters), valid roles and an admin")
	if json.Unmarshal([]byte(raw), &cfg) != nil {
		return nil, bad
	}
	names, tokens := map[string]bool{}, map[string]bool{}
	admin := false
	for _, a := range cfg.Accounts {
		if a.Name == "" || names[a.Name] || tokens[a.Token] || len(a.Token) < 24 || strings.ContainsAny(a.Token, " \t\r\n;,") {
			return nil, bad
		}
		switch a.Role {
		case "admin":
			admin = true
		case "viewer", "operator":
		default:
			return nil, bad
		}
		names[a.Name] = true
		tokens[a.Token] = true
	}
	if !admin {
		return nil, bad
	}
	return cfg.Accounts, nil
}
func ValidateAccess(raw string) error { _, err := accounts(raw); return err }
func identity(r *http.Request) (string, string) {
	if ti := auth.TokenInfoFromContext(r.Context()); ti != nil {
		return ti.UserID, ti.Scopes[0]
	}
	return "local", "admin"
}

func (s *Server) auth(next http.Handler) http.Handler {
	if s.AuthToken == "" {
		return next
	}
	users, err := accounts(s.AuthToken)
	if err != nil {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "invalid access configuration", 503) })
	}
	checked := auth.RequireBearerToken(func(ctx context.Context, token string, _ *http.Request) (*auth.TokenInfo, error) {
		for _, u := range users {
			if subtle.ConstantTimeCompare([]byte(token), []byte(u.Token)) == 1 {
				return &auth.TokenInfo{UserID: u.Name, Scopes: []string{u.Role}}, nil
			}
		}
		return nil, auth.ErrInvalidToken
	}, &auth.RequireBearerTokenOptions{AllowMissingExpiration: true})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("token") != "" && r.Method == "GET" && strings.HasSuffix(r.URL.Path, "/") && !strings.HasPrefix(r.URL.Path, "//") {
			http.SetCookie(w, &http.Cookie{Name: "kvm_eye", Value: strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "), Path: "/", HttpOnly: true, Secure: r.TLS != nil, SameSite: http.SameSiteStrictMode})
			http.Redirect(w, r, r.URL.EscapedPath(), http.StatusSeeOther)
			return
		}
		next.ServeHTTP(w, r)
	}))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Cache-Control", "no-store")
		if r.Header.Get("Authorization") == "" {
			tok := r.URL.Query().Get("token")
			if tok == "" {
				if c, err := r.Cookie("kvm_eye"); err == nil {
					tok = c.Value
				}
			}
			if tok != "" {
				r.Header.Set("Authorization", "Bearer "+tok)
			}
		}
		if r.Header.Get("Authorization") == "" {
			w.Header().Set("WWW-Authenticate", `Bearer realm="kvm-eye"`)
			http.Error(w, "Open the page once with ?token=… or send Authorization: Bearer …", 401)
			return
		}
		checked.ServeHTTP(w, r)
	})
}

func allowed(role, method, path string) bool {
	if role == "admin" || method == "GET" || method == "HEAD" || path == "/mcp" {
		return true
	}
	if method == "POST" && (path == "/api/display/read" || path == "/api/display/find" || strings.HasPrefix(path, "/api/display/wait/")) {
		return true
	}
	return role == "operator" && (path == "/api/control" || path == "/api/boot" || strings.HasPrefix(path, "/api/input/") || path == "/api/rpc")
}
func (s *Server) access(mux *http.ServeMux) http.Handler {
	mux.HandleFunc("GET /api/access", func(w http.ResponseWriter, r *http.Request) {
		name, role := identity(r)
		pending := s.Control.Pending()
		if role != "admin" && pending.User != name {
			pending = console.Approval{}
		}
		writeJSON(w, map[string]any{"name": name, "role": role, "stopped": s.Control.Status(console.Owner{}).Stopped, "pending": pending})
	})
	mux.HandleFunc("POST /api/safety", func(w http.ResponseWriter, r *http.Request) {
		var a struct{ Action, ID string }
		if !readOptions(w, r, &a) {
			return
		}
		switch a.Action {
		case "stop", "resume":
			s.Control.Stop(a.Action == "stop")
			if a.Action == "stop" {
				if cancel := s.jetCancel.Load(); cancel != nil {
					(*cancel)(console.ErrStopped)
				}
			}
		case "approve", "deny":
			if !s.Control.Decide(a.ID, a.Action == "approve") {
				httpErr(w, errors.New("request expired"), 409)
				return
			}
		default:
			httpErr(w, errors.New("unknown safety action"), 400)
			return
		}
		name, _ := identity(r)
		s.Activity.Add(activity.Event{Source: "web", Client: name, Tool: "safety_" + a.Action, Time: time.Now()}, nil)
		w.WriteHeader(204)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, role := identity(r)
		if !allowed(role, r.Method, r.URL.Path) {
			httpErr(w, errors.New("access denied for "+role), 403)
			return
		}
		mux.ServeHTTP(w, r)
	})
}
