package server

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Двухфакторная проверка: одноразовые коды из приложения (TOTP, RFC 6238).
// Спрашиваем код каждый раз, когда человек открывает логин и пароль устройства.

const (
	totpStep     = 30 // секунд
	totpTries    = 10 // неудач за totpTryFor
	totpTryFor   = 15 * time.Minute
	totpTooMany  = "слишком много попыток, подождите 15 минут"
	totpBadCode  = "неверный код. Проверьте, что время на телефоне выставлено автоматически"
	totpOldCode  = "этот код уже использован, дождитесь следующего"
	totpNotSetUp = "сначала включите двухфакторную проверку"
)

var totpEnc = base32.StdEncoding.WithPadding(base32.NoPadding)

func totpCode(secret []byte, step int64) string {
	mac := hmac.New(sha1.New, secret)
	binary.Write(mac, binary.BigEndian, uint64(step))
	sum := mac.Sum(nil)
	off := sum[len(sum)-1] & 15
	return fmt.Sprintf("%06d", (binary.BigEndian.Uint32(sum[off:])&0x7fffffff)%1_000_000)
}

// totpMatch возвращает шаг, которому подходит код. Соседние шаги принимаем:
// часы телефона и сервера могут немного расходиться.
func totpMatch(secret []byte, code string, now time.Time) (int64, bool) {
	cur := now.Unix() / totpStep
	for _, step := range []int64{cur, cur - 1, cur + 1} {
		if subtle.ConstantTimeCompare([]byte(totpCode(secret, step)), []byte(code)) == 1 {
			return step, true
		}
	}
	return 0, false
}

// tryLimit ограничивает подбор. Попытку записываем до проверки, чтобы пачка
// одновременных запросов не обошла предел. Пароль и код считаем раздельно:
// верный пароль не должен обнулять счётчик кодов.
type tryLimit struct {
	mu    sync.Mutex
	tries map[string][]time.Time
}

func (l *tryLimit) take(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.tries == nil {
		l.tries = map[string][]time.Time{}
	}
	var recent []time.Time
	for _, t := range l.tries[key] {
		if time.Since(t) < totpTryFor {
			recent = append(recent, t)
		}
	}
	ok := len(recent) < totpTries
	if ok {
		recent = append(recent, time.Now())
	}
	l.tries[key] = recent
	return ok
}

func (l *tryLimit) clear(key string) {
	l.mu.Lock()
	delete(l.tries, key)
	l.mu.Unlock()
}

// ---------- хранение ----------

type totpState struct {
	Secret  string // зашифрован; пусто — проверка выключена
	Pending string // зашифрован; ждёт первого кода
}

func totpOwner(userID int64) string { return "totp:" + strconv.FormatInt(userID, 10) }

func (s *Store) TOTP(userID int64) (t totpState, err error) {
	err = s.db.QueryRow(`SELECT totp_secret, totp_pending FROM users WHERE id=?`, userID).Scan(&t.Secret, &t.Pending)
	return
}

func (s *Store) changed(query string, args ...any) (bool, error) {
	res, err := s.db.Exec(query, args...)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

func (s *Store) SetTOTPPending(userID int64, sealed string) (bool, error) {
	return s.changed(`UPDATE users SET totp_pending=? WHERE id=? AND totp_secret=''`, sealed, userID)
}

func (s *Store) EnableTOTP(userID int64, pending string, step int64) (bool, error) {
	return s.changed(`UPDATE users SET totp_secret=totp_pending, totp_pending='', totp_step=?
		WHERE id=? AND totp_secret='' AND totp_pending=?`, step, userID, pending)
}

// UseTOTPStep отмечает код использованным. Второй раз тот же код не пройдёт.
func (s *Store) UseTOTPStep(userID int64, secret string, step int64) (bool, error) {
	return s.changed(`UPDATE users SET totp_step=? WHERE id=? AND totp_secret=? AND totp_step<?`, step, userID, secret, step)
}

func (s *Store) ResetTOTP(userID int64) error {
	_, err := s.db.Exec(`UPDATE users SET totp_secret='', totp_pending='', totp_step=0 WHERE id=?`, userID)
	return err
}

// ResetTwoFactor выключает проверку из командной строки: единственный
// администратор мог потерять телефон.
func ResetTwoFactor(dataDir, login string) error {
	st, err := OpenStore(filepath.Join(dataDir, "sentra.db"))
	if err != nil {
		return err
	}
	defer st.db.Close()
	ok, err := st.changed(`UPDATE users SET totp_secret='', totp_pending='', totp_step=0 WHERE login=?`, login)
	if err == nil && !ok {
		err = errors.New("пользователь не найден: " + login)
	}
	return err
}

// ---------- API ----------

func userKey(kind string, u *User) string { return kind + ":" + strconv.FormatInt(u.ID, 10) }

func cleanCode(code string) string { return strings.Join(strings.Fields(code), "") }

// checkOwnPassword и checkCode сами отвечают на ошибку. Код 401 здесь нельзя:
// интерфейс решит, что сессия закончилась.
func (s *Server) checkOwnPassword(w http.ResponseWriter, u *User, password string) bool {
	key := userKey("password", u)
	if !s.tries.take(key) {
		httpErr(w, http.StatusTooManyRequests, totpTooMany)
		return false
	}
	if _, err := s.st.Authenticate(u.Login, password); err != nil {
		httpErr(w, http.StatusBadRequest, "неверный пароль от Sentra")
		return false
	}
	s.tries.clear(key)
	return true
}

func (s *Server) checkCode(w http.ResponseWriter, u *User, code string) bool {
	t, err := s.st.TOTP(u.ID)
	if err != nil {
		httpErr(w, http.StatusInternalServerError, "не удалось проверить код")
		return false
	}
	if t.Secret == "" {
		writeJSON(w, http.StatusConflict, map[string]string{"error": totpNotSetUp, "code": "2fa_off"})
		return false
	}
	secret, err := s.vault.open(t.Secret, totpOwner(u.ID))
	if err != nil {
		httpErr(w, http.StatusInternalServerError, "ключ шифрования сменился, попросите администратора сбросить вам двухфакторную проверку")
		return false
	}
	key := userKey("code", u)
	if !s.tries.take(key) {
		httpErr(w, http.StatusTooManyRequests, totpTooMany)
		return false
	}
	step, ok := totpMatch(secret, cleanCode(code), time.Now())
	if !ok {
		log.Printf("двухфакторная проверка: неверный код, пользователь %s", u.Login)
		httpErr(w, http.StatusBadRequest, totpBadCode)
		return false
	}
	fresh, err := s.st.UseTOTPStep(u.ID, t.Secret, step)
	if err != nil {
		httpErr(w, http.StatusInternalServerError, "не удалось проверить код")
		return false
	}
	if !fresh {
		httpErr(w, http.StatusBadRequest, totpOldCode)
		return false
	}
	s.tries.clear(key)
	return true
}

func (s *Server) getTwoFactor(w http.ResponseWriter, _ *http.Request, u *User) {
	t, err := s.st.TOTP(u.ID)
	if err != nil {
		httpErr(w, http.StatusInternalServerError, "не удалось прочитать настройки")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"enabled": t.Secret != ""})
}

