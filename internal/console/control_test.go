package console

import (
	"errors"
	"strings"
	"testing"
	"time"
)

type session struct{ id int }

func (*session) Wait() error { return nil }

func TestReservations(t *testing.T) {
	var c Control
	a, b := Owner{Session: &session{1}}, Owner{Session: &session{1}}
	if _, err := c.Acquire(a, 301, false); err == nil {
		t.Fatal("invalid duration")
	}
	g, err := c.Acquire(a, 0, false)
	if err != nil || !g.Yours || !g.Held || g.By != "mcp" || g.Token != "" || c.Status(b).Yours {
		t.Fatal(g, err)
	}
	if _, err := c.Acquire(b, 5, false); !errors.Is(err, ErrReserved) || !errors.Is(c.Release(b), ErrReserved) {
		t.Fatal("shared control", err)
	}
	if _, _, err := c.Begin(t.Context(), Owner{}); !errors.Is(err, ErrReserved) {
		t.Fatal("input allowed")
	}
	ctx, done, err := c.Begin(t.Context(), a)
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	if _, err = c.Acquire(a, 30, false); err != nil || ctx.Err() != nil {
		t.Fatal("renewal canceled action")
	}
	g, err = c.Acquire(Owner{Web: "injected"}, 10, true)
	if err != nil || g.Token == "" || g.Token == "injected" || ctx.Err() == nil || !g.Busy {
		t.Fatal("takeover", g, err)
	}
	o := Owner{Web: g.Token}
	if _, _, err := c.Begin(t.Context(), o); !errors.Is(err, ErrBusy) {
		t.Fatal("interleaved with canceled action")
	}
	done()
	if !c.Status(o).Yours || c.Release(o) != nil || c.Status(a).Held {
		t.Fatal("release")
	}
	_, done, err = c.Begin(t.Context(), a)
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	if _, err := c.Acquire(b, 10, false); !errors.Is(err, ErrBusy) {
		t.Fatal("interleaved")
	}
}

func TestExpiration(t *testing.T) {
	var c Control
	g, _ := c.Acquire(Owner{}, 1, false)
	ctx, done, err := c.Begin(t.Context(), Owner{Web: g.Token})
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	select {
	case <-ctx.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("expiry failed to cancel active call")
	}
	done()
	if c.Status(Owner{}).Held {
		t.Fatal("expired lease")
	}
}

func TestApprovalBoundToAction(t *testing.T) {
	var c Control
	if c.Power("bot", "reset") == nil || !c.Decide(c.Pending().ID, true) {
		t.Fatal("expected approval")
	}
	if c.Power("other", "reset") == nil || c.Power("bot", "power-long") == nil {
		t.Fatal("approval leaked")
	}
	if c.Power("bot", "reset") != nil || c.Power("bot", "reset") == nil {
		t.Fatal("approval must be single-use")
	}
	c.Stop(true)
	if c.Pending().ID != "" || c.Power("bot", "reset") == nil {
		t.Fatal("stop did not clear pending power")
	}
}

func TestApprovalReplacement(t *testing.T) {
	var c Control
	_ = c.Power("a", "reset")
	id := c.Pending().ID
	if err := c.Power("b", "reset"); err == nil || !strings.Contains(err.Error(), "another") {
		t.Fatal(err)
	}
	_ = c.Power("a", "power-long")
	if c.Decide(id, true) {
		t.Fatal("obsolete approval accepted")
	}
	c.approval.Until = time.Now().Add(time.Second)
	if !c.Decide(c.Pending().ID, true) || time.Until(c.Pending().Until) < 55*time.Second {
		t.Fatal("short window")
	}
}
