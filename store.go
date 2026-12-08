package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/sreenivas-sadhu-prabhakara/heat-number-material-traceability-ledger/internal/trace"
)

// Store keeps the ledger in memory and on disk in one plain JSON file, and the
// mill certificates as files in a folder beside it.
//
// There is no database and no server. Writes go to a temporary file in the
// same directory and are then renamed over the old one, so a crash, a full
// disk or a closed laptop leaves the previous good file intact rather than
// half of a new one. Certificates are stored under their SHA-256, written
// once and never overwritten, so the copy kept for ten years is byte-for-byte
// the copy that came with the steel.
type Store struct {
	mu     sync.RWMutex
	path   string
	certs  string
	ledger *trace.Ledger
}

var shaPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

// OpenStore loads the data file, or starts an empty ledger if there is not
// one yet. Nothing is created on disk until something is saved.
func OpenStore(path string) (*Store, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("data file %s: %w", path, err)
	}
	s := &Store{
		path:   absolute,
		certs:  strings.TrimSuffix(absolute, filepath.Ext(absolute)) + "-certs",
		ledger: trace.New(),
	}
	raw, err := os.ReadFile(absolute)
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, fmt.Errorf("could not read the data file %s: %w", absolute, err)
	}
	if len(raw) == 0 {
		return s, nil
	}
	loaded := &trace.Ledger{}
	if err := json.Unmarshal(raw, loaded); err != nil {
		return nil, fmt.Errorf("the data file %s is not valid JSON: %w", absolute, err)
	}
	loaded.Normalise()
	if err := loaded.Check(); err != nil {
		return nil, fmt.Errorf("the data file %s does not balance (%w); fix it by hand or restore a backup", absolute, err)
	}
	s.ledger = loaded
	return s, nil
}

// Path is where the data file lives.
func (s *Store) Path() string { return s.path }

// CertDir is where mill certificates are kept.
func (s *Store) CertDir() string { return s.certs }

// Read runs fn against the ledger under a read lock.
func (s *Store) Read(fn func(l *trace.Ledger)) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	fn(s.ledger)
}

// Write runs fn under a write lock and saves the file if fn succeeds. The
// ledger applies every edit to a copy first, so a refused edit leaves memory
// untouched too.
func (s *Store) Write(fn func(l *trace.Ledger) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := fn(s.ledger); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(s.ledger, "", "  ")
	if err != nil {
		return fmt.Errorf("could not encode the ledger: %w", err)
	}
	return writeAtomic(s.path, append(raw, '\n'))
}

// PutCert stores a certificate file under its SHA-256 and returns the hash.
// Storing the same file twice is a no-op.
func (s *Store) PutCert(data []byte) (string, error) {
	sum := sha256.Sum256(data)
	sha := hex.EncodeToString(sum[:])
	target := filepath.Join(s.certs, sha)
	if _, err := os.Stat(target); err == nil {
		return sha, nil
	}
	return sha, writeAtomic(target, data)
}

// CertPath is the file holding the certificate with this hash, or an error if
// the hash is malformed (so nothing outside the folder can be named).
func (s *Store) CertPath(sha string) (string, error) {
	if !shaPattern.MatchString(sha) {
		return "", fmt.Errorf("%q is not a certificate fingerprint", sha)
	}
	return filepath.Join(s.certs, sha), nil
}

// writeAtomic writes a temporary file in the target's directory, flushes it,
// and renames it into place. Files are readable by their owner only: the
// ledger names customers and part numbers.
func writeAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("could not create %s: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, filepath.Base(path)+".tmp-*")
	if err != nil {
		return fmt.Errorf("could not write beside %s: %w", path, err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName) // harmless once the rename has happened
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return fmt.Errorf("could not set permissions on %s: %w", tmpName, err)
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("could not write %s: %w", tmpName, err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return fmt.Errorf("could not flush %s: %w", tmpName, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("could not close %s: %w", tmpName, err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("could not replace %s: %w", path, err)
	}
	return nil
}
