package server

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Роли идут по возрастанию прав: каждая следующая может всё, что предыдущая.
const (
	roleViewer   = "viewer"   // только смотрит
	roleOperator = "operator" // дежурный: берёт проблемы в работу
	roleEngineer = "engineer" // подключает и настраивает устройства
	roleAdmin    = "admin"    // ещё и управляет пользователями
)

var roleLevel = map[string]int{roleViewer: 1, roleOperator: 2, roleEngineer: 3, roleAdmin: 4}

var roleDenied = map[string]string{
	roleOperator: "действие доступно дежурному, инженеру и администратору",
	roleEngineer: "действие доступно инженеру и администратору",
	roleAdmin:    "действие доступно администратору",
}

// can — хватает ли роли. Незнакомая роль не даёт никаких прав.
func (u *User) can(role string) bool {
	return roleLevel[u.Role] > 0 && roleLevel[u.Role] >= roleLevel[role]
}

func (s *Server) need(role string, next func(http.ResponseWriter, *http.Request, *User)) http.HandlerFunc {
	return s.auth(func(w http.ResponseWriter, r *http.Request, u *User) {
		if !u.can(role) {
			httpErr(w, http.StatusForbidden, roleDenied[role])
			return
		}
		next(w, r, u)
	})
}

func (s *Server) operator(next func(http.ResponseWriter, *http.Request, *User)) http.HandlerFunc {
	return s.need(roleOperator, next)
}

func (s *Server) engineer(next func(http.ResponseWriter, *http.Request, *User)) http.HandlerFunc {
	return s.need(roleEngineer, next)
}

func (s *Server) admin(next func(http.ResponseWriter, *http.Request, *User)) http.HandlerFunc {
	return s.need(roleAdmin, next)
}

func checkNewPassword(pw string) error {
	if length := utf8.RuneCountInString(pw); length < 8 || length > 128 {
		return errors.New("пароль должен содержать от 8 до 128 символов")
	}
	return nil
}

func (s *Server) createUser(w http.ResponseWriter, r *http.Request, _ *User) {
	var in struct{ Login, Password, Role string }
	if err := readJSON(r, &in, 4096); err != nil {
		httpErr(w, http.StatusBadRequest, "неверные данные пользователя")
		return
	}
	login := strings.TrimSpace(in.Login)
	if login == "" || utf8.RuneCountInString(login) > 64 || strings.ContainsFunc(login, func(c rune) bool {
		return !unicode.IsGraphic(c) || unicode.IsSpace(c)
	}) {
		httpErr(w, http.StatusBadRequest, "введите логин до 64 символов без пробелов")
		return
	}
	if err := checkNewPassword(in.Password); err != nil {
		httpErr(w, http.StatusBadRequest, err.Error())
		return
	}
	role := in.Role
	if role == "" {
		role = roleViewer
	}
	if roleLevel[role] == 0 {
		httpErr(w, http.StatusBadRequest, "неизвестная роль")
		return
	}
	switch err := s.st.CreateUser(login, in.Password, role); {
	case errors.Is(err, errLoginTaken):
		httpErr(w, http.StatusConflict, errLoginTaken.Error())
	case err != nil:
		httpErr(w, http.StatusInternalServerError, "не удалось создать пользователя")
	default:
		writeJSON(w, http.StatusCreated, map[string]string{"login": login, "role": role})
	}
}

func (s *Server) listUsers(w http.ResponseWriter, _ *http.Request, _ *User) {
	list, err := s.st.Users()
	if err != nil {
		httpErr(w, http.StatusInternalServerError, "не удалось прочитать список пользователей")
		return
	}
	writeJSON(w, http.StatusOK, list)
}

// updateUser меняет роль или пароль другого пользователя.
func (s *Server) updateUser(w http.ResponseWriter, r *http.Request, me *User) {
	var in struct {
		Role     *string `json:"role"`
		Password *string `json:"password"`
	}
	if err := readJSON(r, &in, 4096); err != nil || (in.Role == nil) == (in.Password == nil) {
		httpErr(w, http.StatusBadRequest, "укажите новую роль или новый пароль")
		return
	}
	target, ok := s.otherUser(w, r, me)
	if !ok {
		return
	}
	if in.Password != nil {
		if err := checkNewPassword(*in.Password); err != nil {
			httpErr(w, http.StatusBadRequest, err.Error())
			return
		}
		if err := s.st.SetPassword(target.ID, *in.Password); err != nil {
			httpErr(w, http.StatusInternalServerError, "не удалось сменить пароль")
			return
		}
		if target.Login == "admin" {
			os.Remove(filepath.Join(s.cfg.DataDir, "initial-admin-password.txt"))
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
		return
	}
	if roleLevel[*in.Role] == 0 {
		httpErr(w, http.StatusBadRequest, "неизвестная роль")
		return
	}
	s.userResult(w, s.st.SetRole(target.ID, *in.Role))
}

func (s *Server) deleteUser(w http.ResponseWriter, r *http.Request, me *User) {
	if target, ok := s.otherUser(w, r, me); ok {
		s.userResult(w, s.st.DeleteUser(target.ID))
	}
}

// otherUser находит пользователя из адреса запроса. Себя менять нельзя: так
// администратор не закроет себе доступ по ошибке.
func (s *Server) otherUser(w http.ResponseWriter, r *http.Request, me *User) (*User, bool) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if id == me.ID {
		httpErr(w, http.StatusBadRequest, "свою учётную запись здесь изменить нельзя, пароль меняется в «Настройках»")
		return nil, false
	}
	u, err := s.st.UserByID(id)
	if err != nil {
		httpErr(w, http.StatusNotFound, "пользователь не найден")
		return nil, false
	}
	return u, true
}

func (s *Server) userResult(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errLastAdmin):
		httpErr(w, http.StatusConflict, err.Error())
	case err != nil:
		httpErr(w, http.StatusInternalServerError, "не удалось сохранить изменения")
	default:
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	}
}
