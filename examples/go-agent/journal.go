package main

import (
	"encoding/json"
	"fmt"
	"os"
	"time"
)

type toolJournalRecord struct {
	Kind             string    `json:"kind"`
	Timestamp        time.Time `json:"timestamp"`
	Tool             string    `json:"tool"`
	ToolInvocationID string    `json:"tool_invocation_id"`
	ThreadID         string    `json:"thread_id"`
	RAPInvocationID  string    `json:"rap_invocation_id,omitempty"`
	Operation        string    `json:"operation,omitempty"`
	Outcome          string    `json:"outcome,omitempty"`
}

func appendToolRecord(file *os.File, record toolJournalRecord) error {
	record.Timestamp = time.Now().UTC()
	if err := json.NewEncoder(file).Encode(record); err != nil {
		return fmt.Errorf("append %s to agent journal: %w", record.Kind, err)
	}
	if err := file.Sync(); err != nil {
		return fmt.Errorf("sync %s to agent journal: %w", record.Kind, err)
	}
	return nil
}
