package server

import (
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"

	"github.com/crossgg/cloud-vm-manager/internal/config"
	"github.com/gin-gonic/gin"
)

// --- Cloudflare account management ---

func listCloudflareAccounts(c *gin.Context) {
	runtimeState.mu.RLock()
	cfg := runtimeState.cfg
	runtimeState.mu.RUnlock()

	if cfg == nil {
		c.JSON(http.StatusOK, []interface{}{})
		return
	}

	accounts := make([]gin.H, 0, len(cfg.Cloudflare))
	for _, cf := range cfg.Cloudflare {
		accounts = append(accounts, gin.H{
			"name":      cf.Name,
			"remark":    cf.Remark,
			"api_token": maskToken(cf.APIToken),
			"zone_id":   maskToken(cf.ZoneID),
		})
	}
	c.JSON(http.StatusOK, accounts)
}

func saveCloudflareAccounts(c *gin.Context) {
	var req struct {
		Accounts []struct {
			Name     string `json:"name"`
			Remark   string `json:"remark"`
			APIToken string `json:"api_token"`
			ZoneID   string `json:"zone_id"`
		} `json:"accounts"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request"})
		return
	}

	runtimeState.mu.RLock()
	cfg := runtimeState.cfg
	runtimeState.mu.RUnlock()
	if cfg == nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "config not loaded"})
		return
	}

	existingTokens := make(map[string]string)
	existingZoneIDs := make(map[string]string)
	for _, cf := range cfg.Cloudflare {
		existingTokens[cf.Name] = cf.APIToken
		existingZoneIDs[cf.Name] = cf.ZoneID
	}

	var accounts []config.CloudflareConfig
	for _, a := range req.Accounts {
		name := strings.TrimSpace(a.Name)
		if name == "" {
			continue
		}
		if config.HasUnsafeConfigValue(name) {
			c.JSON(http.StatusBadRequest, gin.H{"error": fmt.Sprintf("名称 %q 包含不支持的字符", name)})
			return
		}
		remark := strings.TrimSpace(a.Remark)
		token := strings.TrimSpace(a.APIToken)
		if strings.Contains(token, "***") {
			if orig, ok := existingTokens[name]; ok {
				token = orig
			}
		}
		zoneID := strings.TrimSpace(a.ZoneID)
		if strings.Contains(zoneID, "***") {
			if orig, ok := existingZoneIDs[name]; ok {
				zoneID = orig
			}
		}
		if config.HasUnsafeConfigLineValue(remark) || config.HasUnsafeConfigLineValue(token) || config.HasUnsafeConfigLineValue(zoneID) {
			c.JSON(http.StatusBadRequest, gin.H{"error": fmt.Sprintf("账号 %q 包含不支持的控制字符", name)})
			return
		}
		accounts = append(accounts, config.CloudflareConfig{
			Name:     name,
			Remark:   remark,
			APIToken: token,
			ZoneID:   zoneID,
		})
	}

	dnsPath := currentDNSPath()
	if err := config.SaveDNSConfig(dnsPath, accounts, cfg.DNSBindings); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if err := ReloadRuntimeConfig(); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": fmt.Sprintf("saved but reload failed: %v", err)})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true})
}

// --- DNS binding management ---

func listDNSBindings(c *gin.Context) {
	runtimeState.mu.RLock()
	cfg := runtimeState.cfg
	runtimeState.mu.RUnlock()

	if cfg == nil {
		c.JSON(http.StatusOK, []interface{}{})
		return
	}

	bindings := make([]gin.H, 0, len(cfg.DNSBindings))
	for _, b := range cfg.DNSBindings {
		bindings = append(bindings, gin.H{
			"name":       b.Name,
			"cloudflare": b.Cloudflare,
			"provider":   b.Provider,
			"account":    b.Account,
			"vm":         b.VM,
			"domain":     b.Domain,
			"type":       b.Type,
			"ttl":        b.TTL,
			"proxied":    b.Proxied,
		})
	}
	c.JSON(http.StatusOK, bindings)
}

func saveDNSBindings(c *gin.Context) {
	var req struct {
		Bindings []struct {
			Name       string `json:"name"`
			Cloudflare string `json:"cloudflare"`
			Provider   string `json:"provider"`
			Account    string `json:"account"`
			VM         string `json:"vm"`
			Domain     string `json:"domain"`
			Type       string `json:"type"`
			TTL        int    `json:"ttl"`
			Proxied    bool   `json:"proxied"`
		} `json:"bindings"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request"})
		return
	}

	runtimeState.mu.RLock()
	cfg := runtimeState.cfg
	runtimeState.mu.RUnlock()
	if cfg == nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "config not loaded"})
		return
	}

	var bindings []config.DNSBinding
	for _, b := range req.Bindings {
		name := strings.TrimSpace(b.Name)
		if name == "" {
			continue
		}
		if config.HasUnsafeConfigValue(name) {
			c.JSON(http.StatusBadRequest, gin.H{"error": fmt.Sprintf("名称 %q 包含不支持的字符", name)})
			return
		}
		ttl := b.TTL
		if ttl <= 0 {
			ttl = 1
		}
		recordType := strings.ToUpper(strings.TrimSpace(b.Type))
		if recordType == "" {
			recordType = "A"
		}
		cfName := strings.TrimSpace(b.Cloudflare)
		providerName := strings.ToLower(strings.TrimSpace(b.Provider))
		accountName := strings.TrimSpace(b.Account)
		vmName := strings.TrimSpace(b.VM)
		domain := strings.TrimSpace(b.Domain)
		if config.HasUnsafeConfigLineValue(cfName) || config.HasUnsafeConfigLineValue(providerName) ||
			config.HasUnsafeConfigLineValue(accountName) || config.HasUnsafeConfigLineValue(vmName) ||
			config.HasUnsafeConfigLineValue(domain) || config.HasUnsafeConfigLineValue(recordType) {
			c.JSON(http.StatusBadRequest, gin.H{"error": fmt.Sprintf("绑定 %q 包含不支持的控制字符", name)})
			return
		}
		bindings = append(bindings, config.DNSBinding{
			Name:       name,
			Cloudflare: cfName,
			Provider:   providerName,
			Account:    accountName,
			VM:         vmName,
			Domain:     domain,
			Type:       recordType,
			TTL:        ttl,
			Proxied:    b.Proxied,
		})
	}

	dnsPath := currentDNSPath()
	if err := config.SaveDNSConfig(dnsPath, cfg.Cloudflare, bindings); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if err := ReloadRuntimeConfig(); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": fmt.Sprintf("saved but reload failed: %v", err)})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true})
}

