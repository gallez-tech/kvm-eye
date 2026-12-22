// Package media manages the virtual media of a JetKVM: uploads with
// progress, mounting with the USB mass storage function turned on when
// needed, and restoring the USB functions at unmount.
package media

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sync"
	"time"

	"github.com/gallez-tech/kvm-eye/internal/jetkvm"
)

// Manager is safe for concurrent use.
type Manager struct {
	KVM *jetkvm.Client

	mu       sync.Mutex
	restore  func(context.Context) error // set while kvm-eye changed the USB functions
	upload   *Upload
	restored string
}

// Upload is the state of the current or last upload.
type Upload struct {
	Name    string    `json:"name"`
	Done    int64     `json:"done"`
	Total   int64     `json:"total"`
	Error   string    `json:"error,omitempty"`
	Running bool      `json:"running"`
	Started time.Time `json:"started"`
	Ended   time.Time `json:"ended,omitempty"`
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

// UploadFile sends a local file to the JetKVM storage (blocking).
func (m *Manager) UploadFile(ctx context.Context, path, name string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	return m.UploadReader(ctx, f, fi.Size(), name)
}

// UploadReader sends size bytes of r to the JetKVM storage under name (blocking).
func (m *Manager) UploadReader(ctx context.Context, r io.ReaderAt, size int64, name string) error {
	m.mu.Lock()
	if m.upload != nil && m.upload.Running {
		m.mu.Unlock()
		return fmt.Errorf("an upload is already running (%s)", m.upload.Name)
	}
	u := &Upload{Name: name, Total: size, Running: true, Started: time.Now()}
	m.upload = u
	m.mu.Unlock()
	err := m.KVM.Upload(ctx, name, r, size, func(done, total int64) {
		m.mu.Lock()
		u.Done, u.Total = done, total
		m.mu.Unlock()
	})
	m.mu.Lock()
	u.Running, u.Ended = false, time.Now()
	if err != nil {
		u.Error = err.Error()
	} else {
		u.Done = size
	}
	m.mu.Unlock()
	return err
}

// Mount mounts a stored image (filename) or an image URL. mode: CDROM or Disk.
func (m *Manager) Mount(ctx context.Context, filename, url, mode string) error {
	if (filename == "") == (url == "") {
		return fmt.Errorf("give a stored file name or a URL")
	}
	restore, err := m.KVM.EnsureMassStorage(ctx)
	if err != nil {
		return fmt.Errorf("USB mass storage: %w", err)
	}
	if filename != "" {
		err = m.KVM.MountStorage(ctx, filename, mode)
	} else {
		err = m.KVM.MountURL(ctx, url, mode)
	}
	if err != nil {
		_ = restore(ctx)
		return err
	}
	m.mu.Lock()
	if m.restore == nil {
		m.restore = restore
	}
	m.mu.Unlock()
	return nil
}

// Unmount removes the virtual media and restores the USB functions that
// Mount changed.
func (m *Manager) Unmount(ctx context.Context) error {
	if err := m.KVM.Unmount(ctx); err != nil {
		return err
	}
	m.mu.Lock()
	restore := m.restore
	m.restore = nil
	m.mu.Unlock()
	if restore != nil {
		if err := restore(ctx); err != nil {
			return fmt.Errorf("unmounted, but restoring the USB functions failed: %w", err)
		}
		m.mu.Lock()
		m.restored = time.Now().Format(time.RFC3339)
		m.mu.Unlock()
	}
	return nil
}
