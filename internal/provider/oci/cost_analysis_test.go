package oci

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestQueryCostAnalysisChunkingAndPagination(t *testing.T) {
	var seenUsageWindows []string
	var seenPages []string
	var seenQueryTypes []string

	svc, closeFn := newTestOCIService(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		host := r.Header.Get("X-Orig-Host")
		path := r.URL.Path

		switch {
		case r.Method == http.MethodGet && strings.HasSuffix(path, "/regionSubscriptions"):
			_, _ = w.Write([]byte(`[{"regionName":"us-phoenix-1","isHomeRegion":true}]`))
		case r.Method == http.MethodPost && path == "/20200107/usage":
			if host != "usageapi.us-phoenix-1.oci.oraclecloud.com" {
				t.Fatalf("expected usage query to hit home region, got %s", host)
			}
			bodyBytes, _ := io.ReadAll(r.Body)
			var payload map[string]interface{}
			_ = json.Unmarshal(bodyBytes, &payload)
			seenQueryTypes = append(seenQueryTypes, stringValue(payload["queryType"]))

			window := stringValue(payload["timeUsageStarted"]) + "->" + stringValue(payload["timeUsageEnded"])
			page := r.URL.Query().Get("page")
			seenPages = append(seenPages, page)

			if strings.HasPrefix(window, "2026-01-01") && page == "" {
				seenUsageWindows = append(seenUsageWindows, window)
				w.Header().Set("opc-next-page", "p2")
				_, _ = w.Write([]byte(`{
					"items": [
						{"timeUsageStarted":"2026-01-02T00:00:00Z","timeUsageEnded":"2026-01-03T00:00:00Z","service":"Compute","skuName":"Compute E4","computedAmount":12.5,"computedQuantity":24,"unit":"OCPU Hours","currency":"USD"}
					]
				}`))
				return
			}
			if strings.HasPrefix(window, "2026-01-01") && page == "p2" {
				_, _ = w.Write([]byte(`{
					"items": [
						{"timeUsageStarted":"2026-01-02T00:00:00Z","timeUsageEnded":"2026-01-03T00:00:00Z","service":"Block Storage","skuName":"Volume","computedAmount":2.5,"computedQuantity":50,"unit":"GB","currency":"USD"}
					]
				}`))
				return
			}
			seenUsageWindows = append(seenUsageWindows, window)
			_, _ = w.Write([]byte(`{
				"items": [
					{"timeUsageStarted":"2026-04-05T00:00:00Z","timeUsageEnded":"2026-04-06T00:00:00Z","service":"Compute","skuName":"Compute E4","computedAmount":5.0,"computedQuantity":10,"unit":"OCPU Hours","currency":"USD"}
				]
			}`))
		default:
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.String())
		}
	})
	defer closeFn()

	// 100-day range triggers 2 DAILY windows (90d + 10d) and pagination on window 1
	res, err := svc.QueryCostAnalysis(OCICostAnalysisRequest{
		StartDate:   "2026-01-01",
		EndDate:     "2026-04-10",
		Granularity: "DAILY",
		QueryType:   "COST",
		GroupBy:     "skuName",
	})
	if err != nil {
		t.Fatalf("QueryCostAnalysis failed: %v", err)
	}
	if res.Status != "ok" {
		t.Fatalf("expected status ok, got %s (%s)", res.Status, res.Message)
	}
	if len(seenUsageWindows) != 2 {
		t.Fatalf("expected 2 90-day chunks, got %v", seenUsageWindows)
	}
	if len(seenPages) != 3 || seenPages[1] != "p2" {
		t.Fatalf("expected paginated opc-next-page sequence, got %v", seenPages)
	}
	if res.TotalAmount != 20.0 {
		t.Fatalf("expected TotalAmount 20.0, got %v", res.TotalAmount)
	}
	if len(res.SeriesDates) != 100 || res.BucketCount != 100 {
		t.Fatalf("expected 100 daily buckets, got %d", res.BucketCount)
	}
	if res.TopGroup == nil || res.TopGroup.Name != "Compute E4" || res.TopGroup.Amount != 17.5 {
		t.Fatalf("unexpected TopGroup: %+v", res.TopGroup)
	}
	if res.PeakBucket == nil || res.PeakBucket.Date != "2026-01-02" || res.PeakBucket.Amount != 15.0 {
		t.Fatalf("unexpected PeakBucket: %+v", res.PeakBucket)
	}
}

func TestQueryCostAnalysis403PolicyGuide(t *testing.T) {
	svc, closeFn := newTestOCIService(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/regionSubscriptions") {
			_, _ = w.Write([]byte(`[{"regionName":"ap-tokyo-1","isHomeRegion":true}]`))
			return
		}
		if r.URL.Path == "/20200107/usage" {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"code":"NotAuthorizedOrNotFound","message":"Authorization failed"}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	})
	defer closeFn()

	res, err := svc.QueryCostAnalysis(OCICostAnalysisRequest{
		StartDate: "2026-11-01",
		EndDate:   "2026-11-30",
	})
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if res.Status != "unauthorized" {
		t.Fatalf("expected unauthorized status, got %s", res.Status)
	}
	if res.PolicyGuide == nil || !strings.Contains(res.PolicyGuide.ConsolePolicyURL, "https://cloud.oracle.com/identity/policies?region=ap-tokyo-1") {
		t.Fatalf("expected OCI Console Policy URL in PolicyGuide, got %+v", res.PolicyGuide)
	}
	if len(res.PolicyGuide.Statements) != 2 || !strings.Contains(res.PolicyGuide.Statements[0], "read usage-reports in tenancy") {
		t.Fatalf("unexpected policy statements: %+v", res.PolicyGuide.Statements)
	}
}

func TestQueryCostAnalysisMonthlyAndServiceFilter(t *testing.T) {
	var seenPayload map[string]interface{}
	svc, closeFn := newTestOCIService(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/regionSubscriptions") {
			_, _ = w.Write([]byte(`[{"regionName":"us-ashburn-1","isHomeRegion":true}]`))
			return
		}
		bodyBytes, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(bodyBytes, &seenPayload)
		_, _ = w.Write([]byte(`{"items":[]}`))
	})
	defer closeFn()

	res, err := svc.QueryCostAnalysis(OCICostAnalysisRequest{
		StartDate:     "2026-09-15",
		EndDate:       "2026-11-20",
		Granularity:   "MONTHLY",
		QueryType:     "ALLCREDIT",
		GroupBy:       "compartmentName",
		ServiceFilter: "Compute",
	})
	if err != nil {
		t.Fatalf("QueryCostAnalysis failed: %v", err)
	}
	if stringValue(seenPayload["timeUsageStarted"]) != "2026-09-01T00:00:00Z" || stringValue(seenPayload["timeUsageEnded"]) != "2026-12-01T00:00:00Z" {
		t.Fatalf("expected month-aligned window, got %v -> %v", seenPayload["timeUsageStarted"], seenPayload["timeUsageEnded"])
	}
	if stringValue(seenPayload["queryType"]) != "ALLCREDIT" {
		t.Fatalf("expected queryType ALLCREDIT, got %v", seenPayload["queryType"])
	}
	if seenPayload["filter"] == nil || float64InterfaceValue(seenPayload["compartmentDepth"]) != 6 {
		t.Fatalf("expected filter and compartmentDepth=6, got %+v", seenPayload)
	}
	if len(res.SeriesDates) != 3 || res.SeriesDates[0] != "2026-09" || res.SeriesDates[2] != "2026-11" {
		t.Fatalf("expected 3 monthly buckets, got %v", res.SeriesDates)
	}
}
