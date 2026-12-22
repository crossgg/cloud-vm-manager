package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/crossgg/cloud-vm-manager/internal/config"
	"github.com/crossgg/cloud-vm-manager/internal/terminal"
	"github.com/gin-gonic/gin"
	"golang.org/x/crypto/bcrypt"
)

func TestSSHSettingsRequiresPasswordWhenRelaxingAndBlocksCustomProfiles(t *testing.T) {
	gin.SetMode(gin.TestMode)
	tmpDir := t.TempDir()
	oldWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(tmpDir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(oldWD) })

	confPath := filepath.Join(tmpDir, "config.conf")

	hash, err := bcrypt.GenerateFromPassword([]byte("admin-pass-123"), 4)
	if err != nil {
		t.Fatalf("bcrypt: %v", err)
	}
	initialConf := strings.Join([]string{
		"auth=begin",
		"[main]",
		"enabled=true",
		"username=admin",
		"password_hash=" + string(hash),
		"session_secret=12345678901234567890123456789012",
		"session_hours=12",
		"cookie_secure=false",
		"auth=end",
		"",
	}, "\n")
	if err := os.WriteFile(confPath, []byte(initialConf), 0600); err != nil {
		t.Fatalf("write config: %v", err)
	}

	cfg, loadedPath, err := config.LoadConfigWithPath()
	if err != nil {
		t.Fatalf("LoadConfigWithPath: %v", err)
	}
	if err := InitRuntime(cfg, loadedPath, nil); err != nil {
		t.Fatalf("InitRuntime: %v", err)
	}

	r := SetupRouter(nil)

	// 1. Custom profile save is blocked (403) while AllowCustomTargets is false.
	customBody, _ := json.Marshal(map[string]interface{}{
		"kind": "custom", "host": "1.1.1.1", "port": 22, "username": "root",
	})
	w := httptest.NewRecorder()
	req, _ := http.NewRequest(http.MethodPost, "/api/terminal/profiles", bytes.NewReader(customBody))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when custom targets disabled, got %d: %s", w.Code, w.Body.String())
	}

	// 2. Enabling AllowCustomTargets without current password is rejected (403).
	badEnable, _ := json.Marshal(map[string]interface{}{
		"allow_custom_targets": true,
		"current_password":     "wrong-pass",
	})
	w2 := httptest.NewRecorder()
	req2, _ := http.NewRequest(http.MethodPost, "/api/settings/ssh", bytes.NewReader(badEnable))
	req2.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w2, req2)
	if w2.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when password wrong, got %d: %s", w2.Code, w2.Body.String())
	}

	// 3. Enabling AllowCustomTargets with valid current password succeeds and persists.
	goodEnable, _ := json.Marshal(map[string]interface{}{
		"allow_custom_targets":  true,
		"allow_private_targets": false,
		"current_password":      "admin-pass-123",
	})
	w3 := httptest.NewRecorder()
	req3, _ := http.NewRequest(http.MethodPost, "/api/settings/ssh", bytes.NewReader(goodEnable))
	req3.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w3, req3)
	if w3.Code != http.StatusOK {
		t.Fatalf("expected 200 when password valid, got %d: %s", w3.Code, w3.Body.String())
	}
	if !currentSSHConfig().AllowCustomTargets || currentSSHConfig().AllowPrivateTargets {
		t.Fatalf("unexpected ssh config after enable: %+v", currentSSHConfig())
	}

	// 4. Custom profile save now succeeds and key vault never leaks plaintext.
	w4 := httptest.NewRecorder()
	req4, _ := http.NewRequest(http.MethodPost, "/api/terminal/profiles", bytes.NewReader(customBody))
	req4.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w4, req4)
	if w4.Code != http.StatusOK {
		t.Fatalf("expected 200 saving custom profile after enabling, got %d: %s", w4.Code, w4.Body.String())
	}

	pair, _ := terminal.GenerateEphemeralRSAKey()
	keyBody, _ := json.Marshal(map[string]interface{}{
		"name":        "shared-key",
		"private_key": pair.PrivatePEM,
	})
	w5 := httptest.NewRecorder()
	req5, _ := http.NewRequest(http.MethodPost, "/api/terminal/keys", bytes.NewReader(keyBody))
	req5.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w5, req5)
	if w5.Code != http.StatusOK || strings.Contains(w5.Body.String(), "BEGIN RSA PRIVATE KEY") {
		t.Fatalf("unexpected save key response %d: %s", w5.Code, w5.Body.String())
	}

	// 5. Disabling AllowCustomTargets does not require password and resets AllowPrivateTargets.
	disableBody, _ := json.Marshal(map[string]interface{}{
		"allow_custom_targets":  false,
		"allow_private_targets": true,
	})
	w6 := httptest.NewRecorder()
	req6, _ := http.NewRequest(http.MethodPost, "/api/settings/ssh", bytes.NewReader(disableBody))
	req6.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w6, req6)
	if w6.Code != http.StatusOK {
		t.Fatalf("expected 200 disabling without password, got %d: %s", w6.Code, w6.Body.String())
	}
	if currentSSHConfig().AllowCustomTargets || currentSSHConfig().AllowPrivateTargets {
		t.Fatalf("expected both flags false after disable: %+v", currentSSHConfig())
	}
}

func TestIsSameOriginWebSocket(t *testing.T) {
	req1, _ := http.NewRequest(http.MethodGet, "http://panel.example.com/api/ws/ssh", nil)
	req1.Host = "panel.example.com"
	req1.Header.Set("Origin", "http://panel.example.com")
	if !isSameOriginWebSocket(req1) {
		t.Fatalf("expected same-origin WS allowed")
	}

	req2, _ := http.NewRequest(http.MethodGet, "http://panel.example.com/api/ws/ssh", nil)
	req2.Host = "panel.example.com"
	req2.Header.Set("Origin", "https://evil.example.org")
	if isSameOriginWebSocket(req2) {
		t.Fatalf("expected cross-origin WS blocked")
	}

	req3, _ := http.NewRequest(http.MethodGet, "http://127.0.0.1:8080/api/ws/ssh", nil)
	req3.Host = "127.0.0.1:8080"
	req3.Header.Set("X-Forwarded-Host", "panel.example.com")
	req3.Header.Set("X-Forwarded-Proto", "https")
	req3.Header.Set("Origin", "https://panel.example.com:443")
	if !isSameOriginWebSocket(req3) {
		t.Fatalf("expected reverse-proxied same-origin WS allowed")
	}
}
