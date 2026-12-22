package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/crossgg/cloud-vm-manager/internal/provider/oci"
	"github.com/crossgg/cloud-vm-manager/internal/terminal"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"golang.org/x/crypto/ssh"
)

var wsUpgrader = websocket.Upgrader{
	ReadBufferSize:  8192,
	WriteBufferSize: 8192,
	CheckOrigin:     isSameOriginWebSocket,
}

func isSameOriginWebSocket(r *http.Request) bool {
	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false
	}
	originHost := normalizeHostPort(u.Host, u.Scheme)
	reqHost := strings.TrimSpace(r.Header.Get("X-Forwarded-Host"))
	if reqHost == "" {
		reqHost = r.Host
	} else if idx := strings.Index(reqHost, ","); idx >= 0 {
		reqHost = strings.TrimSpace(reqHost[:idx])
	}
	reqScheme := "http"
	if r.TLS != nil || strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https") {
		reqScheme = "https"
	}
	return strings.EqualFold(originHost, normalizeHostPort(reqHost, reqScheme))
}

func normalizeHostPort(hostport, scheme string) string {
	host, port, err := net.SplitHostPort(hostport)
	if err != nil {
		return strings.ToLower(strings.TrimSpace(hostport))
	}
	scheme = strings.ToLower(strings.TrimSpace(scheme))
	if (scheme == "http" && port == "80") || (scheme == "https" && port == "443") {
		return strings.ToLower(host)
	}
	return strings.ToLower(net.JoinHostPort(host, port))
}

func terminalVault() *terminal.Vault {
	vaultPath, keyPath := currentSSHVaultPaths()
	return terminal.NewVault(vaultPath, keyPath)
}

func terminalProxyList() []gin.H {
	runtimeState.mu.RLock()
	cfg := runtimeState.cfg
	runtimeState.mu.RUnlock()
	if cfg == nil {
		return []gin.H{}
	}
	out := make([]gin.H, 0, len(cfg.Proxies))
	for _, p := range cfg.Proxies {
		scheme := ""
		host := ""
		if u, err := url.Parse(p.URL); err == nil {
			scheme = u.Scheme
			host = u.Host
		}
		name := strings.TrimSpace(p.Remark)
		if name == "" {
			name = p.ID
		}
		out = append(out, gin.H{
			"id":     p.ID,
			"name":   name,
			"host":   host,
			"scheme": scheme,
		})
	}
	return out
}

func defaultSSHUsername(providerName string, vm map[string]interface{}) string {
	osText := strings.ToLower(fmt.Sprintf("%v %v %v", vm["os"], vm["image"], vm["name"]))
	switch {
	case strings.Contains(osText, "ubuntu"):
		return "ubuntu"
	case strings.Contains(osText, "debian"):
		return "debian"
	case strings.Contains(osText, "centos"):
		return "centos"
	case strings.Contains(osText, "alpine"):
		return "root"
	case strings.Contains(osText, "oracle") || strings.Contains(osText, "ol7") || strings.Contains(osText, "ol8") || strings.Contains(osText, "ol9"):
		return "opc"
	}
	switch strings.ToLower(strings.TrimSpace(providerName)) {
	case "oci":
		return "opc"
	case "azure":
		return "azureuser"
	case "gcp":
		return "ubuntu"
	default:
		return "root"
	}
}

