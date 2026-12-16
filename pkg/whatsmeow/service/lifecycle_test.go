package whatsmeow_service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"go.mau.fi/whatsmeow"
	waBinary "go.mau.fi/whatsmeow/binary"
	"go.mau.fi/whatsmeow/store/sqlstore"
	waLog "go.mau.fi/whatsmeow/util/log"
	_ "modernc.org/sqlite"

	"github.com/evolution-foundation/evolution-go/pkg/config"
	producer_interfaces "github.com/evolution-foundation/evolution-go/pkg/events/interfaces"
	instance_model "github.com/evolution-foundation/evolution-go/pkg/instance/model"
	instance_repository "github.com/evolution-foundation/evolution-go/pkg/instance/repository"
	logger_wrapper "github.com/evolution-foundation/evolution-go/pkg/logger"
	"github.com/evolution-foundation/evolution-go/pkg/whatsmeow/fakewa"
)

const testID = "inst-1"

// memRepo é o cadastro de instâncias em memória (o resto da interface não é usado aqui).
type memRepo struct {
	instance_repository.InstanceRepository
	mu   sync.Mutex
	rows map[string]instance_model.Instance
}

func (r *memRepo) GetInstanceByID(id string) (*instance_model.Instance, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	row, ok := r.rows[id]
	if !ok {
		return nil, errors.New("not found")
	}
	return &row, nil
}

func (r *memRepo) change(id string, f func(*instance_model.Instance)) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	row := r.rows[id]
	f(&row)
	r.rows[id] = row
	return nil
}

func (r *memRepo) Update(i *instance_model.Instance) error {
	return r.change(i.Id, func(row *instance_model.Instance) { *row = *i })
}
func (r *memRepo) UpdateConnected(id string, ok bool, reason string) error {
	return r.change(id, func(row *instance_model.Instance) { row.Connected, row.DisconnectReason = ok, reason })
}
func (r *memRepo) UpdateQrcode(id, qr string) error {
	return r.change(id, func(row *instance_model.Instance) { row.Qrcode = qr })
}

func (r *memRepo) list(keep func(instance_model.Instance) bool) (out []*instance_model.Instance, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, row := range r.rows {
		if keep(row) {
			out = append(out, &row)
		}
	}
	return
}

// hooks guarda os avisos que iriam para a plataforma.
type hooks struct {
	mu   sync.Mutex
	list []map[string]any
}

func (h *hooks) CreateGlobalQueues() error { return nil }
func (h *hooks) Produce(_ string, payload []byte, _, _ string) error {
	var m map[string]any
	_ = json.Unmarshal(payload, &m)
	h.mu.Lock()
	defer h.mu.Unlock()
	h.list = append(h.list, m)
	return nil
}

func (h *hooks) count(event string) (n int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, m := range h.list {
		if m["event"] == event {
			n++
		}
	}
	return
}

type harness struct {
	t    *testing.T
	wa   *fakewa.Server
	repo *memRepo
	out  *hooks
	svc  *whatsmeowService
	box  *sqlstore.Container
}

func newHarness(t *testing.T) *harness {
	dir := t.TempDir()
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(filepath.Join(dir, "wa.db"))+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	box := sqlstore.NewWithDB(db, "sqlite", nil)
	if err := box.Upgrade(context.Background()); err != nil {
		t.Fatal(err)
	}
	h := &harness{t: t, wa: fakewa.New(t), repo: &memRepo{rows: map[string]instance_model.Instance{}}, out: &hooks{}, box: box}
	cfg := &config.Config{LogDirectory: dir, WaDebug: "ERROR", WhatsappVersionMajor: 2, WhatsappVersionMinor: 3000, WhatsappVersionPatch: 1}
	h.svc = newTestService(h.repo, h.out, cfg, logger_wrapper.NewLoggerManager(cfg))
	h.svc.store.container = box

	original := newClient
	newClient = func(d *storeDevice, l waLog.Logger) *whatsmeow.Client {
		cli := original(d, l)
		h.wa.Connect(cli)
		return cli
	}
	t.Cleanup(func() {
		all, _ := h.repo.list(func(instance_model.Instance) bool { return true })
		for _, row := range all {
			h.stop(row.Id)
		}
		time.Sleep(200 * time.Millisecond)
		newClient = original
		db.Close()
	})
	return h
}

