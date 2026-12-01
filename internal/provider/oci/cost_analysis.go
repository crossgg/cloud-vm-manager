package oci

import (
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"time"
)

const (
	ociConsolePoliciesURL     = "https://cloud.oracle.com/identity/policies"
	ociConsoleCostAnalysisURL = "https://cloud.oracle.com/usage/cost-analysis"
)

type OCICostPolicyGuide struct {
	ConsolePolicyURL   string   `json:"consolePolicyUrl"`
	ConsoleCostURL     string   `json:"consoleCostUrl"`
	HomeRegion         string   `json:"homeRegion"`
	TenancyID          string   `json:"tenancyId,omitempty"`
	SuggestedGroupHint string   `json:"suggestedGroupHint"`
	Statements         []string `json:"statements"`
	Steps              []string `json:"steps"`
}

type OCICostAnalysisRequest struct {
	StartDate     string `json:"startDate"`
	EndDate       string `json:"endDate"`
	Granularity   string `json:"granularity"`   // "DAILY" | "MONTHLY"
	QueryType     string `json:"queryType"`     // "COST" | "ALLCREDIT" | "CREDIT" | "USAGE"
	GroupBy       string `json:"groupBy"`       // "service" | "skuName" | "region" | "compartmentName" | "resourceId" | "none"
	ServiceFilter string `json:"serviceFilter"` // Optional exact service name filter
}

type OCICostGroupSummary struct {
	Name         string  `json:"name"`
	Amount       float64 `json:"amount"`
	Quantity     float64 `json:"quantity"`
	Unit         string  `json:"unit,omitempty"`
	SharePercent float64 `json:"sharePercent"`
}

type OCICostTimelinePoint struct {
	Date        string             `json:"date"`
	TotalAmount float64            `json:"totalAmount"`
	TotalQty    float64            `json:"totalQuantity,omitempty"`
	ByGroup     map[string]float64 `json:"byGroup"`
}

type OCICostLineItem struct {
	Date            string  `json:"date"`
	TimeStarted     string  `json:"timeStarted"`
	TimeEnded       string  `json:"timeEnded"`
	Group           string  `json:"group"`
	Service         string  `json:"service,omitempty"`
	Region          string  `json:"region,omitempty"`
	CompartmentName string  `json:"compartmentName,omitempty"`
	SkuName         string  `json:"skuName,omitempty"`
	SkuPartNumber   string  `json:"skuPartNumber,omitempty"`
	ResourceID      string  `json:"resourceId,omitempty"`
	Unit            string  `json:"unit,omitempty"`
	Quantity        float64 `json:"quantity"`
	Amount          float64 `json:"amount"`
	Currency        string  `json:"currency"`
}

type OCICostPeakBucket struct {
	Date   string  `json:"date"`
	Amount float64 `json:"amount"`
}

type OCICostAnalysisResult struct {
	Account           string                 `json:"account"`
	Region            string                 `json:"region"`
	HomeRegion        string                 `json:"homeRegion"`
	TenancyID         string                 `json:"tenancyId"`
	Status            string                 `json:"status"` // "ok" | "unauthorized" | "error"
	Message           string                 `json:"message,omitempty"`
	PolicyGuide       *OCICostPolicyGuide    `json:"policyGuide,omitempty"`
	StartDate         string                 `json:"startDate"`
	EndDate           string                 `json:"endDate"`
	Granularity       string                 `json:"granularity"`
	QueryType         string                 `json:"queryType"`
	GroupBy           string                 `json:"groupBy"`
	ServiceFilter     string                 `json:"serviceFilter,omitempty"`
	Currency          string                 `json:"currency"`
	TotalAmount       float64                `json:"totalAmount"`
	TotalQuantity     float64                `json:"totalQuantity"`
	BucketCount       int                    `json:"bucketCount"`
	AveragePerBucket  float64                `json:"averagePerBucket"`
	PeakBucket        *OCICostPeakBucket     `json:"peakBucket,omitempty"`
	TopGroup          *OCICostGroupSummary   `json:"topGroup,omitempty"`
	SeriesDates       []string               `json:"seriesDates"`
	Groups            []OCICostGroupSummary  `json:"groups"`
	Timeline          []OCICostTimelinePoint `json:"timeline"`
	Items             []OCICostLineItem      `json:"items"`
	AvailableServices []string               `json:"availableServices"`
}

