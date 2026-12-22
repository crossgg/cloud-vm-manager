package terminal

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net"
	"regexp"
	"strings"
	"sync"
	"time"

	"crypto/x509"

	"github.com/gorilla/websocket"
	"golang.org/x/crypto/ssh"
)

type DialFunc func(ctx context.Context, network, addr string) (net.Conn, error)

type WSControlMsg struct {
	Type string `json:"type"`
	Data string `json:"data,omitempty"`
	Cols int    `json:"cols,omitempty"`
	Rows int    `json:"rows,omitempty"`
}

type WSStatusMsg struct {
	Type    string                 `json:"type"`
	Status  string                 `json:"status"`
	Message string                 `json:"message,omitempty"`
	Meta    map[string]interface{} `json:"meta,omitempty"`
}

type EphemeralKeyPair struct {
	PrivatePEM    string
	AuthorizedPub string
	Signer        ssh.Signer
	Fingerprint   string
}

// GenerateEphemeralRSAKey generates an in-memory RSA-2048 key pair for OCI Instance Console Connection.
func GenerateEphemeralRSAKey() (*EphemeralKeyPair, error) {
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, fmt.Errorf("generate RSA key: %w", err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		return nil, fmt.Errorf("create ssh signer: %w", err)
	}
	pub, err := ssh.NewPublicKey(&priv.PublicKey)
	if err != nil {
		return nil, fmt.Errorf("create ssh public key: %w", err)
	}
	pemBytes := pem.EncodeToMemory(&pem.Block{
		Type:  "RSA PRIVATE KEY",
		Bytes: x509.MarshalPKCS1PrivateKey(priv),
	})
	return &EphemeralKeyPair{
		PrivatePEM:    string(pemBytes),
		AuthorizedPub: strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pub))),
		Signer:        signer,
		Fingerprint:   ssh.FingerprintSHA256(pub),
	}, nil
}

type OCISerialTarget struct {
	JumpUser   string
	JumpHost   string // host:port
	TargetUser string
	TargetHost string // host:port
}

var (
	ociProxyTargetRe = regexp.MustCompile(`-p\s+(\d+)\s+([^\s'"]+)@([^\s'"]+)`)
	ociDirectUserRe  = regexp.MustCompile(`([^\s'"]+)@([^\s'"]+)`)
)

// ParseOCISerialTarget extracts jump host/user and target instance host/user from OCI's connectionString,
// with safe fallbacks constructed from region, connectionID, and instanceID.
func ParseOCISerialTarget(connectionString, region, connectionID, instanceID string) OCISerialTarget {
	out := OCISerialTarget{
		JumpUser:   strings.TrimSpace(connectionID),
		JumpHost:   fmt.Sprintf("instance-console.%s.oraclecloud.com:443", strings.TrimSpace(region)),
		TargetUser: strings.TrimSpace(instanceID),
		TargetHost: strings.TrimSpace(instanceID) + ":22",
	}
	cs := strings.TrimSpace(connectionString)
	if cs == "" {
		return out
	}

	if m := ociProxyTargetRe.FindStringSubmatch(cs); len(m) == 4 {
		port := strings.TrimSpace(m[1])
		user := strings.TrimSpace(m[2])
		host := strings.TrimSpace(m[3])
		if user != "" {
			out.JumpUser = user
		}
		if host != "" && port != "" {
			out.JumpHost = net.JoinHostPort(host, port)
		}
	}

	// Trailing token is typically the instance OCID (or user@host).
	fields := strings.Fields(cs)
	if len(fields) > 0 {
		last := strings.Trim(fields[len(fields)-1], `'"`)
		if strings.HasPrefix(last, "ocid1.instance") {
			out.TargetUser = last
			out.TargetHost = last + ":22"
		} else if m := ociDirectUserRe.FindStringSubmatch(last); len(m) == 3 {
			out.TargetUser = m[1]
			if strings.Contains(m[2], ":") {
				out.TargetHost = m[2]
			} else {
				out.TargetHost = m[2] + ":22"
			}
		}
	}
	return out
}