func getTerminalBootstrap(c *gin.Context) {
	sshCfg := currentSSHConfig()
	vault := terminalVault()

	keys, err := vault.ListKeys()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "读取 SSH 密钥库失败: " + err.Error()})
		return
	}
	var customProfiles []terminal.SSHProfileView
	if sshCfg.AllowCustomTargets {
		customProfiles, err = vault.ListProfiles("custom")
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "读取自定义主机列表失败: " + err.Error()})
			return
		}
	} else {
		customProfiles = []terminal.SSHProfileView{}
	}

	resp := gin.H{
		"ssh_settings": gin.H{
			"allow_custom_targets":  sshCfg.AllowCustomTargets,
			"allow_private_targets": sshCfg.AllowPrivateTargets,
		},
		"keys":            keys,
		"custom_profiles": customProfiles,
		"proxies":         terminalProxyList(),
	}

	providerName := strings.ToLower(strings.TrimSpace(c.Query("provider")))
	account := strings.TrimSpace(c.Query("account"))
	vmID := strings.TrimSpace(c.Query("vm"))
	if providerName != "" && account != "" && vmID != "" {
		service, _, ok := serviceSnapshot(providerName, account)
		if !ok || service == nil {
			resp["vm_error"] = fmt.Sprintf("找不到云账号 %s/%s", providerName, account)
		} else {
			vm, err := service.GetVM(vmID)
			if err != nil {
				resp["vm_error"] = "获取实例信息失败: " + err.Error()
			} else {
				ipv4, _ := publicIPAddress(vm)
				ipv6, _ := primaryIPv6Address(vm)
				displayName := fmt.Sprintf("%v", vm["name"])
				if displayName == "" || displayName == "<nil>" {
					displayName = vmID
				}
				router := currentProxyRouter()
				defaultProxyID := ""
				if router != nil {
					defaultProxyID = router.AccountProxyID(providerName, account)
				}
				resp["vm"] = gin.H{
					"provider":         providerName,
					"account":          account,
					"id":               vmID,
					"name":             displayName,
					"status":           vm["status"],
					"ipv4":             ipv4,
					"ipv6":             ipv6,
					"default_username": defaultSSHUsername(providerName, vm),
					"default_proxy_id": defaultProxyID,
					"supports_serial":  providerName == "oci",
				}
			}
		}
		if prof, err := vault.GetProfile(terminal.VMProfileID(providerName, account, vmID)); err == nil && prof != nil {
			resp["saved_profile"] = prof
		}
	}

	c.JSON(http.StatusOK, resp)
}

func listTerminalKeys(c *gin.Context) {
	keys, err := terminalVault().ListKeys()
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"keys": keys})
}

func saveTerminalKey(c *gin.Context) {
	var req terminal.SSHKeyInput
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式无效: " + err.Error()})
		return
	}
	saved, err := terminalVault().SaveKey(req)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "key": saved})
}

func deleteTerminalKey(c *gin.Context) {
	if err := terminalVault().DeleteKey(c.Param("id")); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true})
}

func listTerminalProfiles(c *gin.Context) {
	kind := strings.ToLower(strings.TrimSpace(c.Query("kind")))
	if kind == "custom" && !currentSSHConfig().AllowCustomTargets {
		c.JSON(http.StatusOK, gin.H{"profiles": []terminal.SSHProfileView{}})
		return
	}
	profiles, err := terminalVault().ListProfiles(kind)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"profiles": profiles})
}

func saveTerminalProfile(c *gin.Context) {
	var req terminal.SSHProfileInput
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式无效: " + err.Error()})
		return
	}
	if strings.EqualFold(strings.TrimSpace(req.Kind), "custom") && !currentSSHConfig().AllowCustomTargets {
		c.JSON(http.StatusForbidden, gin.H{"error": "自定义 SSH 主机功能未开启，请先在左侧「SSH 终端 -> 安全策略」中开启"})
		return
	}
	saved, err := terminalVault().SaveProfile(req)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "profile": saved})
}

func deleteTerminalProfile(c *gin.Context) {
	if err := terminalVault().DeleteProfile(c.Param("id")); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true})
}

// --- OCI Serial Console & Console History REST Helpers ---

func getOCIServiceByAccount(account string) (*oci.OCIService, error) {
	service, _, ok := serviceSnapshot("oci", strings.TrimSpace(account))
	if !ok || service == nil {
		return nil, fmt.Errorf("OCI 账号 %q 不存在", account)
	}
	ociSvc, ok := service.(*oci.OCIService)
	if !ok {
		return nil, fmt.Errorf("账号 %q 不是有效的 OCI 服务", account)
	}
	return ociSvc, nil
}

