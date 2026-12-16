package whatsmeow_service_test

import (
	"testing"
	"time"

	instance_service "github.com/evolution-foundation/evolution-go/pkg/instance/service"
	. "github.com/evolution-foundation/evolution-go/pkg/whatsmeow/service"
)

// As rotas que a plataforma usa, com o número caído ("conectado em outro lugar").

func TestRotaReconectarComNumeroCaido(t *testing.T) {
	h := NewHarness(t)
	h.UpThenDead()
	if err := Routes(h).Reconnect(h.Instance()); err != nil {
		t.Fatalf("recusou justamente quando caiu: %v", err)
	}
	h.UntilOnline()
}

func TestRotaConectarComNumeroCaido(t *testing.T) {
	h := NewHarness(t)
	h.UpThenDead()
	if _, _, _, err := Routes(h).Connect(&instance_service.ConnectStruct{WebhookUrl: "http://plataforma", Subscribe: []string{"CONNECTION", "QRCODE"}}, h.Instance()); err != nil {
		t.Fatal(err)
	}
	h.UntilOnline()
}

func TestRotaReconectarSemAparelhoNaoAbreQr(t *testing.T) {
	h := NewHarness(t)
	h.Unpaired()
	if err := Routes(h).Reconnect(h.Instance()); err == nil {
		t.Fatal("aceitou reconectar um número que nunca leu o QR")
	}
	time.Sleep(time.Second)
	if h.Dials() != 0 {
		t.Fatal("abriu conexão para gerar QR sem ninguém olhando")
	}
}

func TestRotaSairAvisaUmaVezENaoVolta(t *testing.T) {
	h := NewHarness(t)
	h.Up()
	if _, err := Routes(h).Logout(h.Instance()); err != nil {
		t.Fatal(err)
	}
	dials := h.Dials()
	time.Sleep(3 * time.Second)
	if h.Count("LoggedOut") != 1 || h.Dials() != dials || h.Alive() != 0 {
		t.Fatalf("avisos=%d novas tentativas=%d vivas=%d", h.Count("LoggedOut"), h.Dials()-dials, h.Alive())
	}
	if err := Routes(h).Reconnect(h.Instance()); err == nil {
		t.Fatal("reconectou um número que saiu")
	}
}

func TestRotaApagarNaoDeixaConexao(t *testing.T) {
	h := NewHarness(t)
	h.Up()
	if err := Routes(h).Delete(h.Instance().Id); err != nil {
		t.Fatal(err)
	}
	dials := h.Dials()
	time.Sleep(3 * time.Second)
	if h.Alive() != 0 || h.Dials() != dials {
		t.Fatalf("vivas=%d novas tentativas=%d", h.Alive(), h.Dials()-dials)
	}
}

// Desconectar com o número caído tem de valer: sem isto ele religaria sozinho
// quando a rede voltasse, contra a vontade do dono.
func TestRotaSairComRedeForaNaoVoltaDepois(t *testing.T) {
	h := NewHarness(t)
	h.Up()
	h.SetDown(true)
	if _, err := Routes(h).Logout(h.Instance()); err != nil {
		t.Fatalf("recusou a saída: %v", err)
	}
	h.SetDown(false)
	dials := h.Dials()
	time.Sleep(6 * time.Second)
	if h.Dials() != dials || h.Alive() != 0 {
		t.Fatalf("voltou sozinha depois de o dono desconectar (tentativas=%d)", h.Dials()-dials)
	}
	if err := Routes(h).Reconnect(h.Instance()); err == nil {
		t.Fatal("ainda aceita reconectar")
	}
}

// Caído por um instante: religa, sai direito e some da lista de aparelhos do celular.
func TestRotaSairComNumeroCaidoAvisaOWhatsApp(t *testing.T) {
	h := NewHarness(t)
	h.UpThenDead()
	if _, err := Routes(h).Logout(h.Instance()); err != nil {
		t.Fatal(err)
	}
	if h.Removed() != 1 || h.Count("LoggedOut") != 1 || h.Alive() != 0 {
		t.Fatalf("removidos=%d avisos=%d vivas=%d", h.Removed(), h.Count("LoggedOut"), h.Alive())
	}
}
