package api

import (
	"testing"

	"github.com/komari-monitor/komari/database/models"
	"github.com/komari-monitor/komari/database/nodenotify"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestVisibleEventRows(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&models.Client{}, &models.OfflineNotification{}, &models.HistoryEvent{}))
	require.NoError(t, db.Create(&models.OfflineNotification{Client: "a", Enable: true, CnBlockedMuted: true}).Error)
	for _, uuid := range []string{"a", "b"} {
		for _, kind := range []string{"Offline", "CnBlocked", "Online", "CnUnblocked", "CnBlockedOffline", "Traffic"} {
			require.NoError(t, db.Create(&models.HistoryEvent{Type: kind, Node: &models.EventNode{UUID: uuid}}).Error)
		}
	}
	require.NoError(t, db.Create(&models.HistoryEvent{Type: "Login"}).Error)

	pageIDs := func(after uint64, count int) []uint64 {
		t.Helper()
		rows, err := visibleEventRows(db, after, count, nodenotify.BuiltinDefaults)
		require.NoError(t, err)
		ids := []uint64{}
		for _, row := range rows {
			ids = append(ids, row.ID)
		}
		return ids
	}
	require.Equal(t, []uint64{1, 3, 6}, pageIDs(0, 3))
	require.Equal(t, []uint64{8, 10, 11, 12, 13}, pageIDs(6, 10))
	require.NoError(t, db.Model(&models.OfflineNotification{}).Where("client = ?", "a").Update("enable", false).Error)
	require.Equal(t, []uint64{6}, pageIDs(0, 1))
}