func BuildOCIUsagePolicyGuide(homeRegion, tenancyID string) *OCICostPolicyGuide {
	hr := strings.TrimSpace(homeRegion)
	policyURL := ociConsolePoliciesURL
	if hr != "" {
		policyURL += "?region=" + url.QueryEscape(hr)
	}
	costURL := ociConsoleCostAnalysisURL
	if hr != "" {
		costURL += "?region=" + url.QueryEscape(hr)
	}
	return &OCICostPolicyGuide{
		ConsolePolicyURL:   policyURL,
		ConsoleCostURL:     costURL,
		HomeRegion:         hr,
		TenancyID:          strings.TrimSpace(tenancyID),
		SuggestedGroupHint: "将下方 <你的组名> 替换为当前 API Key 所属 IAM 用户组名称（例如 Administrators 或自定义运维组）",
		Statements: []string{
			"allow group <你的组名> to read usage-reports in tenancy",
			"allow group <你的组名> to inspect tenancies in tenancy",
		},
		Steps: []string{
			"1. 点击打开 OCI 控制台「身份与安全 -> 策略 (Policies)」页面（需以管理员账号登录）。",
			"2. 在左侧「区间 (Compartment)」下拉框中，务必选择租户根区间（名称通常带 (root)）。",
			"3. 点击「创建策略 (Create Policy)」或编辑已有租户级策略，切换为「显示手动编辑器 (Show manual editor)」。",
			"4. 粘贴上方两条 Policy 语句（把 <你的组名> 替换为当前 API Key 用户所属用户组名，如 Administrators），保存后等待约 10~30 秒即可重新查询。",
		},
	}
}