// pair cadastra uma instância já pareada.
func (h *harness) pair(id, number string, connected bool) {
	device := h.box.NewDevice()
	jid := fakewa.Pair(device, number, 5)
	if err := device.Save(context.Background()); err != nil {
		h.t.Fatal(err)
	}
	h.repo.rows[id] = instance_model.Instance{Id: id, Name: id, Token: "t-" + id, Jid: jid.String(),
		Connected: connected, Events: "CONNECTION,QRCODE", Webhook: "http://plataforma"}
}

func (h *harness) start(id string) {
	if err := h.svc.StartInstance(id); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) until(what string, limit time.Duration, ok func() bool) {
	h.t.Helper()
	for end := time.Now().Add(limit); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if ok() {
			return
		}
	}
	h.t.Fatalf("esperei %v e não aconteceu: %s (vivas=%d logins=%d conflitos=%d tentativas=%d)",
		limit, what, h.wa.Alive(), h.wa.Logins(), h.wa.Conflicts(), h.wa.Dials())
}

func (h *harness) online(id string) func() bool {
	return func() bool {
		c := h.client(id)
		return c != nil && c.IsConnected() && c.IsLoggedIn() && h.wa.Alive() == 1 && h.out.count("Connected") > 0
	}
}

func (h *harness) up() {
	h.t.Helper()
	h.pair(testID, "5500000000001", true)
	h.start(testID)
	h.until("primeira conexão", 10*time.Second, h.online(testID))
}

// A queda curta é a mais comum: volta sozinha e a plataforma nem fica sabendo.
func TestQuedaCurtaVoltaSemAvisar(t *testing.T) {
	h := newHarness(t)
	h.up()
	h.wa.Drop()
	h.until("voltar", 8*time.Second, func() bool { return h.wa.Logins() == 2 && h.online(testID)() })
	time.Sleep(6 * time.Second)
	if n := h.out.count("Disconnected"); n != 0 {
		t.Fatalf("mandou %d avisos de queda para uma queda de instantes", n)
	}
	if h.wa.Alive() != 1 || h.wa.Conflicts() != 0 {
		t.Fatalf("vivas=%d conflitos=%d", h.wa.Alive(), h.wa.Conflicts())
	}
}

// Rede fora por mais tempo que uma tentativa: continua tentando até voltar.
func TestQuedaLongaContinuaTentando(t *testing.T) {
	h := newHarness(t)
	h.up()
	h.wa.SetDown(true)
	h.wa.Drop()
	h.until("avisar a queda uma vez", 12*time.Second, func() bool { return h.out.count("Disconnected") == 1 })
	h.until("tentar várias vezes", 20*time.Second, func() bool { return h.wa.Dials() >= 4 })
	h.wa.SetDown(false)
	h.until("voltar sozinha", 25*time.Second, h.online(testID))
	h.until("avisar que voltou", 3*time.Second, func() bool { return h.out.count("Connected") == 2 })
}

// Servidor fora do ar justo na hora de ligar (reinício da máquina, por exemplo).
func TestLigaMesmoComRedeForaNoInicio(t *testing.T) {
	h := newHarness(t)
	h.wa.SetDown(true)
	h.pair(testID, "5500000000001", true)
	h.start(testID)
	h.until("primeira tentativa", 5*time.Second, func() bool { return h.wa.Dials() >= 1 })
	h.wa.SetDown(false)
	h.until("conectar quando a rede volta", 15*time.Second, h.online(testID))
}

// "Conectado em outro lugar": fica parada, mas o reconectar tem de ressuscitar.
func TestReconectarRessuscitaClienteMorto(t *testing.T) {
	h := newHarness(t)
	h.up()
	h.wa.StreamError("", "replaced")
	h.until("cair", 5*time.Second, func() bool { c := h.client(testID); return c == nil || !c.IsConnected() })
	if err := h.svc.ReconnectClient(testID); err != nil {
		t.Fatal(err)
	}
	h.until("voltar", 10*time.Second, h.online(testID))
}

// O aviso chega colado no fechamento: precisa ser lido antes de religar, senão a
// instância disputa a sessão com quem a substituiu, ou o aviso antigo derruba a nova.
func TestAvisoColadoNoFechamentoNaoSePerde(t *testing.T) {
	h := newHarness(t)
	h.up()
	for i := 0; i < 15; i++ {
		dials := h.wa.Dials()
		h.wa.StreamErrorAfter("", "replaced", 0)
		time.Sleep(700 * time.Millisecond)
		if h.wa.Dials() != dials {
			t.Fatalf("volta %d: religou sozinha depois de ser substituída", i+1)
		}
		if err := h.svc.ReconnectClient(testID); err != nil {
			t.Fatal(err)
		}
		h.until("voltar a pedido", 10*time.Second, h.online(testID))
	}
}

