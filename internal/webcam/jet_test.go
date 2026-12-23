package webcam

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestJetRejected(t *testing.T) {
	c := New(Config{FFmpeg: "sh"}, slog.Default())
	for _, tc := range []struct {
		code int
		want string
	}{{4003, "expired"}, {4421, "host name"}, {0, "rejected session"}} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Cookie") != "" {
				t.Error("unexpected cookie")
			}
			up := websocket.Upgrader{}
			ws, err := up.Upgrade(w, r, nil)
			if err != nil {
				t.Error(err)
				return
			}
			defer ws.Close()
			if _, _, err = ws.ReadMessage(); err != nil {
				t.Error(err)
				return
			}
			if tc.code == 0 {
				_ = ws.WriteJSON(map[string]string{"error": "private"})
				return
			}
			_ = ws.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(tc.code, "private"), time.Now().Add(time.Second))
		}))
		err := c.ReceiveJet(t.Context(), srv.URL, "")
		srv.Close()
		if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "private") {
			t.Fatal(err)
		}
	}
	if err := c.ReceiveJet(t.Context(), "http://127.0.0.1:1", "jk_private"); err == nil || !strings.Contains(err.Error(), "expected local") {
		t.Fatal(err)
	}
}