func (o *OCIService) QueryCostAnalysis(req OCICostAnalysisRequest) (*OCICostAnalysisResult, error) {
	homeRegion := o.HomeRegion()
	now := time.Now().UTC()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)

	granularity := strings.ToUpper(strings.TrimSpace(req.Granularity))
	if granularity != "MONTHLY" {
		granularity = "DAILY"
	}

	queryType := strings.ToUpper(strings.TrimSpace(req.QueryType))
	switch queryType {
	case "COST", "ALLCREDIT", "CREDIT", "EXPIREDCREDIT", "USAGE":
	default:
		queryType = "COST"
	}

	groupBy := strings.TrimSpace(req.GroupBy)
	switch groupBy {
	case "service", "skuName", "region", "compartmentName", "resourceId", "none":
	default:
		groupBy = "service"
	}

	startTime := time.Date(today.Year(), today.Month(), 1, 0, 0, 0, 0, time.UTC)
	if strings.TrimSpace(req.StartDate) != "" {
		parsed, err := time.Parse("2006-01-02", strings.TrimSpace(req.StartDate))
		if err != nil {
			return nil, fmt.Errorf("开始日期格式无效（需 YYYY-MM-DD）")
		}
		startTime = parsed.UTC()
	}

	endInclusive := today
	if strings.TrimSpace(req.EndDate) != "" {
		parsed, err := time.Parse("2006-01-02", strings.TrimSpace(req.EndDate))
		if err != nil {
			return nil, fmt.Errorf("结束日期格式无效（需 YYYY-MM-DD）")
		}
		endInclusive = parsed.UTC()
	}

	if endInclusive.Before(startTime) {
		return nil, fmt.Errorf("结束日期不能早于开始日期")
	}

	var apiStart, apiEndExclusive time.Time
	var seriesDates []string
	if granularity == "MONTHLY" {
		apiStart = time.Date(startTime.Year(), startTime.Month(), 1, 0, 0, 0, 0, time.UTC)
		endMonthFirst := time.Date(endInclusive.Year(), endInclusive.Month(), 1, 0, 0, 0, 0, time.UTC)
		apiEndExclusive = endMonthFirst.AddDate(0, 1, 0)
		months := (apiEndExclusive.Year()-apiStart.Year())*12 + int(apiEndExclusive.Month()-apiStart.Month())
		if months > 12 {
			return nil, fmt.Errorf("按月 (MONTHLY) 统计单次最多支持 12 个月，请缩短日期范围")
		}
		for cur := apiStart; cur.Before(apiEndExclusive); cur = cur.AddDate(0, 1, 0) {
			seriesDates = append(seriesDates, cur.Format("2006-01"))
		}
	} else {
		apiStart = startTime
		apiEndExclusive = endInclusive.AddDate(0, 0, 1)
		days := int(apiEndExclusive.Sub(apiStart) / (24 * time.Hour))
		if days > 366 {
			return nil, fmt.Errorf("按日 (DAILY) 统计单次最多支持 366 天，更长周期请切换为「按月」统计")
		}
		for cur := apiStart; cur.Before(apiEndExclusive); cur = cur.AddDate(0, 0, 1) {
			seriesDates = append(seriesDates, cur.Format("2006-01-02"))
		}
	}

	result := &OCICostAnalysisResult{
		Account:           o.Account.Name,
		Region:            o.Account.Region,
		HomeRegion:        homeRegion,
		TenancyID:         o.Account.Tenancy,
		StartDate:         startTime.Format("2006-01-02"),
		EndDate:           endInclusive.Format("2006-01-02"),
		Granularity:       granularity,
		QueryType:         queryType,
		GroupBy:           groupBy,
		ServiceFilter:     strings.TrimSpace(req.ServiceFilter),
		Currency:          "USD",
		SeriesDates:       seriesDates,
		BucketCount:       len(seriesDates),
		Groups:            []OCICostGroupSummary{},
		Timeline:          []OCICostTimelinePoint{},
		Items:             []OCICostLineItem{},
		AvailableServices: []string{},
	}

	if strings.TrimSpace(o.Account.Tenancy) == "" {
		result.Status = "error"
		result.Message = "缺少 Tenancy OCID，无法查询成本"
		return result, nil
	}

	rawItems, err := o.fetchUsageItemsChunked(homeRegion, apiStart, apiEndExclusive, granularity, queryType, groupBy, result.ServiceFilter)
	if err != nil {
		msg := err.Error()
		if isOCIUnauthorizedErr(msg) {
			result.Status = "unauthorized"
			result.Message = "当前 API Key 无成本读取权限 (401/403)。请按下方指引在 OCI 根区间配置 IAM Policy。"
			result.PolicyGuide = BuildOCIUsagePolicyGuide(homeRegion, o.Account.Tenancy)
		} else {
			result.Status = "error"
			result.Message = "成本分析查询失败: " + msg
		}
		return result, nil
	}

	result.Status = "ok"

	timelineByDate := make(map[string]*OCICostTimelinePoint, len(seriesDates))
	for _, d := range seriesDates {
		pt := &OCICostTimelinePoint{
			Date:    d,
			ByGroup: make(map[string]float64),
		}
		timelineByDate[d] = pt
	}

	groupTotals := make(map[string]*OCICostGroupSummary)
	svcSet := make(map[string]struct{})
	lineItems := make([]OCICostLineItem, 0, len(rawItems))

	for _, raw := range rawItems {
		amount := float64InterfaceValue(raw["computedAmount"])
		qty := float64InterfaceValue(raw["computedQuantity"])
		if c := strings.TrimSpace(stringValue(raw["currency"])); c != "" {
			result.Currency = c
		}

		tStarted := stringValue(raw["timeUsageStarted"])
		tEnded := stringValue(raw["timeUsageEnded"])
		dateKey := formatUsageDateBucket(tStarted, granularity)
		if dateKey == "" && len(seriesDates) > 0 {
			dateKey = seriesDates[0]
		}

		svcName := strings.TrimSpace(stringValue(raw["service"]))
		if svcName != "" {
			svcSet[svcName] = struct{}{}
		}
		regionName := strings.TrimSpace(stringValue(raw["region"]))
		compName := strings.TrimSpace(stringValue(raw["compartmentName"]))
		skuName := strings.TrimSpace(stringValue(raw["skuName"]))
		skuPart := strings.TrimSpace(stringValue(raw["skuPartNumber"]))
		resID := strings.TrimSpace(stringValue(raw["resourceId"]))
		unit := strings.TrimSpace(stringValue(raw["unit"]))

		groupLabel := extractCostGroupLabel(groupBy, raw)

		pt, ok := timelineByDate[dateKey]
		if !ok {
			pt = &OCICostTimelinePoint{
				Date:    dateKey,
				ByGroup: make(map[string]float64),
			}
			timelineByDate[dateKey] = pt
			seriesDates = append(seriesDates, dateKey)
		}
		pt.TotalAmount += amount
		pt.TotalQty += qty
		pt.ByGroup[groupLabel] += amount

		gs, exists := groupTotals[groupLabel]
		if !exists {
			gs = &OCICostGroupSummary{Name: groupLabel, Unit: unit}
			groupTotals[groupLabel] = gs
		}
		gs.Amount += amount
		gs.Quantity += qty
		if gs.Unit == "" && unit != "" {
			gs.Unit = unit
		}

		result.TotalAmount += amount
		result.TotalQuantity += qty

		lineItems = append(lineItems, OCICostLineItem{
			Date:            dateKey,
			TimeStarted:     tStarted,
			TimeEnded:       tEnded,
			Group:           groupLabel,
			Service:         svcName,
			Region:          regionName,
			CompartmentName: compName,
			SkuName:         skuName,
			SkuPartNumber:   skuPart,
			ResourceID:      resID,
			Unit:            unit,
			Quantity:        qty,
			Amount:          amount,
			Currency:        result.Currency,
		})
	}

	sort.Strings(seriesDates)
	result.SeriesDates = seriesDates
	result.BucketCount = len(seriesDates)
	if result.BucketCount > 0 {
		result.AveragePerBucket = result.TotalAmount / float64(result.BucketCount)
	}

	timeline := make([]OCICostTimelinePoint, 0, len(seriesDates))
	var peak *OCICostPeakBucket
	for _, d := range seriesDates {
		pt := timelineByDate[d]
		timeline = append(timeline, *pt)
		if peak == nil || pt.TotalAmount > peak.Amount {
			peak = &OCICostPeakBucket{Date: pt.Date, Amount: pt.TotalAmount}
		}
	}
	result.Timeline = timeline
	result.PeakBucket = peak

	groups := make([]OCICostGroupSummary, 0, len(groupTotals))
	for _, gs := range groupTotals {
		if result.TotalAmount != 0 {
			gs.SharePercent = (gs.Amount / result.TotalAmount) * 100
		}
		groups = append(groups, *gs)
	}
	sort.Slice(groups, func(i, j int) bool {
		if groups[i].Amount != groups[j].Amount {
			return groups[i].Amount > groups[j].Amount
		}
		return groups[i].Name < groups[j].Name
	})
	result.Groups = groups
	if len(groups) > 0 {
		top := groups[0]
		result.TopGroup = &top
	}

	sort.Slice(lineItems, func(i, j int) bool {
		if lineItems[i].Date != lineItems[j].Date {
			return lineItems[i].Date > lineItems[j].Date
		}
		if lineItems[i].Amount != lineItems[j].Amount {
			return lineItems[i].Amount > lineItems[j].Amount
		}
		return lineItems[i].Group < lineItems[j].Group
	})
	result.Items = lineItems

	svcs := make([]string, 0, len(svcSet))
	for s := range svcSet {
		svcs = append(svcs, s)
	}
	sort.Strings(svcs)
	result.AvailableServices = svcs

	return result, nil
}