// Várias mensagens na fila durante uma queda pedem reconexão ao mesmo tempo.
func TestReconexoesSimultaneasNaoBrigam(t *testing.T) {
	h := newHarness(t)
	h.up()
	h.wa.StreamError("", "replaced")
	h.until("cair", 5*time.Second, func() bool { c := h.client(testID); return c == nil || !c.IsConnected() })
	before := h.wa.Logins()
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); _ = h.svc.ReconnectClient(testID) }()
	}
	wg.Wait()
	h.until("voltar", 10*time.Second, h.online(testID))
	time.Sleep(3 * time.Second)
	if h.wa.Conflicts() != 0 || h.wa.Alive() != 1 || h.wa.Logins()-before != 1 {
		t.Fatalf("10 pedidos deviam virar 1 conexão: novos logins=%d vivas=%d conflitos=%d", h.wa.Logins()-before, h.wa.Alive(), h.wa.Conflicts())
	}
}

func TestLigarVariasVezesAbreUmaConexao(t *testing.T) {
	h := newHarness(t)
	h.pair(testID, "5500000000001", true)
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); _ = h.svc.StartInstance(testID) }()
	}
	wg.Wait()
	h.until("conectar", 10*time.Second, h.online(testID))
	time.Sleep(2 * time.Second)
	if h.wa.Logins() != 1 || h.wa.Conflicts() != 0 {
		t.Fatalf("logins=%d conflitos=%d", h.wa.Logins(), h.wa.Conflicts())
	}
}

// Aparelho removido no celular: avisa uma vez, com o código, e para de verdade.
func TestAparelhoRemovidoParaDeVez(t *testing.T) {
	h := newHarness(t)
	h.up()
	h.wa.StreamError("401", "device_removed")
	h.until("avisar", 5*time.Second, func() bool { return h.out.count("LoggedOut") > 0 })
	dials := h.wa.Dials()
	time.Sleep(4 * time.Second)
	if h.wa.Dials() != dials {
		t.Fatalf("seguiu tentando conectar (%d tentativas) com o aparelho removido", h.wa.Dials()-dials)
	}
	if n := h.out.count("LoggedOut"); n != 1 {
		t.Fatalf("mandou %d avisos de saída", n)
	}
	h.out.mu.Lock()
	defer h.out.mu.Unlock()
	for _, m := range h.out.list {
		if m["event"] == "LoggedOut" && m["data"].(map[string]any)["Reason"] == nil {
			t.Fatal("aviso de saída sem o código do WhatsApp")
		}
	}
}

// Ao reiniciar o servidor, sobe quem está pareado mesmo que estivesse caído, e
// não sobe quem já foi removido do WhatsApp.
func TestInicioReligaPareadosQueEstavamCaidos(t *testing.T) {
	h := newHarness(t)
	h.pair(testID, "5500000000001", false)
	h.repo.rows["removida"] = instance_model.Instance{Id: "removida", Token: "t2", Jid: "5500000000002:7@s.whatsapp.net", Connected: true, Events: "CONNECTION,QRCODE"}
	h.repo.rows["nova"] = instance_model.Instance{Id: "nova", Token: "t3", Events: "CONNECTION,QRCODE"}
	h.svc.ConnectOnStartup("")
	h.until("religar a que estava caída", 10*time.Second, h.online(testID))
	if h.client("removida") != nil || h.client("nova") != nil {
		t.Fatal("subiu instância sem aparelho pareado (ficaria gerando QR sem ninguém olhando)")
	}
}

// Logo depois de ler o QR o WhatsApp manda reconectar (515). Se essa reconexão
// falhar, o número recém-pareado não pode ficar parado.
func TestFalhaNaReconexaoDepoisDoQr(t *testing.T) {
	h := newHarness(t)
	h.up()
	h.wa.SetDown(true)
	h.wa.StreamError("515", "none")
	h.until("falhar ao reconectar", 5*time.Second, func() bool { return h.wa.Dials() >= 2 })
	h.wa.SetDown(false)
	h.until("voltar sozinha", 10*time.Second, h.online(testID))
}