// DialSSH connects a single-hop SSH client using a custom TCP dialer and captures the remote host fingerprint.
func DialSSH(ctx context.Context, dialFn DialFunc, addr, username string, authMethods []ssh.AuthMethod) (*ssh.Client, string, error) {
	var serverFingerprint string
	cfg := &ssh.ClientConfig{
		User: username,
		Auth: authMethods,
		// shortcut: WebSSH uses TOFU-like fingerprint display instead of strict known_hosts pinning; upgrade to pinned host keys if enterprise enforcement is required.
		HostKeyCallback: func(hostname string, remote net.Addr, key ssh.PublicKey) error {
			serverFingerprint = ssh.FingerprintSHA256(key)
			return nil
		},
		Timeout: 20 * time.Second,
	}

	rawConn, err := dialFn(ctx, "tcp", addr)
	if err != nil {
		return nil, "", fmt.Errorf("TCP 连接 %s 失败: %w", addr, err)
	}
	c, chans, reqs, err := ssh.NewClientConn(rawConn, addr, cfg)
	if err != nil {
		_ = rawConn.Close()
		return nil, "", fmt.Errorf("SSH 握手/认证失败: %w", err)
	}
	return ssh.NewClient(c, chans, reqs), serverFingerprint, nil
}

// DialOCISerial establishes the 2-hop OCI Instance Console Connection SSH tunnel.
func DialOCISerial(ctx context.Context, dialFn DialFunc, target OCISerialTarget, signer ssh.Signer) (jumpClient *ssh.Client, serialClient *ssh.Client, err error) {
	if signer == nil {
		return nil, nil, fmt.Errorf("missing ephemeral SSH signer")
	}

	jumpCfg := &ssh.ClientConfig{
		User:            target.JumpUser,
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Timeout:         25 * time.Second,
	}

	rawConn, err := dialFn(ctx, "tcp", target.JumpHost)
	if err != nil {
		return nil, nil, fmt.Errorf("连接 OCI 串口网关 %s 失败: %w", target.JumpHost, err)
	}
	jc, jchans, jreqs, err := ssh.NewClientConn(rawConn, target.JumpHost, jumpCfg)
	if err != nil {
		_ = rawConn.Close()
		return nil, nil, fmt.Errorf("OCI 串口第一跳 SSH 握手失败: %w", err)
	}
	jumpClient = ssh.NewClient(jc, jchans, jreqs)

	innerConn, err := jumpClient.Dial("tcp", target.TargetHost)
	if err != nil {
		_ = jumpClient.Close()
		return nil, nil, fmt.Errorf("OCI 串口转发到实例失败: %w", err)
	}

	targetCfg := &ssh.ClientConfig{
		User:            target.TargetUser,
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Timeout:         25 * time.Second,
	}
	sc, schans, sreqs, err := ssh.NewClientConn(innerConn, target.TargetHost, targetCfg)
	if err != nil {
		_ = innerConn.Close()
		_ = jumpClient.Close()
		return nil, nil, fmt.Errorf("OCI 串口第二跳握手失败: %w", err)
	}
	serialClient = ssh.NewClient(sc, schans, sreqs)
	return jumpClient, serialClient, nil
}

type wsWriter struct {
	mu   sync.Mutex
	conn *websocket.Conn
}

func (w *wsWriter) WriteJSON(v interface{}) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	_ = w.conn.SetWriteDeadline(time.Now().Add(15 * time.Second))
	return w.conn.WriteJSON(v)
}

func (w *wsWriter) WriteBinary(data []byte) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	_ = w.conn.SetWriteDeadline(time.Now().Add(15 * time.Second))
	return w.conn.WriteMessage(websocket.BinaryMessage, data)
}

func (w *wsWriter) WritePing() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	_ = w.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	return w.conn.WriteMessage(websocket.PingMessage, nil)
}

func SendWSStatus(conn *websocket.Conn, status, message string, meta map[string]interface{}) {
	_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	_ = conn.WriteJSON(WSStatusMsg{
		Type:    "status",
		Status:  status,
		Message: message,
		Meta:    meta,
	})
}

