package oci

import (
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type InstanceConsoleConnection struct {
	ID                  string `json:"id"`
	InstanceID          string `json:"instanceId"`
	CompartmentID       string `json:"compartmentId"`
	Fingerprint         string `json:"fingerprint"`
	LifecycleState      string `json:"lifecycleState"`
	ConnectionString    string `json:"connectionString"`
	VncConnectionString string `json:"vncConnectionString,omitempty"`
}

type ConsoleHistoryCapture struct {
	ID             string `json:"id"`
	DisplayName    string `json:"displayName"`
	LifecycleState string `json:"lifecycleState"`
	TimeCreated    string `json:"timeCreated"`
	Content        string `json:"content"`
	Length         int    `json:"length"`
}

var ociConsolePollInterval = 1500 * time.Millisecond

func (o *OCIService) ListConsoleConnections(instanceID string) ([]InstanceConsoleConnection, error) {
	instanceID = strings.TrimSpace(instanceID)
	if instanceID == "" {
		return nil, fmt.Errorf("missing OCI instance id")
	}
	query := url.Values{
		"compartmentId": {o.Account.CompartmentID},
		"instanceId":    {instanceID},
	}
	var list []InstanceConsoleConnection
	if err := o.requestJSON(http.MethodGet, "/instanceConsoleConnections", query, nil, &list, false); err != nil {
		return nil, err
	}
	return list, nil
}

func (o *OCIService) CreateConsoleConnection(instanceID, publicKey string) (*InstanceConsoleConnection, error) {
	instanceID = strings.TrimSpace(instanceID)
	publicKey = strings.TrimSpace(publicKey)
	if instanceID == "" || publicKey == "" {
		return nil, fmt.Errorf("OCI instance id and public key are required")
	}
	var created InstanceConsoleConnection
	err := o.requestJSON(http.MethodPost, "/instanceConsoleConnections", nil, map[string]interface{}{
		"instanceId": instanceID,
		"publicKey":  publicKey,
	}, &created, false)
	if err != nil {
		return nil, err
	}
	return &created, nil
}

func (o *OCIService) GetConsoleConnection(connectionID string) (*InstanceConsoleConnection, error) {
	connectionID = strings.TrimSpace(connectionID)
	if connectionID == "" {
		return nil, fmt.Errorf("missing OCI console connection id")
	}
	var conn InstanceConsoleConnection
	if err := o.requestJSON(http.MethodGet, "/instanceConsoleConnections/"+url.PathEscape(connectionID), nil, nil, &conn, false); err != nil {
		return nil, err
	}
	return &conn, nil
}

func (o *OCIService) WaitConsoleConnectionActive(connectionID string, timeout time.Duration) (*InstanceConsoleConnection, error) {
	if timeout <= 0 {
		timeout = 45 * time.Second
	}
	deadline := time.Now().Add(timeout)
	for {
		conn, err := o.GetConsoleConnection(connectionID)
		if err != nil {
			return nil, err
		}
		state := strings.ToUpper(strings.TrimSpace(conn.LifecycleState))
		if state == "ACTIVE" {
			return conn, nil
		}
		if state == "FAILED" || state == "DELETED" || state == "DELETING" {
			return nil, fmt.Errorf("OCI 串口连接状态异常: %s", state)
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("等待 OCI 串口连接就绪超时（当前状态: %s）", state)
		}
		time.Sleep(ociConsolePollInterval)
	}
}

func (o *OCIService) DeleteConsoleConnection(connectionID string) error {
	connectionID = strings.TrimSpace(connectionID)
	if connectionID == "" {
		return fmt.Errorf("missing OCI console connection id")
	}
	return o.requestJSON(http.MethodDelete, "/instanceConsoleConnections/"+url.PathEscape(connectionID), nil, nil, nil, true)
}

func isConsoleConnectionBlockingState(state string) bool {
	switch strings.ToUpper(strings.TrimSpace(state)) {
	case "ACTIVE", "CREATING", "DELETING":
		return true
	default:
		return false
	}
}

func isConsoleConnectionConflictErr(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "returned 409") &&
		(strings.Contains(msg, "IncorrectState") || strings.Contains(msg, "already exists"))
}

// WaitConsoleConnectionDeleted polls until the given console connection disappears or enters DELETED/FAILED.
func (o *OCIService) WaitConsoleConnectionDeleted(connectionID string, timeout time.Duration) error {
	connectionID = strings.TrimSpace(connectionID)
	if connectionID == "" {
		return nil
	}
	if timeout <= 0 {
		timeout = 45 * time.Second
	}
	deadline := time.Now().Add(timeout)
	for {
		var conn InstanceConsoleConnection
		err := o.requestJSON(http.MethodGet, "/instanceConsoleConnections/"+url.PathEscape(connectionID), nil, nil, &conn, true)
		if err != nil {
			return err
		}
		state := strings.ToUpper(strings.TrimSpace(conn.LifecycleState))
		if state == "" || state == "DELETED" || state == "FAILED" {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("等待旧 OCI 串口连接终止超时（当前状态: %s）", state)
		}
		time.Sleep(ociConsolePollInterval)
	}
}

