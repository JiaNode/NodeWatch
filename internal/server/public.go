package server

import (
	"net/http"
	"unicode/utf8"
)

const statusPageKey = "status_page"

type statusPage struct {
	Enabled bool   `json:"enabled"`
	Title   string `json:"title"`
}

func (s *Server) statusPage() (statusPage, error) {
	p := statusPage{Title: "服务器状态"}
	err := s.Store.Setting(statusPageKey, &p)
	return p, err
}

// publicNode 是公开状态页的数据。它特意不复用 NodeView：
// 以后给 NodeView 加字段时，不会意外公开主机名、备注、价格等信息。
type publicNode struct {
	Name   string   `json:"name"`
	Group  string   `json:"group"`
	Note   string   `json:"note"` // 只含公开备注
	Online bool     `json:"online"`
	CPU    *float64 `json:"cpu"`
	Mem    *float64 `json:"mem"`
	Disk   *float64 `json:"disk"`
	RxRate float64  `json:"rx_rate"`
	TxRate float64  `json:"tx_rate"`
	Uptime uint64   `json:"uptime"`
}

func percent(used, total uint64) *float64 {
	if total == 0 {
		return nil
	}
	v := float64(used) / float64(total) * 100
	return &v
}

func (s *Server) publicStatus(w http.ResponseWriter, _ *http.Request) {
	page, err := s.statusPage()
	if err != nil {
		s.internal(w, err)
		return
	}
	if !page.Enabled {
		fail(w, http.StatusNotFound, "状态页未开启")
		return
	}
	nodes, _ := s.hub.snapshot()
	out := []publicNode{}
	for _, n := range nodes {
		if !n.Meta.Public {
			continue
		}
		p := publicNode{Name: n.Name, Group: n.Meta.Group, Note: n.Meta.PublicNote, Online: n.Online}
		if m := n.Metrics; n.Online && m != nil {
			p.CPU, p.Mem, p.Disk = m.CPU, percent(m.MemUsed, m.MemTotal), percent(m.DiskUsed, m.DiskTotal)
			p.RxRate, p.TxRate, p.Uptime = n.RxRate, n.TxRate, m.Uptime
		}
		out = append(out, p)
	}
	writeJSON(w, http.StatusOK, map[string]any{"title": page.Title, "nodes": out})
}

func (s *Server) getStatusPage(w http.ResponseWriter, _ *http.Request, _, _ string) {
	page, err := s.statusPage()
	if err != nil {
		s.internal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, page)
}

func (s *Server) putStatusPage(w http.ResponseWriter, r *http.Request, _, user string) {
	var page statusPage
	if !readJSON(w, r, &page) {
		return
	}
	page.Title = cleanText(page.Title, 256)
	if n := utf8.RuneCountInString(page.Title); n < 1 || n > 64 {
		fail(w, http.StatusBadRequest, "标题长度应为 1–64 个字符")
		return
	}
	old, err := s.statusPage()
	if err != nil {
		s.internal(w, err)
		return
	}
	if err := s.Store.SetSetting(statusPageKey, page); err != nil {
		s.internal(w, err)
		return
	}
	change := "修改公开状态页标题"
	if page.Enabled != old.Enabled {
		change = map[bool]string{true: "开启", false: "关闭"}[page.Enabled] + "公开状态页"
	}
	s.audit(r, user, change)
	w.WriteHeader(http.StatusNoContent)
}