func getOCIConsoleHistory(c *gin.Context) {
	ociSvc, err := getOCIServiceByAccount(c.Param("account"))
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
		return
	}
	maxBytes := 131072
	if raw := strings.TrimSpace(c.Query("length")); raw != "" {
		if parsed, convErr := strconv.Atoi(raw); convErr == nil && parsed > 0 {
			maxBytes = parsed
		}
	}
	capture, err := ociSvc.CaptureAndReadConsoleHistory(c.Param("name"), maxBytes)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, capture)
}

func listOCIConsoleConnections(c *gin.Context) {
	ociSvc, err := getOCIServiceByAccount(c.Param("account"))
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
		return
	}
	list, err := ociSvc.ListConsoleConnections(c.Param("name"))
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}
	if list == nil {
		list = []oci.InstanceConsoleConnection{}
	}
	c.JSON(http.StatusOK, gin.H{"connections": list})
}

func createOCIConsoleConnectionHandler(c *gin.Context) {
	ociSvc, err := getOCIServiceByAccount(c.Param("account"))
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
		return
	}
	var req struct {
		PublicKey       string `json:"public_key"`
		ReplaceExisting bool   `json:"replace_existing"`
	}
	_ = c.ShouldBindJSON(&req)

	pubKey := strings.TrimSpace(req.PublicKey)
	privatePEM := ""
	if pubKey == "" {
		pair, err := terminal.GenerateEphemeralRSAKey()
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}
		pubKey = pair.AuthorizedPub
		privatePEM = pair.PrivatePEM
	}

	created, err := ociSvc.EnsureCreateConsoleConnection(c.Param("name"), pubKey, req.ReplaceExisting, nil)
	if err != nil {
		status := http.StatusBadGateway
		conflict := strings.Contains(err.Error(), "已存在串口连接") || strings.Contains(err.Error(), "returned 409")
		if conflict {
			status = http.StatusConflict
		}
		c.JSON(status, gin.H{"error": err.Error(), "conflict": conflict})
		return
	}
	ready, err := ociSvc.WaitConsoleConnectionActive(created.ID, 45*time.Second)
	if err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error(), "connection": created})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success":     true,
		"connection":  ready,
		"private_key": privatePEM,
	})
}

func deleteOCIConsoleConnectionHandler(c *gin.Context) {
	ociSvc, err := getOCIServiceByAccount(c.Param("account"))
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": err.Error()})
		return
	}
	connID := c.Param("connID")
	if err := ociSvc.DeleteConsoleConnection(connID); err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": err.Error()})
		return
	}
	if strings.TrimSpace(c.Query("wait")) != "0" {
		if err := ociSvc.WaitConsoleConnectionDeleted(connID, 35*time.Second); err != nil {
			c.JSON(http.StatusBadGateway, gin.H{"error": "已提交删除，但等待彻底终止超时: " + err.Error()})
			return
		}
	}
	c.JSON(http.StatusOK, gin.H{"success": true})
}

// --- WebSocket: Generic WebSSH (OCI / Azure / GCP + optional custom host) ---

type sshInitPayload struct {
	Type           string `json:"type"`
	Mode           string `json:"mode"` // "vm" | "custom"
	Provider       string `json:"provider"`
	Account        string `json:"account"`
	VM             string `json:"vm"`
	IPPreference   string `json:"ip_preference"` // "auto" | "ipv4" | "ipv6"
	Host           string `json:"host"`
	Port           int    `json:"port"`
	Username       string `json:"username"`
	AuthType       string `json:"auth_type"` // "password" | "key" | "saved_key"
	Password       string `json:"password"`
	PrivateKey     string `json:"private_key"`
	Passphrase     string `json:"passphrase"`
	SavedKeyID     string `json:"saved_key_id"`
	ProfileID      string `json:"profile_id"`
	UseSavedSecret bool   `json:"use_saved_secret"`
	ProxyID        string `json:"proxy_id"`
	Cols           int    `json:"cols"`
	Rows           int    `json:"rows"`
}

