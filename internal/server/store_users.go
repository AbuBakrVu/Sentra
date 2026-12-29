package server

import (
	"errors"
	"time"
)

var errLastAdmin = errors.New("в системе должен остаться хотя бы один администратор")

type UserInfo struct {
	User
	CreatedAt int64 `json:"created_at"`
	LastLogin int64 `json:"last_login"`
	TwoFactor bool  `json:"two_factor"`
}

func (s *Store) Users() ([]UserInfo, error) {
	rows, err := s.db.Query(`SELECT id, login, role, created_at, last_login, totp_secret<>'' FROM users ORDER BY login COLLATE NOCASE`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []UserInfo{}
	for rows.Next() {
		var u UserInfo
		if err := rows.Scan(&u.ID, &u.Login, &u.Role, &u.CreatedAt, &u.LastLogin, &u.TwoFactor); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

func (s *Store) UserByID(id int64) (*User, error) {
	var u User
	if err := s.db.QueryRow(`SELECT id, login, role FROM users WHERE id=?`, id).Scan(&u.ID, &u.Login, &u.Role); err != nil {
		return nil, err
	}
	return &u, nil
}

func (s *Store) LoggedIn(id int64) {
	s.db.Exec(`UPDATE users SET last_login=? WHERE id=?`, time.Now().Unix(), id)
}

// Проверка на последнего администратора — в самом запросе: два администратора
// могут одновременно понизить друг друга.
const notLastAdmin = ` AND (role<>'admin' OR (SELECT count(*) FROM users WHERE role='admin')>1)`

func (s *Store) SetRole(id int64, role string) error {
	if role == roleAdmin {
		_, err := s.db.Exec(`UPDATE users SET role=? WHERE id=?`, role, id)
		return err
	}
	return s.oneUser(`UPDATE users SET role=? WHERE id=?`+notLastAdmin, role, id)
}

// DeleteUser удаляет учётную запись и сразу закрывает её сессии.
func (s *Store) DeleteUser(id int64) error {
	if err := s.oneUser(`DELETE FROM users WHERE id=?`+notLastAdmin, id); err != nil {
		return err
	}
	_, err := s.db.Exec(`DELETE FROM sessions WHERE user_id=?`, id)
	return err
}

func (s *Store) oneUser(query string, args ...any) error {
	res, err := s.db.Exec(query, args...)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err == nil && n == 0 {
		err = errLastAdmin
	}
	return err
}
