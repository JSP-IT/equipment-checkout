package web

import (
	"fmt"
	"net/http"
	"strings"

	"rsc.io/qr"

	"github.com/JSP-IT/equipment-checkout/internal/store"
)

// QR code labels. A label's code holds the item's address in the register, so that scanning it with a phone
// opens the item's page (after signing in); the scan field of the register also accepts it.

// itemURL returns the absolute address of an item's page: under BASE_URL, or else under the address the request
// came to.
func (s *Server) itemURL(r *http.Request, id string) string { return s.absURL(r, "/equipment/"+id) }

// absURL returns the absolute address of a page of the register: under BASE_URL, or else under the address the
// request came to.
func (s *Server) absURL(r *http.Request, path string) string {
	if u := s.suiteURL(path); u != "" {
		return u
	}
	scheme := "http"
	if r.TLS != nil || s.cfg.CookieSecure {
		scheme = "https"
	}
	return scheme + "://" + r.Host + path
}

// qrSVG draws a QR code as an SVG image with a quiet zone of four modules.
func qrSVG(text string) ([]byte, error) {
	code, err := qr.Encode(text, qr.M)
	if err != nil {
		return nil, err
	}
	const quiet = 4
	n := code.Size + 2*quiet
	var b strings.Builder
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" shape-rendering="crispEdges">`, n, n)
	fmt.Fprintf(&b, `<rect width="%d" height="%d" fill="#fff"/><path fill="#000" d="`, n, n)
	for y := 0; y < code.Size; y++ {
		for x := 0; x < code.Size; x++ {
			if code.Black(x, y) {
				fmt.Fprintf(&b, "M%d %dh1v1h-1z", x+quiet, y+quiet)
			}
		}
	}
	b.WriteString(`"/></svg>`)
	return []byte(b.String()), nil
}

func (s *Server) equipmentQR(w http.ResponseWriter, r *http.Request, req *request) {
	e, ok := s.loadEquipment(w, r, req)
	if !ok {
		return
	}
	svg, err := qrSVG(s.itemURL(r, e.ID))
	if err != nil {
		s.serverError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "image/svg+xml")
	w.Header().Set("Cache-Control", "private, max-age=3600")
	w.Write(svg)
}

// maxLabels limits one sheet of labels.
const maxLabels = 300

type labelsData struct {
	Items  []store.Equipment
	Filter store.EquipmentFilter
	Query  string
	Capped bool
}

// labels shows a printable sheet of labels: the items given by id parameters, or those of the equipment list's
// filter.
func (s *Server) labels(w http.ResponseWriter, r *http.Request, req *request) {
	q := r.URL.Query()
	var items []store.Equipment
	f := equipmentFilter(q)
	if ids := q["id"]; len(ids) > 0 {
		for _, id := range ids {
			if len(items) >= maxLabels {
				break
			}
			if !store.ValidID(id) {
				continue
			}
			if e, err := s.store.EquipmentByID(r.Context(), id); err == nil {
				items = append(items, e)
			}
		}
	} else {
		var err error
		if items, err = s.store.ListEquipment(r.Context(), f); err != nil {
			s.serverError(w, r, err)
			return
		}
	}
	d := labelsData{Items: items, Filter: f, Query: filterQuery(f)}
	if len(d.Items) > maxLabels {
		d.Items, d.Capped = d.Items[:maxLabels], true
	}
	p := s.page(r, req, "equipment", req.l.T("labels.title"), d)
	p.Bare = true
	s.render(w, r, http.StatusOK, "labels", p)
}
