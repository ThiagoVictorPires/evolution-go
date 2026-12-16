package whatsmeow_service

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/store"

	instance_model "github.com/evolution-foundation/evolution-go/pkg/instance/model"
	"github.com/evolution-foundation/evolution-go/pkg/utils"
)

// Ciclo de vida da conexão de cada instância (fork Komand).
//
// Quem religa depois de uma queda é a própria whatsmeow (EnableAutoReconnect):
// mesmo cliente, espera crescente, até conseguir. Antes, cada queda destruía o
// cliente e criava outro, com uma única tentativa: se ela falhasse, a instância
// ficava morta, e pedidos simultâneos abriam várias conexões do mesmo aparelho,
// que o WhatsApp derruba ("replaced").

// newClient é trocado nos testes para apontar para o servidor de mentira.
var newClient = whatsmeow.NewClient

// downGrace é quanto a queda precisa durar para a plataforma ser avisada. A
// maioria volta em instantes, e o aviso de queda podia chegar depois do de volta.
const downGrace = 5 * time.Second

// instanceLocks garante um liga/desliga por vez em cada instância.
type instanceLocks struct{ m sync.Map }

// lock devolve a função de soltar, que pode ser chamada mais de uma vez.
func (l *instanceLocks) lock(instanceID string) func() {
	v, _ := l.m.LoadOrStore(instanceID, &sync.Mutex{})
	mu := v.(*sync.Mutex)
	mu.Lock()
	var once sync.Once
	return func() { once.Do(mu.Unlock) }
}

// stop pede ao StartClient deste cliente que encerre e espera ele sair.
// logout=true também grava a saída e avisa a plataforma.
func (mycli *MyClient) stop(logout bool) {
	select {
	case mycli.kill <- logout:
		<-mycli.done
	case <-mycli.done:
	}
}

func (mycli *MyClient) stopped() bool {
	select {
	case <-mycli.done:
		return true
	default:
		return false
	}
}

// release tira o cliente de circulação. Só apaga o que ainda for dele: outro
// cliente pode já ter assumido a instância.
func (mycli *MyClient) release() {
	mycli.WAClient.Disconnect()
	mycli.clientPointer.CompareAndDelete(mycli.userID, mycli.WAClient)
	mycli.myClientPointer.CompareAndDelete(mycli.userID, mycli)
	close(mycli.done)
}

// notifyIfStillDown avisa a plataforma da queda, se ela durar.
func (mycli *MyClient) notifyIfStillDown() {
	select {
	case <-mycli.done:
		return
	case <-time.After(downGrace):
	}
	if mycli.WAClient.IsConnected() {
		return
	}
	values, err := json.Marshal(map[string]interface{}{
		"event":         "Disconnected",
		"data":          map[string]interface{}{},
		"instanceToken": mycli.token,
		"instanceId":    mycli.userID,
		"instanceName":  mycli.Instance.Name,
	})
	if err != nil {
		return
	}
	mycli.service.CallWebhook(mycli.Instance, strings.ToLower(mycli.userID+".Disconnected"), values)
	if mycli.config.AmqpGlobalEnabled || mycli.config.NatsGlobalEnabled {
		mycli.service.SendToGlobalQueues("Disconnected", values, mycli.userID)
	}
}

// StopClient encerra a conexão da instância, se houver.
func (w whatsmeowService) StopClient(instanceId string, logout bool) {
	unlock := w.locks.lock(instanceId)
	defer unlock()
	if mycli := w.myClientPointer.Get(instanceId); mycli != nil {
		mycli.stop(logout)
	}
}

// ReconnectClient derruba e sobe a instância. Se ela estava caída e voltou
// enquanto esperávamos a vez (outro pedido, ou a própria whatsmeow), não mexe.
func (w whatsmeowService) ReconnectClient(instanceId string) error {
	log := w.loggerWrapper.GetLogger(instanceId)
	seen := w.clientPointer.Get(instanceId)
	wasUp := seen != nil && seen.IsConnected()

	unlock := w.locks.lock(instanceId)
	current := w.clientPointer.Get(instanceId)
	if current != nil && current.IsConnected() && !(wasUp && current == seen) {
		unlock()
		log.LogInfo("[%s] Already back online, skipping reconnection", instanceId)
		return nil
	}
	log.LogInfo("[%s] Restarting client", instanceId)
	if mycli := w.myClientPointer.Get(instanceId); mycli != nil {
		mycli.stop(false)
	}
	unlock()

	return w.StartInstance(instanceId)
}

// device busca o aparelho pareado da instância; nil se não houver. O jid fica no
// cadastro mesmo depois de removerem o aparelho, então quem decide é o banco do
// whatsmeow.
func (w whatsmeowService) device(instance *instance_model.Instance) (*store.Device, error) {
	jid, ok := utils.ParseJID(instance.Jid)
	if instance.Jid == "" || !ok {
		return nil, nil
	}
	container, err := w.getContainer()
	if err != nil {
		return nil, err
	}
	device, err := container.GetDevice(context.Background(), jid)
	if err != nil {
		return nil, fmt.Errorf("failed to read device: %w", err)
	}
	return device, nil
}

// IsPaired diz se a instância ainda tem um aparelho pareado.
func (w whatsmeowService) IsPaired(instance *instance_model.Instance) (bool, error) {
	device, err := w.device(instance)
	return device != nil, err
}

// ForgetDevice apaga o aparelho daqui (o WhatsApp não é avisado).
func (w whatsmeowService) ForgetDevice(instance *instance_model.Instance) error {
	device, err := w.device(instance)
	if err != nil || device == nil {
		return err
	}
	return device.Delete(context.Background())
}