// WaitConsoleConnectionsCleared waits until no blocking (CREATING/ACTIVE/DELETING) console connection remains on the instance.
func (o *OCIService) WaitConsoleConnectionsCleared(instanceID string, timeout time.Duration) error {
	if timeout <= 0 {
		timeout = 45 * time.Second
	}
	deadline := time.Now().Add(timeout)
	for {
		list, err := o.ListConsoleConnections(instanceID)
		if err != nil {
			return err
		}
		blocking := false
		lastState := ""
		for _, item := range list {
			if isConsoleConnectionBlockingState(item.LifecycleState) {
				blocking = true
				lastState = item.LifecycleState
				break
			}
		}
		if !blocking {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("等待 OCI 旧串口连接清理完成超时（当前状态: %s）", lastState)
		}
		time.Sleep(ociConsolePollInterval)
	}
}

// EnsureCreateConsoleConnection creates a console connection and handles OCI's single-connection-per-instance 409 limit:
// - If an old connection is still DELETING, it waits for termination and retries automatically.
// - If an ACTIVE/CREATING connection exists and replaceExisting is true, it deletes the old one, waits for termination, and retries.
func (o *OCIService) EnsureCreateConsoleConnection(instanceID, publicKey string, replaceExisting bool, onProgress func(string)) (*InstanceConsoleConnection, error) {
	report := func(msg string) {
		if onProgress != nil {
			onProgress(msg)
		}
	}

	created, err := o.CreateConsoleConnection(instanceID, publicKey)
	if err == nil {
		return created, nil
	}
	if !isConsoleConnectionConflictErr(err) {
		return nil, err
	}

	list, listErr := o.ListConsoleConnections(instanceID)
	if listErr != nil {
		return nil, err
	}

	var activeConns []InstanceConsoleConnection
	hasDeleting := false
	for _, item := range list {
		state := strings.ToUpper(strings.TrimSpace(item.LifecycleState))
		switch state {
		case "ACTIVE", "CREATING":
			activeConns = append(activeConns, item)
		case "DELETING":
			hasDeleting = true
		}
	}

	if len(activeConns) > 0 {
		if !replaceExisting {
			return nil, fmt.Errorf("该 OCI 实例已存在串口连接（OCI 每个实例同一时间仅允许 1 个串口连接），请先删除旧连接或启用自动替换")
		}
		report(fmt.Sprintf("检测到 %d 个已有串口连接，正在自动清理旧连接...", len(activeConns)))
		for _, old := range activeConns {
			if delErr := o.DeleteConsoleConnection(old.ID); delErr != nil {
				return nil, fmt.Errorf("清理旧 OCI 串口连接 %s 失败: %w", old.ID, delErr)
			}
		}
		hasDeleting = true
	}

	if hasDeleting {
		report("正在等待旧 OCI 串口连接彻底终止...")
		if waitErr := o.WaitConsoleConnectionsCleared(instanceID, 45*time.Second); waitErr != nil {
			return nil, waitErr
		}
		report("旧连接已终止，正在重新创建 OCI 串口连接...")
		return o.CreateConsoleConnection(instanceID, publicKey)
	}

	// Edge case: list no longer shows blocking items, retry once after a brief pause.
	time.Sleep(ociConsolePollInterval)
	return o.CreateConsoleConnection(instanceID, publicKey)
}

func (o *OCIService) CaptureAndReadConsoleHistory(instanceID string, maxBytes int) (*ConsoleHistoryCapture, error) {
	instanceID = strings.TrimSpace(instanceID)
	if instanceID == "" {
		return nil, fmt.Errorf("missing OCI instance id")
	}
	if maxBytes <= 0 || maxBytes > 262144 {
		maxBytes = 131072 // 128 KB default
	}

	var meta struct {
		ID             string `json:"id"`
		DisplayName    string `json:"displayName"`
		LifecycleState string `json:"lifecycleState"`
		TimeCreated    string `json:"timeCreated"`
	}
	displayName := "panel-console-" + time.Now().UTC().Format("20060102-150405")
	if err := o.requestJSON(http.MethodPost, "/instanceConsoleHistories", nil, map[string]interface{}{
		"instanceId":  instanceID,
		"displayName": displayName,
	}, &meta, false); err != nil {
		return nil, err
	}
	if strings.TrimSpace(meta.ID) == "" {
		return nil, fmt.Errorf("OCI 未返回启动日志快照 ID")
	}

	// Best-effort cleanup of the temporary capture object after reading.
	defer func(captureID string) {
		_ = o.requestJSON(http.MethodDelete, "/instanceConsoleHistories/"+url.PathEscape(captureID), nil, nil, nil, true)
	}(meta.ID)

	deadline := time.Now().Add(35 * time.Second)
	for {
		state := strings.ToUpper(strings.TrimSpace(meta.LifecycleState))
		if state == "SUCCEEDED" {
			break
		}
		if state == "FAILED" {
			return nil, fmt.Errorf("OCI 捕获实例启动日志失败")
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("等待 OCI 启动日志捕获超时（当前状态: %s）", state)
		}
		time.Sleep(ociConsolePollInterval)
		if err := o.requestJSON(http.MethodGet, "/instanceConsoleHistories/"+url.PathEscape(meta.ID), nil, nil, &meta, false); err != nil {
			return nil, err
		}
	}

	query := url.Values{
		"length": {strconv.Itoa(maxBytes)},
	}
	endpoint := o.endpoint("/instanceConsoleHistories/"+url.PathEscape(meta.ID)+"/data", query)
	_, _, raw, err := o.doRawRequest(http.MethodGet, endpoint, "application/json", nil, false)
	if err != nil {
		return nil, err
	}

	return &ConsoleHistoryCapture{
		ID:             meta.ID,
		DisplayName:    meta.DisplayName,
		LifecycleState: meta.LifecycleState,
		TimeCreated:    meta.TimeCreated,
		Content:        string(raw),
		Length:         len(raw),
	}, nil
}
