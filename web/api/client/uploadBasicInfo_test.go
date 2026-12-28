package client

import (
	"bytes"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/komari-monitor/komari/cmd/flags"
	"github.com/komari-monitor/komari/database/dbcore"
	"github.com/komari-monitor/komari/database/models"
	"github.com/komari-monitor/komari/pkg/config"
	v2 "github.com/komari-monitor/komari/protocol/v2"
	"github.com/komari-monitor/komari/utils/geoip"
)

type staticGeoIPProvider struct {
	name string
	iso  string
}

func (p staticGeoIPProvider) Name() string {
	return p.name
}

func (p staticGeoIPProvider) GetGeoInfo(ip net.IP) (*geoip.GeoInfo, error) {
	return &geoip.GeoInfo{ISOCode: p.iso, Name: p.iso}, nil
}

func (p staticGeoIPProvider) UpdateDatabase() error {
	return nil
}

func (p staticGeoIPProvider) Close() error {
	return nil
}

func TestV2BasicInfoFillsRegionFromGeoIP(t *testing.T) {
	flags.DatabaseType = "sqlite"
	flags.DatabaseFile = "file:v2_basic_info_geoip?mode=memory&cache=shared"

	db := dbcore.GetDBInstance()
	if err := config.Set(config.GeoIpEnabledKey, true); err != nil {
		t.Fatalf("enable geoip: %v", err)
	}

	oldProvider := geoip.CurrentProvider
	geoip.CurrentProvider = staticGeoIPProvider{name: t.Name(), iso: "SG"}
	t.Cleanup(func() {
		geoip.CurrentProvider = oldProvider
	})

	clientUUID := "client-v2-geoip"
	now := models.FromTime(time.Now())
	if err := db.Create(&models.Client{
		UUID:      clientUUID,
		Token:     "token-v2-geoip",
		Name:      "client_v2_geoip",
		CreatedAt: now,
		UpdatedAt: now,
	}).Error; err != nil {
		t.Fatalf("create client: %v", err)
	}
	t.Cleanup(func() { db.Delete(&models.Client{}, "uuid = ?", clientUUID) })

	resp := handleV2RPC(clientUUID, v2.Request{
		JSONRPC: v2.Version,
		Method:  v2.MethodAgentBasicInfo,
		Params: map[string]interface{}{
			"info": map[string]interface{}{
				"ipv4": "8.8.8.8",
			},
		},
		ID: "basic-info",
	}, false, "")
	if resp.Error != nil {
		t.Fatalf("v2 basic info failed: %+v", resp.Error)
	}

	var got models.Client
	if err := db.First(&got, "uuid = ?", clientUUID).Error; err != nil {
		t.Fatalf("load client: %v", err)
	}
	want := geoip.GetRegionUnicodeEmoji("SG")
	if got.Region != want {
		t.Fatalf("expected GeoIP region to be saved, got %q", got.Region)
	}
}

func uploadTestBasicInfo(t *testing.T, protocol, token, remote string, info map[string]any) models.Client {
	t.Helper()
	var body any = info
	handler := UploadBasicInfo
	if protocol == "v2" {
		handler = UploadV2RPC
		body = v2.Request{
			JSONRPC: v2.Version,
			Method:  v2.MethodAgentBasicInfo,
			Params:  v2.BasicInfoParams{Info: info},
			ID:      "test",
		}
	}
	payload, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/?token="+token, bytes.NewReader(payload))
	c.Request.RemoteAddr = net.JoinHostPort(remote, "54321")
	handler(c)
	if rec.Code != http.StatusOK {
		t.Fatalf("upload failed: %s", rec.Body)
	}
	var got models.Client
	if err := dbcore.GetDBInstance().First(&got, "token = ?", token).Error; err != nil {
		t.Fatal(err)
	}
	return got
}