func getVMDNSBindings(c *gin.Context) {
	providerName := c.Param("provider")
	account := c.Param("account")
	vmID := c.Param("name")

	runtimeState.mu.RLock()
	cfg := runtimeState.cfg
	runtimeState.mu.RUnlock()

	if cfg == nil {
		c.JSON(http.StatusOK, []interface{}{})
		return
	}

	var cfNames []gin.H
	for _, cf := range cfg.Cloudflare {
		cfNames = append(cfNames, gin.H{
			"name":    cf.Name,
			"zone_id": cf.ZoneID,
		})
	}

	var vmBindings []gin.H
	for _, b := range cfg.DNSBindings {
		if b.Matches(providerName, account, vmID) {
			vmBindings = append(vmBindings, gin.H{
				"name":       b.Name,
				"cloudflare": b.Cloudflare,
				"provider":   b.Provider,
				"account":    b.Account,
				"vm":         b.VM,
				"domain":     b.Domain,
				"type":       b.Type,
				"ttl":        b.TTL,
				"proxied":    b.Proxied,
			})
		}
	}

	c.JSON(http.StatusOK, gin.H{
		"cloudflare_accounts": cfNames,
		"bindings":            vmBindings,
	})
}

func saveVMDNSBindings(c *gin.Context) {
	providerName := c.Param("provider")
	account := c.Param("account")
	vmID := c.Param("name")

	var req struct {
		Bindings []struct {
			Name       string `json:"name"`
			Cloudflare string `json:"cloudflare"`
			Domain     string `json:"domain"`
			Type       string `json:"type"`
			TTL        int    `json:"ttl"`
			Proxied    bool   `json:"proxied"`
		} `json:"bindings"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request"})
		return
	}

	runtimeState.mu.RLock()
	cfg := runtimeState.cfg
	runtimeState.mu.RUnlock()
	if cfg == nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "config not loaded"})
		return
	}

	var kept []config.DNSBinding
	for _, b := range cfg.DNSBindings {
		if !b.Matches(providerName, account, vmID) {
			kept = append(kept, b)
		}
	}

	for _, b := range req.Bindings {
		name := strings.TrimSpace(b.Name)
		if name == "" {
			name = fmt.Sprintf("%s-%s-%s", providerName, account, vmID)
		}
		if config.HasUnsafeConfigValue(name) {
			c.JSON(http.StatusBadRequest, gin.H{"error": fmt.Sprintf("名称 %q 包含不支持的字符", name)})
			return
		}
		ttl := b.TTL
		if ttl <= 0 {
			ttl = 1
		}
		recordType := strings.ToUpper(strings.TrimSpace(b.Type))
		if recordType == "" {
			recordType = "A"
		}
		cfName := strings.TrimSpace(b.Cloudflare)
		domain := strings.TrimSpace(b.Domain)
		if config.HasUnsafeConfigLineValue(cfName) || config.HasUnsafeConfigLineValue(domain) || config.HasUnsafeConfigLineValue(recordType) {
			c.JSON(http.StatusBadRequest, gin.H{"error": fmt.Sprintf("绑定 %q 包含不支持的控制字符", name)})
			return
		}
		kept = append(kept, config.DNSBinding{
			Name:       name,
			Cloudflare: cfName,
			Provider:   strings.ToLower(providerName),
			Account:    account,
			VM:         vmID,
			Domain:     domain,
			Type:       recordType,
			TTL:        ttl,
			Proxied:    b.Proxied,
		})
	}

	dnsPath := currentDNSPath()
	if err := config.SaveDNSConfig(dnsPath, cfg.Cloudflare, kept); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if err := ReloadRuntimeConfig(); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": fmt.Sprintf("saved but reload failed: %v", err)})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true})
}

func getDNSConfigRaw(c *gin.Context) {
	dnsPath := currentDNSPath()
	data, err := readFileString(dnsPath)
	if err != nil {
		c.JSON(http.StatusOK, gin.H{"content": "", "path": dnsPath})
		return
	}
	masked := maskSensitiveLines(data)
	c.JSON(http.StatusOK, gin.H{"content": masked, "path": dnsPath})
}

func deleteDNSBinding(c *gin.Context) {
	var req struct {
		Name string `json:"name"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request"})
		return
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": "name is required"})
		return
	}

	runtimeState.mu.RLock()
	cfg := runtimeState.cfg
	runtimeState.mu.RUnlock()
	if cfg == nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "config not loaded"})
		return
	}

	var kept []config.DNSBinding
	for _, b := range cfg.DNSBindings {
		if b.Name != name {
			kept = append(kept, b)
		}
	}

	dnsPath := currentDNSPath()
	if err := config.SaveDNSConfig(dnsPath, cfg.Cloudflare, kept); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	if err := ReloadRuntimeConfig(); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": fmt.Sprintf("saved but reload failed: %v", err)})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true})
}

func maskToken(token string) string {
	if strings.TrimSpace(token) == "" {
		return ""
	}
	if len(token) <= 8 {
		return "***"
	}
	return token[:4] + "***" + token[len(token)-4:]
}

func maskDomain(domain string) string {
	parts := strings.Split(domain, ".")
	if len(parts) <= 2 {
		return "***"
	}
	return "***." + strings.Join(parts[len(parts)-2:], ".")
}

func maskSensitiveLines(content string) string {
	lines := strings.Split(content, "\n")
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if key, val, ok := strings.Cut(trimmed, "="); ok {
			k := strings.TrimSpace(key)
			v := strings.Trim(strings.TrimSpace(val), `"`)
			if k == "api_token" || k == "client_secret" || k == "password" || k == "zone_id" || k == "session_secret" || k == "password_hash" {
				lines[i] = k + "=" + maskToken(v)
			} else if k == "domain" {
				lines[i] = k + "=" + maskDomain(v)
			}
		}
	}
	return strings.Join(lines, "\n")
}

func readFileString(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func intFromString(s string, fallback int) int {
	if s == "" {
		return fallback
	}
	v, err := strconv.Atoi(s)
	if err != nil {
		return fallback
	}
	return v
}
