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
