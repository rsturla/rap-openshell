package agent

import (
	"encoding/json"
	"fmt"
	"os"
	"sync"
)

// Journal appends and syncs JSON Lines audit events. Use one open Journal per
// file. It does not replay or repair interrupted writes.
type Journal struct {
	mu   sync.Mutex
	file *os.File
}

// OpenJournal opens an append-only audit file with owner-only permissions.
func OpenJournal(path string) (*Journal, error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return nil, err
	}
	if err := file.Chmod(0600); err != nil {
		_ = file.Close()
		return nil, err
	}
	return &Journal{file: file}, nil
}

// Observe appends an event and syncs it before returning.
func (journal *Journal) Observe(event Event) error {
	journal.mu.Lock()
	defer journal.mu.Unlock()

	if err := json.NewEncoder(journal.file).Encode(event); err != nil {
		return fmt.Errorf("append %s to agent journal: %w", event.Kind, err)
	}
	if err := journal.file.Sync(); err != nil {
		return fmt.Errorf("sync %s to agent journal: %w", event.Kind, err)
	}
	return nil
}

// Close releases the audit file. Call it after all tool calls finish.
func (journal *Journal) Close() error {
	journal.mu.Lock()
	defer journal.mu.Unlock()
	return journal.file.Close()
}
