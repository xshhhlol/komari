package client

import (
	"net"
	"strings"

	"github.com/komari-monitor/komari/database/clients"
	"github.com/komari-monitor/komari/pkg/config"
	"github.com/komari-monitor/komari/utils/geoip"

	"github.com/gin-gonic/gin"
)

func clientIPField(ip net.IP) string {
	if !ip.IsGlobalUnicast() {
		return ""
	}
	if ip.To4() != nil {
		return "ipv4"
	}
	return "ipv6"
}

func saveClientBasicInfo(info map[string]interface{}, uuid string, fallbackIP string) error {
	info["uuid"] = uuid
	// 探针无法探测某一协议族时会上报空字符串。将该列移出本次更新，
	// 让另一个协议族和其余基础信息仍能独立更新。
	for _, key := range []string{"ipv4", "ipv6"} {
		raw, _ := info[key].(string)
		value := strings.TrimSpace(raw)
		if clientIPField(net.ParseIP(value)) != key {
			delete(info, key)
			continue
		}
		info[key] = value
	}

	fromConnection := applyFallbackClientIP(info, fallbackIP)
	appendClientRegionFromGeoIP(info)
	return clients.SaveClientInfo(info, fromConnection)
}

func applyFallbackClientIP(info map[string]interface{}, fallbackIP string) bool {
	if info["ipv4"] != nil || info["ipv6"] != nil {
		return false
	}
	// 首次安装时才可用请求来源兜底，不能将本机或内网反代地址当成节点公网 IP。
	ip := net.ParseIP(fallbackIP)
	key := clientIPField(ip)
	if key == "" || ip.IsPrivate() {
		return false
	}
	info[key] = ip.String()
	return true
}

func appendClientRegionFromGeoIP(info map[string]interface{}) {
	cfg, err := config.GetAs[bool](config.GeoIpEnabledKey)
	if err != nil || !cfg {
		return
	}

	for _, key := range []string{"ipv4", "ipv6"} {
		ipStr, ok := info[key].(string)
		if !ok || ipStr == "" {
			continue
		}
		ip := net.ParseIP(ipStr)
		if ip == nil {
			continue
		}
		record, _ := geoip.GetGeoInfo(ip)
		if record == nil {
			continue
		}
		region := geoip.GetRegionUnicodeEmoji(record.ISOCode)
		if region == "" {
			continue
		}
		info["region"] = region
		return
	}
}

func UploadBasicInfo(c *gin.Context) {
	var cbi = map[string]interface{}{}
	if err := c.ShouldBindJSON(&cbi); err != nil {
		c.JSON(400, gin.H{"status": "error", "error": "Invalid or missing data"})
		return
	}

	token := c.Query("token")
	uuid, err := clients.GetClientUUIDByToken(token)
	if uuid == "" || err != nil {
		c.JSON(400, gin.H{"status": "error", "error": "Invalid token"})
		return
	}

	if err := ingestBasicInfo(uuid, cbi, c.ClientIP()); err != nil {
		c.JSON(500, gin.H{"status": "error", "error": err})
		return
	}

	c.JSON(200, gin.H{"status": "success"})
}
