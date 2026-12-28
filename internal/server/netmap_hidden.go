package server

import (
	"encoding/json"
	"log"
	"net/http"
	"slices"
	"time"

	"sentra/internal/netmap"
)

// Устройства, которые администратор удалил с карты. Сканирование находит их
// снова, поэтому храним список и не показываем то, что в нём есть. Так
// удаление можно и отменить.

const netmapHiddenKey = "netmap_hidden"

type hiddenNode struct {
	ID  string `json:"id"`
	MAC string `json:"mac,omitempty"`
	By  string `json:"by"`
	At  int64  `json:"at"`
}

// is — то же ли это устройство. Адрес DHCP мог достаться другому, а само
// устройство — получить новый.
func (h hiddenNode) is(n *netmap.Node) bool {
	if h.MAC != "" && n.MAC != "" {
		return h.MAC == n.MAC
	}
	return h.ID == n.ID
}

func (s *Server) netmapHidden() []hiddenNode {
	var out []hiddenNode
	json.Unmarshal([]byte(s.st.Setting(netmapHiddenKey)), &out)
	return out
}

func (s *Server) setNetmapHidden(list []hiddenNode) error {
	raw, _ := json.Marshal(list)
	return s.st.SetSetting(netmapHiddenKey, string(raw))
}

func hiddenIDs(m *netmap.Map, list []hiddenNode) []string {
	out := []string{}
	for _, n := range m.Nodes {
		if n.Type != "net" && slices.ContainsFunc(list, func(h hiddenNode) bool { return h.is(n) }) {
			out = append(out, n.ID)
		}
	}
	return out
}

func (s *Server) showNetmapNodes(list []hiddenNode, nodes ...*netmap.Node) error {
	left := slices.DeleteFunc(slices.Clone(list), func(h hiddenNode) bool {
		return slices.ContainsFunc(nodes, h.is)
	})
	if len(left) == len(list) {
		return nil
	}
	return s.setNetmapHidden(left)
}

// hideNetmapNodes удаляет устройства с карты или возвращает их обратно.
func (s *Server) hideNetmapNodes(w http.ResponseWriter, r *http.Request, u *User) {
	var in struct {
		IDs    []string `json:"ids"`
		Hidden bool     `json:"hidden"`
	}
	if err := readJSON(r, &in, 1<<20); err != nil || len(in.IDs) == 0 {
		httpErr(w, 400, "Выберите устройства")
		return
	}
	s.netmap.edits.Lock()
	defer s.netmap.edits.Unlock()
	m := s.netmapData()
	var nodes []*netmap.Node
	for _, n := range m.Nodes {
		if n.Type != "net" && slices.Contains(in.IDs, n.ID) {
			nodes = append(nodes, n)
		}
	}
	if len(nodes) == 0 {
		httpErr(w, 404, "Устройства уже нет на карте, обновите страницу")
		return
	}
	list, manual := s.netmapHidden(), s.netmapManual()
	var err error
	if in.Hidden {
		for _, n := range nodes {
			if !slices.ContainsFunc(list, func(h hiddenNode) bool { return h.is(n) }) {
				list = append(list, hiddenNode{ID: n.ID, MAC: n.MAC, By: u.Login, At: time.Now().Unix()})
			}
			// добавленное вручную больше не проверяем при каждом сканировании
			manual = slices.DeleteFunc(manual, func(ip string) bool { return ip == n.IP || slices.Contains(n.IPs, ip) })
		}
		err = s.setNetmapHidden(list)
	} else {
		for _, n := range nodes {
			if n.Manual && n.IP != "" && !slices.Contains(manual, n.IP) && len(manual) < netmapManualMax {
				manual = append(manual, n.IP)
			}
		}
		err = s.showNetmapNodes(list, nodes...)
	}
	if err == nil {
		err = s.setNetmapManual(manual)
	}
	if err != nil {
		httpErr(w, 500, "Не удалось сохранить карту")
		return
	}
	what := "вернул на карту"
	if in.Hidden {
		what = "удалил с карты"
	}
	log.Printf("карта сети: %s %s устройств: %d, первое %s", u.Login, what, len(nodes), nodes[0].ID)
	writeJSON(w, 200, map[string]any{"hidden": hiddenIDs(m, s.netmapHidden())})
}