func handleWebSSH(c *gin.Context) {
	ws, err := wsUpgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		return
	}
	defer ws.Close()

	_ = ws.SetReadDeadline(time.Now().Add(20 * time.Second))
	_, rawInit, err := ws.ReadMessage()
	if err != nil {
		terminal.SendWSStatus(ws, "error", "未收到初始化连接参数", nil)
		return
	}
	_ = ws.SetReadDeadline(time.Time{})

	var init sshInitPayload
	if err := json.Unmarshal(rawInit, &init); err != nil || init.Type != "init" {
		terminal.SendWSStatus(ws, "error", "初始化参数格式无效", nil)
		return
	}

	mode := strings.ToLower(strings.TrimSpace(init.Mode))
	if mode != "custom" {
		mode = "vm"
	}

	sshCfg := currentSSHConfig()
	targetHost := ""
	allowPrivateTarget := false
	resolvedLabel := ""

	if mode == "custom" {
		if !sshCfg.AllowCustomTargets {
			terminal.SendWSStatus(ws, "error", "自定义 SSH 主机未开启，请先在左侧「SSH 终端 -> 安全策略」中开启", nil)
			return
		}
		targetHost = strings.TrimSpace(init.Host)
		if targetHost == "" {
			terminal.SendWSStatus(ws, "error", "请填写目标主机 IP 或域名", nil)
			return
		}
		allowPrivateTarget = sshCfg.AllowPrivateTargets
		resolvedLabel = targetHost
	} else {
		providerName := strings.ToLower(strings.TrimSpace(init.Provider))
		account := strings.TrimSpace(init.Account)
		vmID := strings.TrimSpace(init.VM)
		service, _, ok := serviceSnapshot(providerName, account)
		if !ok || service == nil {
			terminal.SendWSStatus(ws, "error", fmt.Sprintf("找不到云账号 %s/%s", providerName, account), nil)
			return
		}
		terminal.SendWSStatus(ws, "connecting", "正在解析实例公网 IP...", nil)
		vm, err := service.GetVM(vmID)
		if err != nil {
			terminal.SendWSStatus(ws, "error", "获取实例信息失败: "+err.Error(), nil)
			return
		}
		ipv4, hasV4 := publicIPAddress(vm)
		ipv6, hasV6 := primaryIPv6Address(vm)
		pref := strings.ToLower(strings.TrimSpace(init.IPPreference))
		switch pref {
		case "ipv6":
			if hasV6 {
				targetHost = ipv6
			} else {
				terminal.SendWSStatus(ws, "error", "该实例未分配公网 IPv6 地址", nil)
				return
			}
		case "ipv4":
			if hasV4 {
				targetHost = ipv4
			} else {
				terminal.SendWSStatus(ws, "error", "该实例未分配公网 IPv4 地址", nil)
				return
			}
		default:
			if hasV4 {
				targetHost = ipv4
			} else if hasV6 {
				targetHost = ipv6
			} else {
				terminal.SendWSStatus(ws, "error", "该实例没有可用的公网 IPv4 或 IPv6 地址", nil)
				return
			}
		}
		resolvedLabel = fmt.Sprintf("%s/%s/%s (%s)", providerName, account, vmID, targetHost)
	}

	port := init.Port
	if port <= 0 || port > 65535 {
		port = 22
	}
	username := strings.TrimSpace(init.Username)
	if username == "" {
		terminal.SendWSStatus(ws, "error", "SSH 用户名不能为空", nil)
		return
	}

	authMethods, err := buildSSHAuthMethods(init)
	if err != nil {
		terminal.SendWSStatus(ws, "error", err.Error(), nil)
		return
	}

	targetAddr := net.JoinHostPort(targetHost, strconv.Itoa(port))
	proxyID := strings.TrimSpace(init.ProxyID)
	router := currentProxyRouter()

	dialFn := func(ctx context.Context, network, addr string) (net.Conn, error) {
		return router.DialContext(ctx, network, addr, proxyID, allowPrivateTarget)
	}

	terminal.SendWSStatus(ws, "connecting", fmt.Sprintf("正在连接 %s@%s ...", username, targetAddr), nil)
	ctx, cancel := context.WithTimeout(c.Request.Context(), 25*time.Second)
	defer cancel()

	sshClient, fp, err := terminal.DialSSH(ctx, dialFn, targetAddr, username, authMethods)
	if err != nil {
		terminal.SendWSStatus(ws, "error", err.Error(), nil)
		return
	}
	defer sshClient.Close()

	meta := map[string]interface{}{
		"target":      targetAddr,
		"label":       resolvedLabel,
		"username":    username,
		"fingerprint": fp,
		"proxy_id":    proxyID,
	}
	if err := terminal.BridgeSSHSession(ws, sshClient, init.Cols, init.Rows, meta); err != nil {
		terminal.SendWSStatus(ws, "error", err.Error(), nil)
	}
}

