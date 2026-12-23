// Package console shares display, input and coordination across HTTP and MCP.
package console

import (
	"context"
	"crypto/rand"
	"errors"
	"sync"
	"time"

	"github.com/gallez-tech/kvm-eye/internal/boot"
	"github.com/gallez-tech/kvm-eye/internal/eye"
	"github.com/gallez-tech/kvm-eye/internal/kvm"
	"github.com/gallez-tech/kvm-eye/internal/ocr"
)

type Console struct {
	Boot                  *boot.Monitor
	Eye                   *eye.Eye
	Controls              kvm.Controls
	Control               Control
	OCR                   *ocr.Engine
	VideoKind, CameraKind string
	FFmpeg                string
}

// Owner is derived from the transport, never a caller-provided display name.
// A session pointer also distinguishes stdio connections without a session ID.
type Owner struct {
	Web     string
	Session interface{ Wait() error }
}

type Status struct {
	Stopped   bool      `json:"stopped"`
	Held      bool      `json:"held"`
	By        string    `json:"by,omitempty"`
	Yours     bool      `json:"yours"`
	ExpiresAt time.Time `json:"expires_at,omitzero"`
	Busy      bool      `json:"busy"`
}

type Grant struct {
	Status
	Token string `json:"token,omitempty"`
}

var ErrReserved = errors.New("control is reserved by another client")
var ErrStopped = errors.New("input stopped by administrator")
var ErrBusy = errors.New("another operation is in progress")

// Control is a process-local, optional reservation. Even without a reservation,
// a verified action owns the input path until it completes or is canceled.
type Control struct {
	stopped  bool
	approval Approval
	mu       sync.Mutex
	owner    Owner
	expires  time.Time
	timer    *time.Timer
	active   context.CancelFunc
}

func (c *Control) clear() {
	if c.timer != nil {
		c.timer.Stop()
		c.timer = nil
	}
	if c.active != nil {
		c.active()
	}
	c.owner, c.expires = Owner{}, time.Time{}
}

// Reset stops pending work and reservation timers when a machine goes away.
func (c *Control) Reset() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.clear()
}

func (c *Control) expire() {
	if !c.expires.IsZero() && !time.Now().Before(c.expires) {
		c.clear()
	}
}

func (c *Control) status(o Owner) Status {
	s := Status{Stopped: c.stopped, Held: c.owner != (Owner{}), ExpiresAt: c.expires, Busy: c.active != nil}
	if s.Held {
		s.Yours = o == c.owner
		s.By = "web"
		if c.owner.Session != nil {
			s.By = "mcp"
		}
	}
	return s
}

func (c *Control) Status(o Owner) Status {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.expire()
	return c.status(o)
}

func (c *Control) Acquire(o Owner, seconds int, takeover bool) (Grant, error) {
	if seconds < 0 || seconds > 300 {
		return Grant{}, errors.New("ttl must be 0 (default) or between 1 and 300 seconds")
	}
	if seconds == 0 {
		seconds = 60
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.expire()
	if c.stopped {
		return Grant{}, ErrStopped
	}
	s := c.status(o)
	if !s.Yours {
		if takeover {
			c.clear()
		} else if s.Held {
			return Grant{}, ErrReserved
		} else if s.Busy {
			return Grant{}, ErrBusy
		}
		if o.Session == nil {
			o.Web = rand.Text()
		}
	}
	c.owner = o
	ttl := time.Duration(seconds) * time.Second
	c.expires = time.Now().Add(ttl)
	if c.timer != nil {
		c.timer.Stop()
	}
	c.timer = time.AfterFunc(ttl, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		c.expire()
	})
	return Grant{Status: c.status(o), Token: o.Web}, nil
}

func (c *Control) Release(o Owner) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.expire()
	if c.owner == (Owner{}) {
		return nil
	}
	if c.owner != o {
		return ErrReserved
	}
	c.clear()
	return nil
}

// Begin never holds the mutex while the device is performing an operation.
// The next caller must wait for the canceled operation to unwind on takeover.
func (c *Control) Begin(ctx context.Context, o Owner) (context.Context, func(), error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.expire()
	if c.stopped {
		return nil, nil, ErrStopped
	}
	if (c.owner != (Owner{}) || o.Web != "") && c.owner != o {
		return nil, nil, ErrReserved
	}
	if c.active != nil {
		return nil, nil, ErrBusy
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	c.active = cancel
	return ctx, sync.OnceFunc(func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		cancel()
		c.active = nil
	}), nil
}

// A power approval is bound to the exact operator and requested action.
// Approval never queues input. The operator must explicitly resubmit it.
type Approval struct {
	ID       string    `json:"id"`
	User     string    `json:"user"`
	Action   string    `json:"action"`
	Until    time.Time `json:"until"`
	Approved bool      `json:"approved"`
}

func (c *Control) Stop(on bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.stopped = on
	c.approval = Approval{}
	if on {
		c.clear()
	}
}
func (c *Control) Pending() Approval {
	c.mu.Lock()
	defer c.mu.Unlock()
	if time.Now().After(c.approval.Until) {
		return Approval{}
	}
	return c.approval
}
func (c *Control) Decide(id string, approve bool) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if id == "" || c.approval.ID != id || time.Now().After(c.approval.Until) {
		return false
	}
	if approve {
		c.approval.Approved = true
		c.approval.Until = time.Now().Add(time.Minute)
	} else {
		c.approval = Approval{}
	}
	return true
}
func (c *Control) Power(user, action string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	switch action {
	case "power-short", "power-long", "reset":
	default:
		return errors.New("admin required for this power operation")
	}
	if c.stopped {
		return ErrStopped
	}
	a := c.approval
	if time.Now().After(a.Until) || (a.User == user && !a.Approved && a.Action != action) {
		c.approval = Approval{ID: rand.Text(), User: user, Action: action, Until: time.Now().Add(time.Minute)}
	} else if a.User != user || a.Action != action {
		return errors.New("another power request is pending until " + a.Until.Format(time.RFC3339))
	} else if a.Approved {
		c.approval = Approval{}
		return nil
	}
	return errors.New("administrator approval required on the console, resubmit the same action after approval")
}
