package main

import (
	"encoding/json"
	"fmt"
	"os"
)

func appendToolRecord(file *os.File, record toolEvent) error {
	if err := json.NewEncoder(file).Encode(record); err != nil {
		return fmt.Errorf("append %s to agent journal: %w", record.Kind, err)
	}
	if err := file.Sync(); err != nil {
		return fmt.Errorf("sync %s to agent journal: %w", record.Kind, err)
	}
	return nil
}
