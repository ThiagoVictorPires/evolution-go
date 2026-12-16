package whatsmeow_service

import (
	"time"

	"github.com/patrickmn/go-cache"
	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/store"

	"github.com/evolution-foundation/evolution-go/pkg/config"
	instance_model "github.com/evolution-foundation/evolution-go/pkg/instance/model"
	logger_wrapper "github.com/evolution-foundation/evolution-go/pkg/logger"
	"github.com/evolution-foundation/evolution-go/pkg/passkey/ceremony"
	"github.com/evolution-foundation/evolution-go/pkg/syncmap"
)

type storeDevice = store.Device

func newTestService(repo *memRepo, out *hooks, cfg *config.Config, log *logger_wrapper.LoggerManager) *whatsmeowService {
	return &whatsmeowService{
		instanceRepository: repo, config: cfg, loggerWrapper: log, webhookProducer: out,
		clientPointer: syncmap.New[string, *whatsmeow.Client](), myClientPointer: syncmap.New[string, *MyClient](),
		userInfoCache: cache.New(time.Minute, time.Minute), processedMessages: cache.New(time.Minute, time.Minute),
		passkeyCeremony: ceremony.NewStore(), store: &sharedStore{}, locks: &instanceLocks{},
	}
}

func (h *harness) client(id string) *whatsmeow.Client { return h.svc.clientPointer.Get(id) }
func (h *harness) myClient(id string) *MyClient       { return h.svc.myClientPointer.Get(id) }
func (h *harness) stop(id string)                     { h.svc.StopClient(id, false) }

func (r *memRepo) GetAllWithJid(string) ([]*instance_model.Instance, error) {
	return r.list(func(i instance_model.Instance) bool { return i.Jid != "" })
}

func (h *harness) Parts() (*memRepo, *syncmap.Map[string, *whatsmeow.Client], *whatsmeowService, *config.Config, *logger_wrapper.LoggerManager) {
	return h.repo, h.svc.clientPointer, h.svc, h.svc.config, h.svc.loggerWrapper
}
