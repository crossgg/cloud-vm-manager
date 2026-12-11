package dns

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/crossgg/cloud-vm-manager/internal/config"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestCloudflareUpdateForVMByIPsMatchesRecordType(t *testing.T) {
	var updated []map[string]interface{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet {
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"success": true,
				"result":  []interface{}{},
			})
			return
		}
		var payload map[string]interface{}
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Fatalf("decode payload: %v", err)
		}
		updated = append(updated, payload)
		_ = json.NewEncoder(w).Encode(map[string]interface{}{
			"success": true,
			"result":  map[string]interface{}{"id": "rec-1"},
		})
	}))
	defer srv.Close()

	cf := NewCloudflareService(&config.Config{
		Cloudflare: []config.CloudflareConfig{
			{Name: "cf1", APIToken: "tok", ZoneID: "zone1"},
		},
		DNSBindings: []config.DNSBinding{
			{Name: "b-v4", Cloudflare: "cf1", Provider: "oci", Account: "oci1", VM: "vm-1", Domain: "v4.example.com", Type: "A", TTL: 60},
			{Name: "b-v6", Cloudflare: "cf1", Provider: "oci", Account: "oci1", VM: "vm-1", Domain: "v6.example.com", Type: "AAAA", TTL: 60},
		},
	})
	cf.client = &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			cloned := req.Clone(req.Context())
			cloned.URL.Scheme = "http"
			cloned.URL.Host = strings.TrimPrefix(srv.URL, "http://")
			return srv.Client().Transport.RoundTrip(cloned)
		}),
	}

	hasA, hasAAAA := cf.BindingTypes("oci", "oci1", "vm-1")
	if !hasA || !hasAAAA {
		t.Fatalf("expected both A and AAAA bindings, got hasA=%v hasAAAA=%v", hasA, hasAAAA)
	}

	// Only IPv6 supplied -> only AAAA record should be updated.
	updated = nil
	logs := cf.UpdateForVM("oci", "oci1", "vm-1", "2603:c020::1")
	if len(updated) != 1 || updated[0]["type"] != "AAAA" || updated[0]["content"] != "2603:c020::1" {
		t.Fatalf("expected only AAAA update, got %+v logs=%v", updated, logs)
	}

	// Both IPv4 and IPv6 supplied -> both A and AAAA updated with matching IP.
	updated = nil
	logs = cf.UpdateForVMByIPs("oci", "oci1", "vm-1", "1.2.3.4", "2603:c020::2")
	if len(updated) != 2 {
		t.Fatalf("expected 2 updates, got %+v logs=%v", updated, logs)
	}
	if updated[0]["type"] != "A" || updated[0]["content"] != "1.2.3.4" {
		t.Fatalf("unexpected first update: %+v", updated[0])
	}
	if updated[1]["type"] != "AAAA" || updated[1]["content"] != "2603:c020::2" {
		t.Fatalf("unexpected second update: %+v", updated[1])
	}
}

