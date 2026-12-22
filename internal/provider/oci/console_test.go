package oci

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestOCIConsoleConnectionAndHistoryFlow(t *testing.T) {
	origPoll := ociConsolePollInterval
	ociConsolePollInterval = 5 * time.Millisecond
	defer func() { ociConsolePollInterval = origPoll }()

	connPolls := 0
	histPolls := 0
	deletedHistory := false
	deletedConn := false

	svc, cleanup := newTestOCIService(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/20160918/instanceConsoleConnections":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(InstanceConsoleConnection{
				ID:             "ocid1.instanceconsoleconnection.oc1.test",
				InstanceID:     "ocid1.instance.oc1.test",
				LifecycleState: "CREATING",
			})
		case r.Method == http.MethodGet && r.URL.Path == "/20160918/instanceConsoleConnections/ocid1.instanceconsoleconnection.oc1.test":
			connPolls++
			state := "CREATING"
			if connPolls >= 2 {
				state = "ACTIVE"
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(InstanceConsoleConnection{
				ID:               "ocid1.instanceconsoleconnection.oc1.test",
				InstanceID:       "ocid1.instance.oc1.test",
				LifecycleState:   state,
				ConnectionString: "ssh -o ProxyCommand='ssh -W %h:%p -p 443 ocid1.instanceconsoleconnection.oc1.test@instance-console.ap-tokyo-1.oraclecloud.com' ocid1.instance.oc1.test",
			})
		case r.Method == http.MethodDelete && r.URL.Path == "/20160918/instanceConsoleConnections/ocid1.instanceconsoleconnection.oc1.test":
			deletedConn = true
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && r.URL.Path == "/20160918/instanceConsoleHistories":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"id":             "ocid1.consolehistory.oc1.test",
				"displayName":    "panel-console",
				"lifecycleState": "REQUESTED",
				"timeCreated":    "2026-12-22T00:00:00Z",
			})
		case r.Method == http.MethodGet && r.URL.Path == "/20160918/instanceConsoleHistories/ocid1.consolehistory.oc1.test":
			histPolls++
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"id":             "ocid1.consolehistory.oc1.test",
				"displayName":    "panel-console",
				"lifecycleState": "SUCCEEDED",
				"timeCreated":    "2026-12-22T00:00:00Z",
			})
		case r.Method == http.MethodGet && r.URL.Path == "/20160918/instanceConsoleHistories/ocid1.consolehistory.oc1.test/data":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = w.Write([]byte("Linux version 6.8.0\ncloud-init finished\n"))
		case r.Method == http.MethodDelete && r.URL.Path == "/20160918/instanceConsoleHistories/ocid1.consolehistory.oc1.test":
			deletedHistory = true
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Fatalf("unexpected OCI request: %s %s", r.Method, r.URL.String())
		}
	})
	defer cleanup()

	created, err := svc.CreateConsoleConnection("ocid1.instance.oc1.test", "ssh-rsa AAAAB3Nza test")
	if err != nil {
		t.Fatalf("CreateConsoleConnection failed: %v", err)
	}
	ready, err := svc.WaitConsoleConnectionActive(created.ID, 5*time.Second)
	if err != nil || ready.LifecycleState != "ACTIVE" {
		t.Fatalf("WaitConsoleConnectionActive failed: ready=%+v err=%v", ready, err)
	}
	if err := svc.DeleteConsoleConnection(created.ID); err != nil || !deletedConn {
		t.Fatalf("DeleteConsoleConnection failed: deleted=%v err=%v", deletedConn, err)
	}

	hist, err := svc.CaptureAndReadConsoleHistory("ocid1.instance.oc1.test", 65536)
	if err != nil {
		t.Fatalf("CaptureAndReadConsoleHistory failed: %v", err)
	}
	if !strings.Contains(hist.Content, "cloud-init finished") || !deletedHistory {
		t.Fatalf("unexpected history result: %+v deletedHistory=%v", hist, deletedHistory)
	}
}

func TestOCIEnsureCreateConsoleConnectionHandles409Conflict(t *testing.T) {
	origPoll := ociConsolePollInterval
	ociConsolePollInterval = 5 * time.Millisecond
	defer func() { ociConsolePollInterval = origPoll }()

	oldState := "ACTIVE"
	listPollsAfterDelete := 0
	createAttempts := 0

	svc, cleanup := newTestOCIService(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/20160918/instanceConsoleConnections":
			createAttempts++
			if oldState != "DELETED" {
				w.WriteHeader(http.StatusConflict)
				_, _ = w.Write([]byte(`{"code":"IncorrectState","message":"Console connection for instance already exists or has not been terminated."}`))
				return
			}
			_ = json.NewEncoder(w).Encode(InstanceConsoleConnection{
				ID:             "ocid1.instanceconsoleconnection.oc1.new",
				InstanceID:     "ocid1.instance.oc1.test",
				LifecycleState: "CREATING",
			})
		case r.Method == http.MethodGet && r.URL.Path == "/20160918/instanceConsoleConnections":
			if oldState == "DELETING" {
				listPollsAfterDelete++
				if listPollsAfterDelete >= 2 {
					oldState = "DELETED"
				}
			}
			_ = json.NewEncoder(w).Encode([]InstanceConsoleConnection{
				{
					ID:             "ocid1.instanceconsoleconnection.oc1.old",
					InstanceID:     "ocid1.instance.oc1.test",
					LifecycleState: oldState,
				},
			})
		case r.Method == http.MethodDelete && r.URL.Path == "/20160918/instanceConsoleConnections/ocid1.instanceconsoleconnection.oc1.old":
			oldState = "DELETING"
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Fatalf("unexpected OCI request: %s %s", r.Method, r.URL.String())
		}
	})
	defer cleanup()

	// 1. replaceExisting=false should return a clear conflict error without deleting the old connection.
	if _, err := svc.EnsureCreateConsoleConnection("ocid1.instance.oc1.test", "ssh-rsa AAAAB3 test", false, nil); err == nil || !strings.Contains(err.Error(), "已存在串口连接") {
		t.Fatalf("expected conflict error when replaceExisting=false, got %v", err)
	}
	if oldState != "ACTIVE" {
		t.Fatalf("expected old connection untouched when replaceExisting=false, got state=%s", oldState)
	}

	// 2. replaceExisting=true should delete old connection, wait for DELETING -> DELETED, and create new one.
	var stages []string
	created, err := svc.EnsureCreateConsoleConnection("ocid1.instance.oc1.test", "ssh-rsa AAAAB3 test", true, func(msg string) {
		stages = append(stages, msg)
	})
	if err != nil {
		t.Fatalf("EnsureCreateConsoleConnection(replace=true) failed: %v", err)
	}
	if created.ID != "ocid1.instanceconsoleconnection.oc1.new" {
		t.Fatalf("expected new connection ID, got %+v", created)
	}
	if len(stages) < 2 || createAttempts < 3 {
		t.Fatalf("expected progress updates and retry after cleanup, stages=%v attempts=%d", stages, createAttempts)
	}
}
