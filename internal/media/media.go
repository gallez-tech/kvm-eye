// Package media manages the virtual media of a JetKVM: uploads with
// progress, mounting with the USB mass storage function turned on when
// needed, and restoring the USB functions at unmount.
package media

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"sync"
	"time"

	"github.com/gallez-tech/kvm-eye/internal/jetkvm"
)

// Manager is safe for concurrent use.
type Manager struct {
	KVM *jetkvm.Client

	mountMu        sync.Mutex
	pendingRestore bool // image removed, retry only USB restoration
	mu             sync.Mutex
	restore        func(context.Context) error // set while kvm-eye changed the USB functions
	upload         *Upload
	restored       string
}

// Upload is the state of the current or last upload.
type Upload struct {
	Name    string    `json:"name"`
	Done    int64     `json:"done"`
	Total   int64     `json:"total"`
	Error   string    `json:"error,omitempty"`
	Running bool      `json:"running"`
	Started time.Time `json:"started"`
	Ended   time.Time `json:"ended,omitzero"`
}

// Status is what the web UI and the MCP tools show.
type Status struct {
	Files        []jetkvm.StorageFile `json:"files"`
	Space        json.RawMessage      `json:"space,omitempty"`
	Mounted      json.RawMessage      `json:"mounted"`
	USB          jetkvm.USBDevices    `json:"usb,omitempty"`
	USBChanged   bool                 `json:"usbChangedByKvmEye"`
	Upload       *Upload              `json:"upload,omitempty"`
	LastRestored string               `json:"lastRestored,omitempty"`
}

// Status reads the storage, the mounted image and the USB functions.
func (m *Manager) Status(ctx context.Context) (*Status, error) {
	files, err := m.KVM.ListImages(ctx)
	if err != nil {
		return nil, err
	}
	st := &Status{Files: files}
	st.Space, _ = m.KVM.Call(ctx, "getStorageSpace", nil)
	st.Mounted, _ = m.KVM.Call(ctx, "getVirtualMediaState", nil)
	st.USB, _ = m.KVM.GetUSBDevices(ctx)
	m.mu.Lock()
	st.USBChanged = m.restore != nil
	if m.upload != nil {
		u := *m.upload
		st.Upload = &u
	}
	st.LastRestored = m.restored
	m.mu.Unlock()
	return st, nil
}

var ErrBusy = errors.New("an upload is already running")

func (m *Manager) reserve(name string) (*Upload, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.upload != nil && m.upload.Running {
		return nil, fmt.Errorf("%w (%s)", ErrBusy, m.upload.Name)
	}
	m.upload = &Upload{Name: name, Running: true, Started: time.Now()}
	return m.upload, nil
}

func (m *Manager) finish(u *Upload, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	u.Running, u.Ended = false, time.Now()
	if err != nil {
		u.Error = err.Error()
	} else {
		u.Done = u.Total
	}
}

func (m *Manager) send(ctx context.Context, u *Upload, f *os.File, size int64) error {
	defer f.Close()
	m.mu.Lock()
	u.Total = size
	m.mu.Unlock()
	err := m.KVM.Upload(ctx, u.Name, f, size, func(done, total int64) {
		m.mu.Lock()
		u.Done, u.Total = done, total
		m.mu.Unlock()
	})
	m.finish(u, err)
	return err
}

// UploadFile blocks until the transfer completes.
func (m *Manager) UploadFile(ctx context.Context, path, name string) error {
	u, f, size, err := m.prepare(path, name, nil)
	if err != nil {
		return err
	}
	return m.send(ctx, u, f, size)
}

// StartUpload reserves the transfer before staging a request body. With a
// nil body it opens a local file instead. Only the transfer runs asynchronously.
func (m *Manager) StartUpload(ctx context.Context, path, name string, body io.Reader) (int64, error) {
	u, f, size, err := m.prepare(path, name, body)
	if err != nil {
		return 0, err
	}
	go func() {
		if err := m.send(ctx, u, f, size); err != nil {
			slog.Warn("upload failed", "name", name, "err", err)
		}
	}()
	return size, nil
}

func (m *Manager) prepare(path, name string, body io.Reader) (*Upload, *os.File, int64, error) {
	u, err := m.reserve(name)
	if err != nil {
		return nil, nil, 0, err
	}
	f, size, err := openImage(path, body)
	if err != nil {
		if f != nil {
			f.Close()
		}
		m.finish(u, err)
		return nil, nil, 0, err
	}
	return u, f, size, nil
}

// The caller closes any returned file, including on error.
func openImage(path string, body io.Reader) (*os.File, int64, error) {
	if body != nil {
		f, err := os.CreateTemp("", "kvm-eye-upload-*")
		if err != nil {
			return nil, 0, err
		}
		// Linux keeps the descriptor valid and reclaims it even on process exit.
		if err = os.Remove(f.Name()); err != nil {
			return f, 0, err
		}
		size, err := io.Copy(f, body)
		return f, size, err
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, err
	}
	info, err := f.Stat()
	if err != nil {
		return f, 0, err
	}
	if !info.Mode().IsRegular() {
		return f, 0, errors.New("expected a regular file")
	}
	return f, info.Size(), nil
}

// Mount serializes USB configuration and image changes across all clients.
func (m *Manager) Mount(ctx context.Context, filename, url, mode string) error {
	if (filename == "") == (url == "") {
		return errors.New("give a stored file name or a URL")
	}
	m.mountMu.Lock()
	defer m.mountMu.Unlock()
	if m.pendingRestore {
		if err := m.restoreUSB(ctx); err != nil {
			return err
		}
	}
	restore, err := m.KVM.EnsureMassStorage(ctx)
	if restore != nil && m.restore == nil {
		m.mu.Lock()
		m.restore = restore
		m.mu.Unlock()
	}
	if err != nil {
		err = fmt.Errorf("USB mass storage: %w", err)
	} else if filename != "" {
		err = m.KVM.MountStorage(ctx, filename, mode)
	} else {
		err = m.KVM.MountURL(ctx, url, mode)
	}
	if err != nil && restore != nil {
		return errors.Join(err, m.restoreUSB(ctx))
	}
	return err
}

// Unmount retries a failed restoration without ejecting the image twice.
func (m *Manager) Unmount(ctx context.Context) error {
	m.mountMu.Lock()
	defer m.mountMu.Unlock()
	if !m.pendingRestore {
		if err := m.KVM.Unmount(ctx); err != nil {
			return err
		}
	}
	return m.restoreUSB(ctx)
}

// Caller holds mountMu. Keep the saved settings until restoration succeeds.
func (m *Manager) restoreUSB(ctx context.Context) error {
	if m.restore == nil {
		return nil
	}
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if err := m.restore(cleanup); err != nil {
		m.pendingRestore = true
		return fmt.Errorf("restoring USB functions failed: %w", err)
	}
	m.pendingRestore = false
	m.mu.Lock()
	m.restore = nil
	m.restored = time.Now().Format(time.RFC3339)
	m.mu.Unlock()
	return nil
}
