package agent

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"sentra/internal/proto"
)

//go:embed events_windows.ps1
var windowsEventsScript string

type eventCursor struct {
	RecordID  int64 `json:"record_id"`
	Timestamp int64 `json:"ts"`
}

type eventState struct {
	Cursors map[string]eventCursor `json:"cursors"`
	Pending []proto.WindowsEvent   `json:"pending,omitempty"`
}

type platformRun struct {
	path      string
	lastError string
}

func newPlatformRun(cfgPath string, cfg *Config) *platformRun {
	id := sha256.Sum256([]byte(cfg.Server + "\x00" + cfg.HostID))
	name := fmt.Sprintf("windows-events-%x.json", id[:12])
	return &platformRun{path: filepath.Join(filepath.Dir(cfgPath), name)}
}

func (p *platformRun) poll(ctx context.Context, cl *http.Client, cfg *Config) {
	err := p.syncEvents(ctx, cl, cfg)
	if err != nil && ctx.Err() == nil && err.Error() != p.lastError {
		log.Printf("журналы Windows: %v", err)
		p.lastError = err.Error()
	}
	if err == nil {
		p.lastError = ""
	}
}

func (p *platformRun) syncEvents(ctx context.Context, cl *http.Client, cfg *Config) error {
	var state eventState
	b, err := os.ReadFile(p.path)
	switch {
	case err == nil:
		if err := json.Unmarshal(b, &state); err != nil {
			return err
		}
	case !errors.Is(err, os.ErrNotExist):
		return err
	}
	if state.Cursors == nil {
		start := eventCursor{Timestamp: time.Now().Add(-time.Hour).UnixMilli()}
		state.Cursors = map[string]eventCursor{"System": start, "Application": start}
		if err := p.save(state); err != nil {
			return err
		}
	}
	if len(state.Pending) == 0 {
		cursors, err := json.Marshal(state.Cursors)
		if err != nil {
			return err
		}
		out, err := powershell(ctx, windowsEventsScript, "SENTRA_EVENT_CURSORS="+string(cursors))
		if err != nil {
			return err
		}
		if err := json.Unmarshal(out, &state.Pending); err != nil {
			return err
		}
		if len(state.Pending) == 0 {
			return nil
		}
		if err := p.save(state); err != nil {
			return err
		}
	}
	if err := post(ctx, cl, cfg, "/api/agent/windows-events", state.Pending); err != nil {
		return err
	}
	for _, e := range state.Pending {
		state.Cursors[e.Channel] = eventCursor{RecordID: e.RecordID, Timestamp: e.Timestamp}
	}
	state.Pending = nil
	return p.save(state)
}

func (p *platformRun) save(state eventState) error {
	b, err := json.Marshal(state)
	if err != nil {
		return err
	}
	return writePrivateFile(p.path, b)
}
