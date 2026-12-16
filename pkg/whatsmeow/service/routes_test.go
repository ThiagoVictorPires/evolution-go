package whatsmeow_service_test

import (
	instance_service "github.com/evolution-foundation/evolution-go/pkg/instance/service"
	. "github.com/evolution-foundation/evolution-go/pkg/whatsmeow/service"
)

func Routes(h *Harness) instance_service.InstanceService {
	repo, clients, svc, cfg, log := h.Parts()
	return instance_service.NewInstanceService(repo, clients, svc, cfg, log)
}