func buildSSHAuthMethods(init sshInitPayload) ([]ssh.AuthMethod, error) {
	authType := strings.ToLower(strings.TrimSpace(init.AuthType))
	vault := terminalVault()

	profileID := strings.TrimSpace(init.ProfileID)
	if profileID == "" && init.Mode != "custom" && init.Provider != "" && init.Account != "" && init.VM != "" {
		profileID = terminal.VMProfileID(init.Provider, init.Account, init.VM)
	}

	switch authType {
	case "saved_key":
		keyID := strings.TrimSpace(init.SavedKeyID)
		if keyID == "" && init.UseSavedSecret && profileID != "" {
			if prof, _, err := vault.ResolveProfileCredentials(profileID); err == nil && prof != nil {
				keyID = prof.SavedKeyID
			}
		}
		pk, pass, err := vault.ResolveKey(keyID)
		if err != nil {
			return nil, err
		}
		signer, err := terminal.ParsePrivateKeySigner(pk, pass)
		if err != nil {
			return nil, fmt.Errorf("解析已保存私钥失败: %w", err)
		}
		return []ssh.AuthMethod{ssh.PublicKeys(signer)}, nil

	case "key":
		pk := strings.TrimSpace(init.PrivateKey)
		pass := init.Passphrase
		if pk == "" && init.UseSavedSecret && profileID != "" {
			_, creds, err := vault.ResolveProfileCredentials(profileID)
			if err != nil {
				return nil, err
			}
			pk = creds.PrivateKey
			if pass == "" {
				pass = creds.Passphrase
			}
		}
		if pk == "" {
			return nil, fmt.Errorf("请粘贴私钥或选择已保存的命名密钥")
		}
		signer, err := terminal.ParsePrivateKeySigner(pk, pass)
		if err != nil {
			return nil, fmt.Errorf("私钥格式或口令无效: %w", err)
		}
		return []ssh.AuthMethod{ssh.PublicKeys(signer)}, nil

	default: // password
		pw := init.Password
		if pw == "" && init.UseSavedSecret && profileID != "" {
			_, creds, err := vault.ResolveProfileCredentials(profileID)
			if err != nil {
				return nil, err
			}
			pw = creds.Password
		}
		if pw == "" {
			return nil, fmt.Errorf("请输入 SSH 密码")
		}
		return []ssh.AuthMethod{
			ssh.Password(pw),
			ssh.KeyboardInteractive(func(user, instruction string, questions []string, echos []bool) ([]string, error) {
				answers := make([]string, len(questions))
				for i := range questions {
					answers[i] = pw
				}
				return answers, nil
			}),
		}, nil
	}
}

// --- WebSocket: OCI Interactive Serial Console (2-hop SSH with ephemeral RSA-2048 key) ---

type ociSerialInitPayload struct {
	Type            string `json:"type"`
	Account         string `json:"account"`
	VM              string `json:"vm"`
	ProxyID         string `json:"proxy_id"`
	ReplaceExisting *bool  `json:"replace_existing"`
	Cols            int    `json:"cols"`
	Rows            int    `json:"rows"`
}

