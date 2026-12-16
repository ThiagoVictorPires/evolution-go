package whatsmeow_service

import (
	"testing"
	"time"

	instance_model "github.com/evolution-foundation/evolution-go/pkg/instance/model"
)

// Acesso do teste de rotas (pacote externo, por causa do ciclo de imports) ao cenário.
type Harness = harness

func NewHarness(t *testing.T) *Harness { return newHarness(t) }

func (h *harness) Up()          { h.up() }
func (h *harness) UntilOnline() { h.t.Helper(); h.until("voltar", 10*time.Second, h.online(testID)) }
func (h *harness) Dials() int   { return h.wa.Dials() }

// SetDown derruba a rede: o servidor some e a conexão atual cai.
func (h *harness) SetDown(v bool) {
	h.wa.SetDown(v)
	if v {
		h.wa.Drop()
		time.Sleep(300 * time.Millisecond)
	}
}
func (h *harness) Removed() int       { return h.wa.Removed() }
func (h *harness) Alive() int         { return h.wa.Alive() }
func (h *harness) Count(e string) int { return h.out.count(e) }

func (h *harness) Instance() *instance_model.Instance {
	i, err := h.repo.GetInstanceByID(testID)
	if err != nil {
		h.t.Fatal(err)
	}
	return i
}

func (h *harness) Unpaired() {
	h.repo.rows[testID] = instance_model.Instance{Id: testID, Token: "t", Events: "CONNECTION,QRCODE", Webhook: "http://plataforma"}
}

func (h *harness) UpThenDead() {
	h.up()
	h.wa.StreamError("", "replaced")
	h.until("cair", 5*time.Second, func() bool { c := h.client(testID); return c == nil || !c.IsConnected() })
}

func (r *memRepo) Delete(id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.rows, id)
	return nil
}