func TestCloudflareZoneIDResolutionAndCaching(t *testing.T) {
	t.Run("empty zone_id resolves by domain, prefers active, and caches", func(t *testing.T) {
		zoneLookupCount := 0
		var recordPaths []string
		svc := NewCloudflareService(&config.Config{
			DNSAccounts: []config.DNSAccountConfig{
				{
					Name:     "cf-auto",
					Provider: "cloudflare",
					APIToken: "tok-auto",
					Domains:  []string{"example.com"},
				},
			},
		})
		svc.client = &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if req.URL.Path == "/client/v4/zones" {
					zoneLookupCount++
					if got := req.URL.Query().Get("name"); got != "example.com" {
						t.Fatalf("expected zone query name=example.com, got %q", got)
					}
					return jsonResponse(200, `{
						"success": true,
						"result": [
							{"id": "zone-pending", "name": "example.com", "status": "pending"},
							{"id": "zone-active", "name": "example.com", "status": "active"}
						]
					}`), nil
				}
				recordPaths = append(recordPaths, req.Method+" "+req.URL.Path)
				if req.Method == http.MethodGet {
					return jsonResponse(200, `{"success":true,"result":[],"result_info":{"total_pages":1}}`), nil
				}
				return jsonResponse(200, `{"success":true,"result":{"id":"rec-1","type":"A","name":"www.example.com","content":"1.2.3.4","ttl":1}}`), nil
			}),
		}

		cli, err := svc.ClientFor("cf-auto")
		if err != nil {
			t.Fatalf("ClientFor: %v", err)
		}
		if _, err := cli.ListRecords("example.com"); err != nil {
			t.Fatalf("ListRecords: %v", err)
		}
		// Second call (even via fresh ClientFor) should hit service cache.
		cli2, _ := svc.ClientFor("cf-auto")
		if err := cli2.UpsertBindingRecord(config.DNSBinding{Domain: "www.example.com", Type: "A", TTL: 1}, "1.2.3.4"); err != nil {
			t.Fatalf("UpsertBindingRecord: %v", err)
		}

		if zoneLookupCount != 1 {
			t.Fatalf("expected exactly 1 zone lookup (cached afterwards), got %d", zoneLookupCount)
		}
		for _, p := range recordPaths {
			if !strings.Contains(p, "/zones/zone-active/dns_records") {
				t.Fatalf("expected active zone id in request path, got %q", p)
			}
		}
	})

	t.Run("single domain with manual zone_id skips zone lookup", func(t *testing.T) {
		zoneLookupCount := 0
		var hitPath string
		svc := NewCloudflareService(&config.Config{
			DNSAccounts: []config.DNSAccountConfig{
				{
					Name:     "cf-single",
					Provider: "cloudflare",
					APIToken: "tok-min",
					ZoneID:   "manual-zone-1",
					Domains:  []string{"only.example.com"},
				},
			},
		})
		svc.client = &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if req.URL.Path == "/client/v4/zones" {
					zoneLookupCount++
				}
				hitPath = req.URL.Path
				return jsonResponse(200, `{"success":true,"result":[],"result_info":{"total_pages":1}}`), nil
			}),
		}

		cli, _ := svc.ClientFor("cf-single")
		if _, err := cli.ListRecords("only.example.com"); err != nil {
			t.Fatalf("ListRecords: %v", err)
		}
		if zoneLookupCount != 0 {
			t.Fatalf("expected 0 zone lookups when single domain has manual zone_id, got %d", zoneLookupCount)
		}
		if hitPath != "/client/v4/zones/manual-zone-1/dns_records" {
			t.Fatalf("unexpected hit path: %s", hitPath)
		}
	})

	t.Run("multiple domains ignore manual zone_id and resolve per domain", func(t *testing.T) {
		var recordPaths []string
		zoneLookups := make(map[string]int)
		svc := NewCloudflareService(&config.Config{
			DNSAccounts: []config.DNSAccountConfig{
				{
					Name:     "cf-multi",
					Provider: "cloudflare",
					APIToken: "tok-multi",
					ZoneID:   "ignored-manual-zone",
					Domains:  []string{"a.example.com", "b.example.org"},
				},
			},
		})
		svc.client = &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if req.URL.Path == "/client/v4/zones" {
					name := req.URL.Query().Get("name")
					zoneLookups[name]++
					switch name {
					case "a.example.com":
						return jsonResponse(200, `{"success":true,"result":[{"id":"zone-a","name":"a.example.com","status":"active"}]}`), nil
					case "b.example.org":
						return jsonResponse(200, `{"success":true,"result":[{"id":"zone-b","name":"b.example.org","status":"active"}]}`), nil
					default:
						return jsonResponse(200, `{"success":true,"result":[]}`), nil
					}
				}
				recordPaths = append(recordPaths, req.URL.Path)
				return jsonResponse(200, `{"success":true,"result":[],"result_info":{"total_pages":1}}`), nil
			}),
		}

		cli, _ := svc.ClientFor("cf-multi")
		doms, err := cli.ResolveConfiguredDomains()
		if err != nil || len(doms) != 2 {
			t.Fatalf("unexpected domains: %+v err=%v", doms, err)
		}
		if doms[0].ZoneID != "" || doms[1].ZoneID != "" {
			t.Fatalf("expected manual zone_id ignored for multi-domain ResolveConfiguredDomains, got %+v", doms)
		}
		if _, err := cli.ListRecords("a.example.com"); err != nil {
			t.Fatalf("ListRecords a: %v", err)
		}
		if _, err := cli.ListRecords("b.example.org"); err != nil {
			t.Fatalf("ListRecords b: %v", err)
		}
		if _, err := cli.ListRecords("a.example.com"); err != nil {
			t.Fatalf("ListRecords a (cached): %v", err)
		}

		if zoneLookups["a.example.com"] != 1 || zoneLookups["b.example.org"] != 1 {
			t.Fatalf("expected 1 lookup per domain, got %+v", zoneLookups)
		}
		expectedPaths := []string{
			"/client/v4/zones/zone-a/dns_records",
			"/client/v4/zones/zone-b/dns_records",
			"/client/v4/zones/zone-a/dns_records",
		}
		if len(recordPaths) != len(expectedPaths) {
			t.Fatalf("unexpected record paths: %v", recordPaths)
		}
		for i, want := range expectedPaths {
			if recordPaths[i] != want {
				t.Fatalf("recordPaths[%d] = %q, want %q", i, recordPaths[i], want)
			}
		}
	})

	t.Run("403 zone lookup returns Zone:Read hint", func(t *testing.T) {
		svc := NewCloudflareService(&config.Config{
			DNSAccounts: []config.DNSAccountConfig{
				{
					Name:     "cf-no-read",
					Provider: "cloudflare",
					APIToken: "tok-edit-only",
					Domains:  []string{"example.com"},
				},
			},
		})
		svc.client = &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				return jsonResponse(403, `{"success":false,"errors":[{"code":9109,"message":"Unauthorized"}]}`), nil
			}),
		}

		cli, _ := svc.ClientFor("cf-no-read")
		_, err := cli.ListRecords("example.com")
		if err == nil || !strings.Contains(err.Error(), "Zone:Read") {
			t.Fatalf("expected error mentioning Zone:Read, got %v", err)
		}
	})
}
