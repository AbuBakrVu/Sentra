package server

import (
	"database/sql"
	"log"
	"net/http"
	"time"

	"sentra/internal/proto"
)

const windowsSchema = `
CREATE TABLE IF NOT EXISTS windows_events (
  host_id TEXT NOT NULL REFERENCES hosts(id) ON DELETE CASCADE,
  channel TEXT NOT NULL,
  record_id INTEGER NOT NULL,
  event_id INTEGER NOT NULL,
  level INTEGER NOT NULL,
  provider TEXT NOT NULL,
  ts INTEGER NOT NULL,
  message TEXT NOT NULL,
  PRIMARY KEY(host_id, channel, record_id, ts)
);
CREATE INDEX IF NOT EXISTS windows_events_host_ts ON windows_events(host_id, ts DESC, channel, record_id DESC);
CREATE INDEX IF NOT EXISTS windows_events_ts ON windows_events(ts);
`

func (s *Server) agentWindowsEvents(w http.ResponseWriter, r *http.Request) {
	id, osName, ok := s.authorizeAgent(r)
	if !ok {
		httpErr(w, http.StatusUnauthorized, "неизвестный агент")
		return
	}
	if osName != "windows" {
		httpErr(w, http.StatusForbidden, "журналы доступны для агентов Windows")
		return
	}
	var events []proto.WindowsEvent
	if err := readJSON(r, &events, 2<<20); err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if len(events) == 0 || len(events) > 100 {
		httpErr(w, http.StatusBadRequest, "пакет должен содержать от 1 до 100 событий")
		return
	}
	for _, e := range events {
		if (e.Channel != "System" && e.Channel != "Application") || e.RecordID <= 0 || e.Timestamp <= 0 ||
			e.Level < 1 || e.Level > 3 || e.EventID < 0 || e.EventID > 65535 || len(e.Provider) > 1024 || len(e.Message) > 8192 {
			httpErr(w, http.StatusBadRequest, "неверные поля события Windows")
			return
		}
	}
	if err := s.st.saveWindowsEvents(id, events, time.Now()); err != nil {
		log.Printf("запись событий Windows %s: %v", id, err)
		httpErr(w, http.StatusServiceUnavailable, "хранилище событий недоступно")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Store) saveWindowsEvents(id string, events []proto.WindowsEvent, now time.Time) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	cutoff := now.AddDate(0, 0, -30).UnixMilli()
	for _, e := range events {
		if e.Timestamp < cutoff {
			continue
		}
		_, err := tx.Exec(`INSERT INTO windows_events(host_id, channel, record_id, event_id, level, provider, ts, message)
            VALUES(?,?,?,?,?,?,?,?) ON CONFLICT(host_id, channel, record_id, ts) DO NOTHING`,
			id, e.Channel, e.RecordID, e.EventID, e.Level, e.Provider, e.Timestamp, e.Message)
		if err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`DELETE FROM windows_events WHERE ts < ?`, cutoff); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM windows_events WHERE rowid IN (
        SELECT rowid FROM windows_events WHERE host_id=? ORDER BY ts DESC, channel, record_id DESC LIMIT -1 OFFSET 10000)`, id); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Server) windowsEvents(w http.ResponseWriter, r *http.Request, _ *User) {
	id := r.PathValue("id")
	h, err := s.st.Host(id)
	if err == sql.ErrNoRows || (err == nil && h.Inventory.OS != "windows") {
		httpErr(w, http.StatusNotFound, "сервер Windows не найден")
		return
	}
	if err != nil {
		httpErr(w, http.StatusInternalServerError, "не удалось открыть сервер")
		return
	}
	rows, err := s.st.db.Query(`SELECT channel, record_id, event_id, level, provider, ts, message
        FROM windows_events WHERE host_id=? AND ts>=? ORDER BY ts DESC, channel, record_id DESC LIMIT 50`,
		id, time.Now().AddDate(0, 0, -30).UnixMilli())
	if err != nil {
		httpErr(w, http.StatusInternalServerError, "не удалось прочитать события Windows")
		return
	}
	defer rows.Close()
	events := make([]proto.WindowsEvent, 0, 50)
	for rows.Next() {
		var e proto.WindowsEvent
		if err := rows.Scan(&e.Channel, &e.RecordID, &e.EventID, &e.Level, &e.Provider, &e.Timestamp, &e.Message); err != nil {
			httpErr(w, http.StatusInternalServerError, "не удалось прочитать события Windows")
			return
		}
		events = append(events, e)
	}
	if rows.Err() != nil {
		httpErr(w, http.StatusInternalServerError, "не удалось прочитать события Windows")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, events)
}

func summarizeWindows(dst map[string]any, samples []proto.Sample) {
	services := map[string]float64{}
	physical := map[string]map[string]any{}
	network := map[string]map[string]float64{}
	disks := map[string]map[string]float64{}
	for _, s := range samples {
		switch s.Name {
		case proto.MWinService:
			services[s.Labels["service"]] = s.Value
		case proto.MWinDisk, proto.MWinDiskTemp, proto.MWinDiskWear, proto.MWinDiskReadErrors, proto.MWinDiskWriteErrors:
			key := s.Labels["device"] + ":" + s.Labels["disk"]
			row := physical[key]
			if row == nil {
				row = map[string]any{"name": s.Labels["disk"], "bus": s.Labels["bus"]}
				physical[key] = row
			}
			row[s.Name] = s.Value
		case proto.MWinRead, proto.MWinWrite, proto.MWinReadMS, proto.MWinWriteMS:
			name := s.Labels["mount"]
			if disks[name] == nil {
				disks[name] = map[string]float64{}
			}
			disks[name][s.Name] = s.Value
		case proto.MNetRx, proto.MNetTx, proto.MNetErrors:
			name := s.Labels["iface"]
			if network[name] == nil {
				network[name] = map[string]float64{}
			}
			network[name][s.Name] = s.Value
		}
	}
	dst["windows_services"] = services
	dst["windows_physical_disks"] = physical
	dst["windows_network"] = network
	dst["windows_disk_io"] = disks
}
