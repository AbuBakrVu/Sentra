package server

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"

	"sentra/internal/netmap"
)

// Правки линий карты: подпись и порты, указанные человеком. Хранятся отдельно
// от найденного сканированием, поэтому новое сканирование их не стирает.

const netmapLinksKey = "netmap_links"

// linkEdit относится к паре устройств, а не к найденной связи: порядок A и B
// не важен. Пустой порт — показывать тот, что определился автоматически.
type linkEdit struct {
	A     string `json:"a"`
	B     string `json:"b"`
	Label string `json:"label,omitempty"`
	APort string `json:"a_port,omitempty"`
	BPort string `json:"b_port,omitempty"`
}

func (e linkEdit) joins(a, b string) bool { return e.A == a && e.B == b || e.A == b && e.B == a }

func (s *Server) netmapLinks() []linkEdit {
	out := []linkEdit{}
	json.Unmarshal([]byte(s.st.Setting(netmapLinksKey)), &out)
	return out
}

// putNetmapLink сохраняет подпись и порты одной линии. Все поля пустые —
// линия снова такая, какой её нашло сканирование.
func (s *Server) putNetmapLink(w http.ResponseWriter, r *http.Request, _ *User) {
	var in linkEdit
	if err := readJSON(r, &in, 4<<10); err != nil || in.A == in.B {
		httpErr(w, 400, "Не удалось разобрать изменения")
		return
	}
	// подпись — одна строка: переносы на линии не показать
	in.Label = strings.Join(strings.Fields(in.Label), " ")
	in.APort, in.BPort = strings.TrimSpace(in.APort), strings.TrimSpace(in.BPort)
	if len([]rune(in.Label)) > 100 {
		httpErr(w, 400, "Подпись до 100 символов")
		return
	}
	if len([]rune(in.APort)) > 40 || len([]rune(in.BPort)) > 40 {
		httpErr(w, 400, "Название порта до 40 символов")
		return
	}
	s.netmap.edits.Lock()
	defer s.netmap.edits.Unlock()
	m := s.netmapData()
	for _, id := range []string{in.A, in.B} {
		if !slices.ContainsFunc(m.Nodes, func(n *netmap.Node) bool { return n.ID == id }) {
			httpErr(w, 404, "Устройства уже нет на карте, обновите страницу")
			return
		}
	}
	links := slices.DeleteFunc(s.netmapLinks(), func(e linkEdit) bool { return e.joins(in.A, in.B) })
	if in.Label != "" || in.APort != "" || in.BPort != "" {
		if len(links) >= netmap.MaxAddrs*2 {
			httpErr(w, 400, "Слишком много подписанных линий")
			return
		}
		links = append(links, in)
	}
	raw, _ := json.Marshal(links)
	if err := s.st.SetSetting(netmapLinksKey, string(raw)); err != nil {
		httpErr(w, 500, "Не удалось сохранить карту")
		return
	}
	// раньше порт хранился вместе с ручным подключением: теперь главный — здесь
	edits, old := s.netmapEdits(), false
	for _, p := range [][2]string{{in.A, in.B}, {in.B, in.A}} {
		if e := edits[p[0]]; e.Parent == p[1] && e.Port != "" {
			e.Port = ""
			edits[p[0]], old = e, true
		}
	}
	if old {
		raw, _ := json.Marshal(edits)
		if err := s.st.SetSetting(netmapEditsKey, string(raw)); err != nil {
			httpErr(w, 500, "Не удалось сохранить карту")
			return
		}
	}
	writeJSON(w, 200, map[string]any{"links": links, "edits": edits})
}
