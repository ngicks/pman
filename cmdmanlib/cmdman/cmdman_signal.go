package cmdman

import (
	"context"
	"fmt"
	"time"

	"github.com/ngicks/cmdman/common/model"
)

func (s *Service) Signal(ctx context.Context, idOrName string, sig int32) error {
	client, _, err := s.connectMonitorByName(ctx, idOrName)
	if err != nil {
		return err
	}
	defer client.Close()

	if err := client.Signal(ctx, sig); err != nil {
		return fmt.Errorf("signal command %s: %w", idOrName, err)
	}

	s.emitEvent(ctx, model.Event{
		Time: time.Now().UTC(),
		Type: model.EventTypeSignaled,
		ID:   idOrName,
		Attrs: map[string]string{
			"signal": fmt.Sprintf("%d", sig),
		},
	})

	return nil
}