// Conexão aberta mas muda: sem resposta aos pings, tem de refazer.
func TestServidorMudoForcaReconexao(t *testing.T) {
	a, b, c, d := whatsmeow.KeepAliveResponseDeadline, whatsmeow.KeepAliveIntervalMin, whatsmeow.KeepAliveIntervalMax, whatsmeow.KeepAliveMaxFailTime
	whatsmeow.KeepAliveResponseDeadline, whatsmeow.KeepAliveIntervalMin, whatsmeow.KeepAliveIntervalMax, whatsmeow.KeepAliveMaxFailTime =
		300*time.Millisecond, 200*time.Millisecond, 300*time.Millisecond, time.Second
	t.Cleanup(func() {
		whatsmeow.KeepAliveResponseDeadline, whatsmeow.KeepAliveIntervalMin, whatsmeow.KeepAliveIntervalMax, whatsmeow.KeepAliveMaxFailTime = a, b, c, d
	})
	h := newHarness(t) // depois do Cleanup acima: ele só pode rodar com os clientes já parados
	h.up()
	h.wa.SetMute(true)
	h.until("derrubar a conexão muda e refazer", 10*time.Second, func() bool { return h.wa.Logins() >= 2 })
	h.wa.SetMute(false)
	h.until("voltar", 10*time.Second, h.online(testID))
}

// Servidor que derruba logo depois do login: não pode virar metralhadora de login.
func TestQuedaEmLoopEspaca(t *testing.T) {
	h := newHarness(t)
	h.wa.SetDropFast(true)
	h.pair(testID, "5500000000001", true)
	h.start(testID)
	time.Sleep(10 * time.Second)
	if n := h.wa.Logins(); n < 2 || n > 5 {
		t.Fatalf("%d logins em 10 s (esperado de 2 a 5)", n)
	}
}

func TestPararInterrompeAsTentativas(t *testing.T) {
	h := newHarness(t)
	h.up()
	h.wa.SetDown(true)
	h.wa.Drop()
	h.until("tentar voltar", 10*time.Second, func() bool { return h.wa.Dials() >= 2 })
	h.stop(testID)
	time.Sleep(200 * time.Millisecond)
	h.wa.SetDown(false)
	dials := h.wa.Dials()
	time.Sleep(6 * time.Second)
	if h.wa.Dials() != dials || h.wa.Alive() != 0 {
		t.Fatalf("parada e ainda tentou %d vezes (vivas=%d)", h.wa.Dials()-dials, h.wa.Alive())
	}
}

// O QR acabou sem ninguém ler: desliga e não recomeça sozinha.
func TestQrEsgotadoNaoRecomeca(t *testing.T) {
	h := newHarness(t)
	h.repo.rows[testID] = instance_model.Instance{Id: testID, Token: "t", Events: "CONNECTION,QRCODE", Webhook: "http://plataforma"}
	h.start(testID)
	h.until("gerar o QR", 10*time.Second, func() bool { return h.out.count("QRCode") > 0 })
	h.myClient(testID).teardownQR("", false)
	h.until("avisar o fim do QR", 5*time.Second, func() bool { return h.out.count("QRTimeout") == 1 })
	dials := h.wa.Dials()
	time.Sleep(3 * time.Second)
	if h.wa.Dials() != dials {
		t.Fatal("recomeçou o QR sozinha")
	}
	h.start(testID)
	h.until("gerar outro quando pedem", 10*time.Second, func() bool { return h.wa.Dials() > dials && h.out.count("QRCode") > 1 })
}

var _ producer_interfaces.Producer = (*hooks)(nil)

// O WhatsApp avisa quando limita o número para iniciar conversas novas (as
// mensagens são aceitas e nunca entregues) e até quando. A plataforma precisa saber.
func TestLimiteDeConversasNovasAvisaAPlataforma(t *testing.T) {
	h := newHarness(t)
	h.up()
	h.wa.Notify("mex", waBinary.Node{Tag: "update", Attrs: waBinary.Attrs{"op_name": "NotificationUserReachoutTimelockUpdate"},
		Content: []byte(`{"data":{"xwa2_notify_account_reachout_timelock":{"enforcement_type":"RESTRICT_ALL_COMPANIONS","is_active":true,"time_enforcement_ends":"1797984000"}}}`)})
	h.until("avisar o limite", 5*time.Second, func() bool { return h.out.count("ReachoutTimelock") == 1 })
	if !h.online(testID)() {
		t.Fatal("o limite não derruba a conexão")
	}
	h.out.mu.Lock()
	defer h.out.mu.Unlock()
	for _, m := range h.out.list {
		if m["event"] != "ReachoutTimelock" {
			continue
		}
		data := m["data"].(map[string]any)
		if data["active"] != true || data["type"] != "RESTRICT_ALL_COMPANIONS" || data["endsAt"] != float64(1797984000) {
			t.Fatalf("aviso incompleto: %v", data)
		}
	}
}
