package web

import (
	"net/http"

	"github.com/JSP-IT/equipment-checkout/internal/store"
	"github.com/JSP-IT/equipment-checkout/internal/webhooks"
)

// The pages and the API record webhook events after a change has been stored. A failure to record an event is
// logged; it does not undo the change. Demo data never makes events.

func (s *Server) publish(r *http.Request, typ, subject string, data any) {
	if err := s.hooks.Publish(r.Context(), typ, subject, data); err != nil {
		s.log.Error("recording a webhook event failed", "type", typ, "error", err)
	}
}

func (s *Server) publishEquipment(r *http.Request, typ string, e store.Equipment) {
	if e.Demo {
		return
	}
	s.publish(r, typ, e.ID, webhooks.EquipmentOf(e))
}

func (s *Server) publishLoan(r *http.Request, typ string, l store.Loan) {
	if l.Demo {
		return
	}
	s.publish(r, typ, l.ID, webhooks.LoanOf(l, s.today()))
}
