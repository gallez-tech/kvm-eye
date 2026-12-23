package machines

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"syscall"
)

type Inventory map[string]Profile

type file struct {
	Version  int    `json:"version"`
	Machines []Info `json:"machines"`
}

func (inv Inventory) metadata() file {
	f := file{Version: 1, Machines: make([]Info, 0, len(inv))}
	for _, id := range slices.Sorted(maps.Keys(inv)) {
		if inv[id].Settings != (Settings{}) {
			f.Version = max(f.Version, 2)
		}
		if inv[id].Settings.Archive || inv[id].Connections.SSHHost != "" {
			f.Version = 3
		}
		f.Machines = append(f.Machines, inv[id].Info)
	}
	return f
}

func read(path string, value any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err = d.Decode(value); err != nil || d.Decode(new(any)) != io.EOF {
		return errors.New("invalid machine configuration JSON")
	}
	return nil
}

// Store is the path to the inventory. Credential files are immutable, so the
// inventory rename is the only commit point for both halves of an edit.
type Store string

func (s Store) private(revision string) string {
	return filepath.Join(string(s)+".d", revision+".json")
}

func (s Store) Load() (Inventory, error)      { return s.load(false) }
func (s Store) Dashboard() (Inventory, error) { return s.load(true) }
func (s Store) load(recoverProfiles bool) (Inventory, error) {
	var f file
	inv := Inventory{}
	err := read(string(s), &f)
	if errors.Is(err, os.ErrNotExist) {
		return inv, nil
	}
	if err != nil {
		return nil, err
	}
	if (f.Version < 1 || f.Version > 3) || f.Machines == nil {
		return nil, errors.New("expected a version 1–3 machine inventory")
	}
	seen := map[string]bool{}
	for _, i := range f.Machines {
		if i.ArchiveRef != "" {
			if !revisionPattern.MatchString(i.ArchiveRef) || seen["archive:"+i.ArchiveRef] {
				return nil, errors.New("invalid or duplicate archive reference")
			}
			seen["archive:"+i.ArchiveRef] = true
		}
		if !idPattern.MatchString(i.ID) || !revisionPattern.MatchString(i.Revision) || seen[i.Revision] || inv[i.ID].ID != "" {
			return nil, errors.New("invalid or duplicate machine revision or ID")
		}
		seen[i.Revision] = true
		p := Profile{Info: i}
		path := s.private(i.Revision)
		st, err := os.Lstat(path)
		if err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0077 != 0 {
			err = errors.New("missing or unsafe connection file (mode 0600 required)")
		} else if err = read(path, &p.Connections); err == nil {
			err = p.Validate()
		}
		if err != nil {
			if !recoverProfiles {
				return nil, fmt.Errorf("machine %q: %w", i.ID, err)
			}
			p.Connections = Connections{ArchiveID: i.ArchiveRef}
			p.Broken = true
		}
		inv[i.ID] = p
	}
	return inv, nil
}

var ErrConflict = errors.New("machine configuration changed, refresh before saving")

// Save commits one creation, replacement or deletion. The caller supplies
// the last inventory it read so two processes cannot overwrite newer edits.
func (s Store) Save(current Inventory, id string, replacement *Profile) (Inventory, error) {
	if s == "" {
		return nil, errors.New("set a machine configuration path")
	}
	dir := string(s) + ".d"
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	lock, err := os.Open(dir)
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return nil, err
	}
	latest, err := s.Dashboard()
	if err != nil {
		return nil, err
	}
	if !maps.Equal(latest, current) {
		return nil, ErrConflict
	}

	// Keep the previous non-secret configuration only. A backup must
	// never preserve a removed token or become a source of credentials.
	if len(latest) > 0 {
		if err := writeFile(string(s)+".bak", latest.metadata()); err != nil {
			return nil, err
		}
	}
	next := latest
	old := current[id]
	if replacement == nil {
		delete(next, id)
	} else {
		if err := replacement.Validate(); err != nil {
			return nil, err
		}
		if replacement.ID != id || replacement.Revision == old.Revision {
			return nil, ErrConflict
		}
		path := s.private(replacement.Revision)
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			return nil, ErrConflict
		}
		if err := writeFile(path, replacement.Connections); err != nil {
			return nil, err
		}
		next[id] = *replacement
	}
	if err := writeFile(string(s), next.metadata()); err != nil {
		if replacement != nil {
			_ = os.Remove(s.private(replacement.Revision))
		}
		return nil, err
	}
	if old.Revision != "" {
		_ = os.Remove(s.private(old.Revision))
	}
	return next, nil
}

func writeFile(path string, v any) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".kvm-eye-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	enc := json.NewEncoder(f)
	enc.SetIndent("", "  ")
	err = enc.Encode(v)
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return err
	}
	if dir, err := os.Open(filepath.Dir(path)); err == nil {
		_ = dir.Sync()
		_ = dir.Close()
	}
	return nil
}