// BridgeSSHSession attaches a PTY shell on client and bridges I/O with the WebSocket until either side closes.
func BridgeSSHSession(ws *websocket.Conn, client *ssh.Client, cols, rows int, connectedMeta map[string]interface{}) error {
	if cols <= 0 {
		cols = 120
	}
	if rows <= 0 {
		rows = 36
	}

	sess, err := client.NewSession()
	if err != nil {
		return fmt.Errorf("创建 SSH 会话失败: %w", err)
	}
	defer sess.Close()

	modes := ssh.TerminalModes{
		ssh.ECHO:          1,
		ssh.TTY_OP_ISPEED: 14400,
		ssh.TTY_OP_OSPEED: 14400,
	}
	if err := sess.RequestPty("xterm-256color", rows, cols, modes); err != nil {
		return fmt.Errorf("请求 PTY 终端失败: %w", err)
	}

	stdin, err := sess.StdinPipe()
	if err != nil {
		return fmt.Errorf("获取 SSH stdin 失败: %w", err)
	}
	stdout, err := sess.StdoutPipe()
	if err != nil {
		return fmt.Errorf("获取 SSH stdout 失败: %w", err)
	}
	stderr, err := sess.StderrPipe()
	if err != nil {
		return fmt.Errorf("获取 SSH stderr 失败: %w", err)
	}

	if err := sess.Shell(); err != nil {
		return fmt.Errorf("启动远端 Shell 失败: %w", err)
	}

	writer := &wsWriter{conn: ws}
	_ = writer.WriteJSON(WSStatusMsg{
		Type:    "status",
		Status:  "connected",
		Message: "已连接",
		Meta:    connectedMeta,
	})

	ws.SetReadLimit(512 * 1024)
	_ = ws.SetReadDeadline(time.Now().Add(90 * time.Second))
	ws.SetPongHandler(func(string) error {
		_ = ws.SetReadDeadline(time.Now().Add(90 * time.Second))
		return nil
	})

	done := make(chan struct{})
	var once sync.Once
	closeDone := func() {
		once.Do(func() {
			close(done)
			_ = stdin.Close()
			_ = sess.Close()
		})
	}

	// Heartbeat ping loop to keep reverse proxies (Nginx / Cloudflare) alive.
	go func() {
		ticker := time.NewTicker(25 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				if err := writer.WritePing(); err != nil {
					closeDone()
					return
				}
			}
		}
	}()

	pumpOutput := func(r io.Reader) {
		buf := make([]byte, 8192)
		for {
			n, err := r.Read(buf)
			if n > 0 {
				chunk := make([]byte, n)
				copy(chunk, buf[:n])
				if wErr := writer.WriteBinary(chunk); wErr != nil {
					closeDone()
					return
				}
			}
			if err != nil {
				return
			}
		}
	}

	var outWG sync.WaitGroup
	outWG.Add(2)
	go func() {
		defer outWG.Done()
		pumpOutput(stdout)
	}()
	go func() {
		defer outWG.Done()
		pumpOutput(stderr)
	}()

	// Wait for remote shell exit in background.
	go func() {
		_ = sess.Wait()
		outWG.Wait()
		_ = writer.WriteJSON(WSStatusMsg{
			Type:    "status",
			Status:  "closed",
			Message: "远端会话已结束",
		})
		closeDone()
		_ = ws.Close()
	}()

	// Read WebSocket frames from browser.
	for {
		msgType, payload, err := ws.ReadMessage()
		if err != nil {
			closeDone()
			return nil
		}
		_ = ws.SetReadDeadline(time.Now().Add(90 * time.Second))

		if msgType == websocket.BinaryMessage {
			if _, err := stdin.Write(payload); err != nil {
				closeDone()
				return nil
			}
			continue
		}
		if msgType != websocket.TextMessage {
			continue
		}

		var ctrl WSControlMsg
		if err := json.Unmarshal(payload, &ctrl); err != nil {
			continue
		}
		switch ctrl.Type {
		case "input":
			if ctrl.Data != "" {
				if _, err := io.WriteString(stdin, ctrl.Data); err != nil {
					closeDone()
					return nil
				}
			}
		case "resize":
			if ctrl.Cols > 0 && ctrl.Rows > 0 {
				_ = sess.WindowChange(ctrl.Rows, ctrl.Cols)
			}
		case "ping":
			_ = writer.WriteJSON(map[string]string{"type": "pong"})
		}
	}
}