func handleOCISerialWS(c *gin.Context) {
	ws, err := wsUpgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		return
	}
	defer ws.Close()

	_ = ws.SetReadDeadline(time.Now().Add(20 * time.Second))
	_, rawInit, err := ws.ReadMessage()
	if err != nil {
		terminal.SendWSStatus(ws, "error", "未收到 OCI 串口初始化参数", nil)
		return
	}
	_ = ws.SetReadDeadline(time.Time{})

	var init ociSerialInitPayload
	if err := json.Unmarshal(rawInit, &init); err != nil || init.Type != "init" {
		terminal.SendWSStatus(ws, "error", "OCI 串口初始化参数无效", nil)
		return
	}

	ociSvc, err := getOCIServiceByAccount(init.Account)
	if err != nil {
		terminal.SendWSStatus(ws, "error", err.Error(), nil)
		return
	}
	instanceID := strings.TrimSpace(init.VM)
	if instanceID == "" {
		terminal.SendWSStatus(ws, "error", "缺少 OCI 实例 ID", nil)
		return
	}

	terminal.SendWSStatus(ws, "connecting", "正在生成一次性 RSA-2048 临时密钥...", nil)
	ephemeralKey, err := terminal.GenerateEphemeralRSAKey()
	if err != nil {
		terminal.SendWSStatus(ws, "error", err.Error(), nil)
		return
	}

	replaceExisting := true
	if init.ReplaceExisting != nil {
		replaceExisting = *init.ReplaceExisting
	}
	terminal.SendWSStatus(ws, "connecting", "正在向 OCI 创建临时串口连接...", nil)
	created, err := ociSvc.EnsureCreateConsoleConnection(instanceID, ephemeralKey.AuthorizedPub, replaceExisting, func(msg string) {
		terminal.SendWSStatus(ws, "connecting", msg, nil)
	})
	if err != nil {
		terminal.SendWSStatus(ws, "error", "创建 OCI 串口连接失败: "+err.Error(), nil)
		return
	}
	// Always clean up temporary console connection when the session ends or fails.
	defer func(connID string) {
		_ = ociSvc.DeleteConsoleConnection(connID)
	}(created.ID)

	terminal.SendWSStatus(ws, "connecting", "等待 OCI 串口连接就绪 (ACTIVE)...", map[string]interface{}{
		"connection_id": created.ID,
	})
	ready, err := ociSvc.WaitConsoleConnectionActive(created.ID, 50*time.Second)
	if err != nil {
		terminal.SendWSStatus(ws, "error", err.Error(), nil)
		return
	}

	target := terminal.ParseOCISerialTarget(ready.ConnectionString, ociSvc.Account.Region, ready.ID, instanceID)

	router := currentProxyRouter()
	proxyID := strings.TrimSpace(init.ProxyID)
	if proxyID == "" && router != nil {
		proxyID = router.AccountProxyID("oci", init.Account)
	}
	if strings.EqualFold(proxyID, "direct") {
		proxyID = ""
	}
	dialFn := func(ctx context.Context, network, addr string) (net.Conn, error) {
		return router.DialContext(ctx, network, addr, proxyID, false)
	}

	terminal.SendWSStatus(ws, "connecting", fmt.Sprintf("正在建立两跳 SSH 串口隧道 (%s)...", target.JumpHost), nil)
	ctx, cancel := context.WithTimeout(c.Request.Context(), 35*time.Second)
	defer cancel()

	jumpClient, serialClient, err := terminal.DialOCISerial(ctx, dialFn, target, ephemeralKey.Signer)
	if err != nil {
		terminal.SendWSStatus(ws, "error", err.Error(), nil)
		return
	}
	defer serialClient.Close()
	defer jumpClient.Close()

	meta := map[string]interface{}{
		"connection_id":     ready.ID,
		"jump_host":         target.JumpHost,
		"instance_id":       instanceID,
		"connection_string": ready.ConnectionString,
		"proxy_id":          proxyID,
	}
	if err := terminal.BridgeSSHSession(ws, serialClient, init.Cols, init.Rows, meta); err != nil {
		terminal.SendWSStatus(ws, "error", err.Error(), nil)
	}
}