func (o *OCIService) fetchUsageItemsChunked(homeRegion string, start, endExclusive time.Time, granularity, queryType, groupBy, serviceFilter string) ([]map[string]interface{}, error) {
	// OCI DAILY supports up to 90 days per call; chunk safely at 90 days.
	var all []map[string]interface{}
	if granularity == "DAILY" {
		cur := start
		for cur.Before(endExclusive) {
			next := cur.AddDate(0, 0, 90)
			if next.After(endExclusive) {
				next = endExclusive
			}
			chunkItems, err := o.fetchUsageWindowPaginated(homeRegion, cur, next, granularity, queryType, groupBy, serviceFilter)
			if err != nil {
				return nil, err
			}
			all = append(all, chunkItems...)
			cur = next
		}
		return all, nil
	}

	return o.fetchUsageWindowPaginated(homeRegion, start, endExclusive, granularity, queryType, groupBy, serviceFilter)
}

func (o *OCIService) fetchUsageWindowPaginated(homeRegion string, start, endExclusive time.Time, granularity, queryType, groupBy, serviceFilter string) ([]map[string]interface{}, error) {
	bodyMap := map[string]interface{}{
		"tenantId":         o.Account.Tenancy,
		"timeUsageStarted": start.Format("2006-01-02T15:04:05Z"),
		"timeUsageEnded":   endExclusive.Format("2006-01-02T15:04:05Z"),
		"granularity":      granularity,
		"queryType":        queryType,
	}

	if groupBy != "" && groupBy != "none" {
		dims := []string{groupBy}
		if groupBy != "service" {
			dims = append(dims, "service")
		}
		bodyMap["groupBy"] = dims
	}
	if groupBy == "compartmentName" {
		bodyMap["compartmentDepth"] = 6
	}
	if strings.TrimSpace(serviceFilter) != "" {
		bodyMap["filter"] = map[string]interface{}{
			"operator": "AND",
			"dimensions": []map[string]string{
				{
					"key":   "service",
					"value": strings.TrimSpace(serviceFilter),
				},
			},
		}
	}

	payload, err := json.Marshal(bodyMap)
	if err != nil {
		return nil, err
	}

	var all []map[string]interface{}
	nextPage := ""
	const maxPages = 20
	for pageIdx := 0; pageIdx < maxPages; pageIdx++ {
		query := url.Values{}
		query.Set("limit", "1000")
		if nextPage != "" {
			query.Set("page", nextPage)
		}
		_, headers, rawBytes, err := o.doRawRequest("POST", o.usageEndpoint(homeRegion, "/usage", query), "application/json", payload, false)
		if err != nil {
			return nil, err
		}
		var pageResp struct {
			Items []map[string]interface{} `json:"items"`
		}
		if len(rawBytes) > 0 {
			if err := json.Unmarshal(rawBytes, &pageResp); err != nil {
				return nil, fmt.Errorf("解析 OCI Usage API 响应失败: %w", err)
			}
			all = append(all, pageResp.Items...)
		}
		nextPage = strings.TrimSpace(headers.Get("opc-next-page"))
		if nextPage == "" {
			break
		}
	}
	return all, nil
}

func formatUsageDateBucket(rawTime, granularity string) string {
	s := strings.TrimSpace(rawTime)
	if s == "" {
		return ""
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04:05Z", "2006-01-02"} {
		if t, err := time.Parse(layout, s); err == nil {
			t = t.UTC()
			if granularity == "MONTHLY" {
				return t.Format("2006-01")
			}
			return t.Format("2006-01-02")
		}
	}
	if len(s) >= 10 {
		if granularity == "MONTHLY" {
			return s[:7]
		}
		return s[:10]
	}
	return s
}

func extractCostGroupLabel(groupBy string, raw map[string]interface{}) string {
	if groupBy == "none" || groupBy == "" {
		return "总计"
	}
	val := strings.TrimSpace(stringValue(raw[groupBy]))
	if val != "" {
		return val
	}
	if groupBy == "skuName" {
		if part := strings.TrimSpace(stringValue(raw["skuPartNumber"])); part != "" {
			return part
		}
	}
	if svc := strings.TrimSpace(stringValue(raw["service"])); svc != "" {
		return svc + " (未细分)"
	}
	return "其他"
}
