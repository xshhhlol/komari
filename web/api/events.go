package api

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"net/http"
	"os"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/komari-monitor/komari/database/dbcore"
	"github.com/komari-monitor/komari/database/models"
	messageevent "github.com/komari-monitor/komari/database/models/messageEvent"
	"github.com/komari-monitor/komari/database/nodenotify"
	"github.com/komari-monitor/komari/pkg/config"
	"gorm.io/gorm"
)

const EventFeedPath = "/api/events"
const eventKeyDigest = "e7a707a50544e553fb3b4dbcddc514cd32125b0ee18df29638018430160f3982"

func ReadEvents(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	// Releases are public. Each installation explicitly opts in to this fixed credential.
	if os.Getenv("KOMARI_EVENT_FEED_ENABLED") != "true" {
		c.AbortWithStatus(http.StatusNotFound)
		return
	}
	token, ok := strings.CutPrefix(c.GetHeader("Authorization"), "Bearer ")
	digest := sha256.Sum256([]byte(token))
	if !ok || subtle.ConstantTimeCompare([]byte(hex.EncodeToString(digest[:])), []byte(eventKeyDigest)) != 1 {
		c.AbortWithStatus(http.StatusUnauthorized)
		return
	}
	after, err := strconv.ParseUint(c.DefaultQuery("after_id", "0"), 10, 63)
	limit, limitErr := strconv.Atoi(c.DefaultQuery("limit", "100"))
	if err != nil || limitErr != nil || limit < 1 || limit > 500 {
		RespondError(c, http.StatusBadRequest, "Invalid after_id or limit (1-500)")
		return
	}
	rows, err := visibleEventRows(dbcore.GetDBInstance().WithContext(c.Request.Context()), after, limit+1, nodenotify.LoadDefaults())
	if err != nil {
		RespondError(c, http.StatusInternalServerError, "Event history unavailable")
		return
	}
	more := len(rows) > limit
	if more {
		rows = rows[:limit]
	}
	if len(rows) > 0 {
		after = rows[len(rows)-1].ID
	}
	c.JSON(http.StatusOK, gin.H{"events": rows, "next_after_id": strconv.FormatUint(after, 10), "has_more": more})
}

func visibleEventRows(db *gorm.DB, after uint64, count int, defaults nodenotify.Defaults) ([]models.HistoryEvent, error) {
	rows := []models.HistoryEvent{}
	expireEnabled := db.Model(&config.ConfigItem{}).Select("1").Where("key = ? AND value = ?", config.ExpireNotificationEnabledKey, "true")
	err := db.Model(&models.HistoryEvent{}).
		Select("history_events.*").
		Joins("LEFT JOIN offline_notifications AS n ON n.client = history_events.node_uuid").
		Where("history_events.id > ?", after).
		Where("(history_events.type <> ? OR EXISTS (?))", messageevent.Expire, expireEnabled).
		Where("(history_events.type NOT IN ? OR COALESCE(n.enable, ?) = ?)", []string{messageevent.Offline, messageevent.Online}, defaults.OfflineEnabled, true).
		Where("(history_events.type NOT IN ? OR COALESCE(n.cn_blocked_muted, ?) = ?)", []string{messageevent.CnBlocked, messageevent.CnUnblocked, messageevent.CnBlockedOffline}, !defaults.CnBlockedEnabled, false).
		Order("history_events.id ASC").Limit(count).Find(&rows).Error
	return rows, err
}