func TestBasicInfoIPLifecycle(t *testing.T) {
	flags.DatabaseType = "sqlite"
	flags.DatabaseFile = "file:basic_info_ips?mode=memory&cache=shared"
	db := dbcore.GetDBInstance()
	if err := config.Set(config.GeoIpEnabledKey, true); err != nil {
		t.Fatal(err)
	}
	oldProvider := geoip.CurrentProvider
	geoip.CurrentProvider = staticGeoIPProvider{name: t.Name(), iso: "SG"}
	t.Cleanup(func() { geoip.CurrentProvider = oldProvider })

	for _, protocol := range []string{"v1", "v2"} {
		t.Run(protocol, func(t *testing.T) {
			for _, first := range []struct {
				name, remote, ipv4, ipv6, want4, want6 string
			}{
				{"IPv4", "2001:db8::9", "192.0.2.1", "", "192.0.2.1", ""},
				{"IPv6", "192.0.2.9", "", "2001:db8::1", "", "2001:db8::1"},
				{"dual", "192.0.2.9", "192.0.2.1", "2001:db8::1", "192.0.2.1", "2001:db8::1"},
				{"IPv6-fallback", "2001:db8::9", "", "", "", "2001:db8::9"},
			} {
				t.Run("install-"+first.name, func(t *testing.T) {
					id := "first-" + protocol + "-" + first.name
					if err := db.Create(&models.Client{UUID: id, Token: id}).Error; err != nil {
						t.Fatal(err)
					}
					t.Cleanup(func() { db.Delete(&models.Client{}, "uuid = ?", id) })
					got := uploadTestBasicInfo(t, protocol, id, first.remote, map[string]any{
						"ipv4": first.ipv4, "ipv6": first.ipv6,
					})
					if got.IPv4 != first.want4 || got.IPv6 != first.want6 || got.Region != geoip.GetRegionUnicodeEmoji("SG") {
						t.Fatalf("unexpected first report: %q, %q, %q", got.IPv4, got.IPv6, got.Region)
					}
					// 模拟节点已有地区标记，重装后的空上报不能用反代出口刷新地址和地区。
					if err := db.Model(&got).Update("region", "HK").Error; err != nil {
						t.Fatal(err)
					}
					got = uploadTestBasicInfo(t, protocol, id, "192.0.2.42", map[string]any{"ipv4": "", "ipv6": ""})
					if got.IPv4 != first.want4 || got.IPv6 != first.want6 || got.Region != "HK" {
						t.Fatalf("empty retry changed node: %q, %q, %q", got.IPv4, got.IPv6, got.Region)
					}
				})
			}

			id := "client-ip-" + protocol
			token := "test-" + id
			if err := db.Create(&models.Client{UUID: id, Token: token}).Error; err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { db.Delete(&models.Client{}, "uuid = ?", id) })

			// 同一节点依次经历首次安装、探测失败、恢复和实际换 IP。
			for i, step := range []struct {
				name, remote string
				info         map[string]any
				want4, want6 string
			}{
				{"first report behind local proxy", "127.0.0.1", map[string]any{"ipv4": "", "ipv6": ""}, "", ""},
				{"private proxy", "10.1.1.1", map[string]any{"ipv4": "", "ipv6": ""}, "", ""},
				{"private IPv6 proxy", "fd00::1", map[string]any{"ipv4": "", "ipv6": ""}, "", ""},
				{"first usable source", "192.0.2.1", map[string]any{"ipv4": "", "ipv6": ""}, "192.0.2.1", ""},
				{"no source overwrite on retry", "192.0.2.2", map[string]any{}, "192.0.2.1", ""},
				{"reported IPv4 replaces fallback", "192.0.2.2", map[string]any{"ipv4": " 192.0.2.3 ", "ipv6": ""}, "192.0.2.3", ""},
				{"no invented IPv6", "2001:db8::9", map[string]any{"ipv4": "", "ipv6": ""}, "192.0.2.3", ""},
				{"add IPv6", "192.0.2.2", map[string]any{"ipv4": "", "ipv6": "2001:db8::1"}, "192.0.2.3", "2001:db8::1"},
				{"both failed", "192.0.2.2", map[string]any{"ipv4": "", "ipv6": ""}, "192.0.2.3", "2001:db8::1"},
				{"null and blank", "10.1.1.1", map[string]any{"ipv4": nil, "ipv6": "  "}, "192.0.2.3", "2001:db8::1"},
				{"unspecified addresses", "192.0.2.2", map[string]any{"ipv4": "0.0.0.0", "ipv6": "::"}, "192.0.2.3", "2001:db8::1"},
				{"malformed values", "192.0.2.2", map[string]any{"ipv4": "999.0.0.1", "ipv6": 123}, "192.0.2.3", "2001:db8::1"},
				{"wrong families", "192.0.2.2", map[string]any{"ipv4": "2001:db8::4", "ipv6": "192.0.2.5"}, "192.0.2.3", "2001:db8::1"},
				{"only IPv4 changes", "192.0.2.2", map[string]any{"ipv4": "192.0.2.4", "ipv6": ""}, "192.0.2.4", "2001:db8::1"},
				{"only IPv6 changes", "192.0.2.2", map[string]any{"ipv6": "2001:db8::2"}, "192.0.2.4", "2001:db8::2"},
			} {
				step.info["cpu_cores"] = i + 1
				got := uploadTestBasicInfo(t, protocol, token, step.remote, step.info)
				if got.IPv4 != step.want4 || got.IPv6 != step.want6 || got.CpuCores != i+1 {
					t.Errorf("%s: got (%q, %q, %d cores), want (%q, %q, %d cores)",
						step.name, got.IPv4, got.IPv6, got.CpuCores, step.want4, step.want6, i+1)
				}
			}
		})
	}
}
