package server

import (
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"
)

// Логин и пароль устройства. Хранятся зашифрованными, видны инженеру и
// администратору, и только после кода двухфакторной проверки.

const credentialsSchema = `
CREATE TABLE IF NOT EXISTS device_credentials (
  host_id TEXT PRIMARY KEY REFERENCES hosts(id) ON DELETE CASCADE,
  data TEXT NOT NULL,
  updated_at INTEGER NOT NULL,
  updated_by TEXT NOT NULL
);
`

type credentials struct {
	Login    string `json:"login"`
	Password string `json:"password"`
}

type sealedCredentials struct {
	Data      string
	UpdatedAt int64
	UpdatedBy string
}

func credentialsOwner(hostID string) string { return "host:" + hostID }

func (s *Store) Credentials(hostID string) (c sealedCredentials, err error) {
	err = s.db.QueryRow(`SELECT data, updated_at, updated_by FROM device_credentials WHERE host_id=?`, hostID).
		Scan(&c.Data, &c.UpdatedAt, &c.UpdatedBy)
	return
}

func (s *Store) SetCredentials(hostID, data, by string) error {
	_, err := s.db.Exec(`INSERT INTO device_credentials(host_id, data, updated_at, updated_by) VALUES(?,?,?,?)
		ON CONFLICT(host_id) DO UPDATE SET data=excluded.data, updated_at=excluded.updated_at, updated_by=excluded.updated_by`,
		hostID, data, time.Now().Unix(), by)
	return err
}

func (s *Store) DeleteCredentials(hostID string) error {
	_, err := s.db.Exec(`DELETE FROM device_credentials WHERE host_id=?`, hostID)
	return err
}

// HasSealed — есть ли в базе что-нибудь зашифрованное.
func (s *Store) HasSealed() (yes bool) {
	s.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM device_credentials) OR EXISTS(SELECT 1 FROM users WHERE totp_secret<>'')`).Scan(&yes)
	return
}

func (s *Server) credentialsHost(w http.ResponseWriter, r *http.Request) (*Host, bool) {
	h, err := s.st.Host(r.PathValue("id"))
	if err != nil {
		httpErr(w, http.StatusNotFound, "устройство не найдено")
		return nil, false
	}
	return h, true
}

// getCredentials говорит только, сохранён ли доступ. Сам логин здесь не отдаём.
func (s *Server) getCredentials(w http.ResponseWriter, r *http.Request, u *User) {
	h, ok := s.credentialsHost(w, r)
	if !ok {
		return
	}
	c, err := s.st.Credentials(h.ID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		httpErr(w, http.StatusInternalServerError, "не удалось прочитать доступ")
		return
	}
	t, terr := s.st.TOTP(u.ID)
	if terr != nil {
		httpErr(w, http.StatusInternalServerError, "не удалось прочитать доступ")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"saved": err == nil, "updated_at": c.UpdatedAt, "updated_by": c.UpdatedBy,
		"two_factor": t.Secret != ""})
}

func (s *Server) putCredentials(w http.ResponseWriter, r *http.Request, u *User) {
	h, ok := s.credentialsHost(w, r)
	if !ok {
		return
	}
	var in credentials
	if err := readJSON(r, &in, 8192); err != nil {
		httpErr(w, http.StatusBadRequest, "проверьте логин и пароль")
		return
	}
	in.Login = strings.TrimSpace(in.Login)
	if in.Password == "" {
		httpErr(w, http.StatusBadRequest, "введите пароль")
		return
	}
	if utf8.RuneCountInString(in.Login) > 128 || utf8.RuneCountInString(in.Password) > 256 {
		httpErr(w, http.StatusBadRequest, "логин до 128 символов, пароль до 256")
		return
	}
	plain, _ := json.Marshal(in)
	if err := s.st.SetCredentials(h.ID, s.vault.seal(plain, credentialsOwner(h.ID)), u.Login); err != nil {
		httpErr(w, http.StatusInternalServerError, "не удалось сохранить доступ")
		return
	}
	log.Printf("доступ к устройству %s (%s) сохранён: %s", h.Name, h.ID, u.Login)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) deleteCredentials(w http.ResponseWriter, r *http.Request, u *User) {
	h, ok := s.credentialsHost(w, r)
	if !ok {
		return
	}
	if err := s.st.DeleteCredentials(h.ID); err != nil {
		httpErr(w, http.StatusInternalServerError, "не удалось удалить доступ")
		return
	}
	log.Printf("доступ к устройству %s (%s) удалён: %s", h.Name, h.ID, u.Login)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) revealCredentials(w http.ResponseWriter, r *http.Request, u *User) {
	h, ok := s.credentialsHost(w, r)
	if !ok {
		return
	}
	var in struct{ Code string }
	if err := readJSON(r, &in, 4096); err != nil {
		httpErr(w, http.StatusBadRequest, "введите код")
		return
	}
	sealed, err := s.st.Credentials(h.ID)
	if err != nil {
		httpErr(w, http.StatusNotFound, "логин и пароль не сохранены")
		return
	}
	if !s.checkCode(w, u, in.Code) {
		return
	}
	var out credentials
	plain, err := s.vault.open(sealed.Data, credentialsOwner(h.ID))
	if err == nil {
		err = json.Unmarshal(plain, &out)
	}
	if err != nil {
		httpErr(w, http.StatusInternalServerError, errVault.Error()+". Верните файл "+vaultKeyFile+" из резервной копии или введите доступ заново")
		return
	}
	log.Printf("доступ к устройству %s (%s) открыт: %s с %s", h.Name, h.ID, u.Login, clientIP(r))
	writeJSON(w, http.StatusOK, out)
}
