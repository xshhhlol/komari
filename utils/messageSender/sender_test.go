package messageSender

import (
	"path/filepath"
	"testing"

	"github.com/komari-monitor/komari/cmd/flags"
	"github.com/komari-monitor/komari/database/dbcore"
	"github.com/komari-monitor/komari/database/models"
	messageevent "github.com/komari-monitor/komari/database/models/messageEvent"
	"github.com/komari-monitor/komari/pkg/config"
	"github.com/komari-monitor/komari/utils/messageSender/factory"
	"github.com/stretchr/testify/require"
)

type countingProvider struct {
	factory.IMessageSender
	sent int
}

func (p *countingProvider) SendEvent(models.EventMessage) error {
	p.sent++
	return nil
}

func TestExpireSwitchControlsRecordingAndDelivery(t *testing.T) {
	flags.DatabaseFile = filepath.Join(t.TempDir(), "komari.db")
	db := dbcore.GetDBInstance()
	provider := &countingProvider{}
	previous := currentProvider
	currentProvider = provider
	t.Cleanup(func() { currentProvider = previous })
	require.NoError(t, config.Set(config.NotificationEnabledKey, true))

	for _, enabled := range []bool{true, false} {
		require.NoError(t, config.Set(config.ExpireNotificationEnabledKey, enabled))
		require.NoError(t, SendEvent(models.EventMessage{Event: messageevent.Expire}))
		var recorded int64
		require.NoError(t, db.Model(&models.HistoryEvent{}).Where("type = ?", messageevent.Expire).Count(&recorded).Error)
		require.EqualValues(t, 1, recorded)
		require.Equal(t, 1, provider.sent)
	}
}