// setupTwoFactor выдаёт новый секрет. Пароль спрашиваем, чтобы по чужой
// открытой сессии нельзя было привязать свой телефон.
func (s *Server) setupTwoFactor(w http.ResponseWriter, r *http.Request, u *User) {
	var in struct{ Password string }
	if err := readJSON(r, &in, 4096); err != nil {
		httpErr(w, http.StatusBadRequest, "введите пароль")
		return
	}
	if !s.checkOwnPassword(w, u, in.Password) {
		return
	}
	secret := make([]byte, 20)
	rand.Read(secret)
	ok, err := s.st.SetTOTPPending(u.ID, s.vault.seal(secret, totpOwner(u.ID)))
	if err != nil {
		httpErr(w, http.StatusInternalServerError, "не удалось сохранить настройки")
		return
	}
	if !ok {
		httpErr(w, http.StatusConflict, "двухфакторная проверка уже включена")
		return
	}
	text := totpEnc.EncodeToString(secret)
	uri := "otpauth://totp/" + url.PathEscape("Sentra:"+u.Login) + "?secret=" + text + "&issuer=Sentra"
	writeJSON(w, http.StatusOK, map[string]string{"secret": text, "uri": uri})
}

func (s *Server) confirmTwoFactor(w http.ResponseWriter, r *http.Request, u *User) {
	var in struct{ Code string }
	if err := readJSON(r, &in, 4096); err != nil {
		httpErr(w, http.StatusBadRequest, "введите код")
		return
	}
	t, err := s.st.TOTP(u.ID)
	if err != nil || t.Pending == "" {
		httpErr(w, http.StatusConflict, "начните настройку заново")
		return
	}
	secret, err := s.vault.open(t.Pending, totpOwner(u.ID))
	if err != nil {
		httpErr(w, http.StatusConflict, "начните настройку заново")
		return
	}
	key := userKey("code", u)
	if !s.tries.take(key) {
		httpErr(w, http.StatusTooManyRequests, totpTooMany)
		return
	}
	step, ok := totpMatch(secret, cleanCode(in.Code), time.Now())
	if !ok {
		httpErr(w, http.StatusBadRequest, totpBadCode)
		return
	}
	if ok, err = s.st.EnableTOTP(u.ID, t.Pending, step); err != nil || !ok {
		httpErr(w, http.StatusConflict, "начните настройку заново")
		return
	}
	s.tries.clear(key)
	log.Printf("двухфакторная проверка включена: %s", u.Login)
	writeJSON(w, http.StatusOK, map[string]bool{"enabled": true})
}

func (s *Server) disableTwoFactor(w http.ResponseWriter, r *http.Request, u *User) {
	var in struct{ Password, Code string }
	if err := readJSON(r, &in, 4096); err != nil {
		httpErr(w, http.StatusBadRequest, "введите пароль и код")
		return
	}
	if !s.checkOwnPassword(w, u, in.Password) || !s.checkCode(w, u, in.Code) {
		return
	}
	if err := s.st.ResetTOTP(u.ID); err != nil {
		httpErr(w, http.StatusInternalServerError, "не удалось сохранить настройки")
		return
	}
	log.Printf("двухфакторная проверка выключена: %s", u.Login)
	writeJSON(w, http.StatusOK, map[string]bool{"enabled": false})
}

// resetUserTwoFactor — администратор помогает тому, кто потерял телефон.
func (s *Server) resetUserTwoFactor(w http.ResponseWriter, r *http.Request, me *User) {
	target, ok := s.otherUser(w, r, me)
	if !ok {
		return
	}
	if err := s.st.ResetTOTP(target.ID); err != nil {
		httpErr(w, http.StatusInternalServerError, "не удалось сохранить изменения")
		return
	}
	log.Printf("двухфакторная проверка сброшена: %s, администратор %s", target.Login, me.Login)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
