package config

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"golang.org/x/crypto/bcrypt"
	"gopkg.in/yaml.v3"
)

type Config struct {
	Azure         AzureConfig        `yaml:"azure"`
	Default       DefaultConfig      `yaml:"default"`
	SourcePath    string             `yaml:"-"`
	DNSPath       string             `yaml:"-"`
	ProxyPath     string             `yaml:"-"`
	NotifyPath    string             `yaml:"-"`
	AzureAccounts []AzureConfig      `yaml:"-"`
	GCPAccounts   []GCPConfig        `yaml:"-"`
	OCIAccounts   []OCIConfig        `yaml:"-"`
	Cloudflare    []CloudflareConfig `yaml:"-"`
	DNSAccounts   []DNSAccountConfig `yaml:"-"`
	DNSBindings   []DNSBinding       `yaml:"-"`
	Proxies       []ProxyConfig      `yaml:"-"`
	ProxyBindings []ProxyBinding     `yaml:"-"`
	Notify        NotifyConfig       `yaml:"-"`
	Auth          AuthConfig         `yaml:"auth"`
	Update        UpdateConfig       `yaml:"update"`
	SSH           SSHConfig          `yaml:"ssh"`
}

type SSHConfig struct {
	AllowCustomTargets  bool `yaml:"allow_custom_targets" json:"allow_custom_targets"`
	AllowPrivateTargets bool `yaml:"allow_private_targets" json:"allow_private_targets"`
}

type UpdateConfig struct {
	DownloadProxy string `yaml:"download_proxy"`
}

type AzureConfig struct {
	Name          string                   `yaml:"-"`
	Group         string                   `yaml:"-"`
	TenantId      string                   `yaml:"tenant_id"`
	ClientId      string                   `yaml:"client_id"`
	ClientSecret  string                   `yaml:"client_secret"`
	SubId         string                   `yaml:"subscription_id"`
	ResourceGroup string                   `yaml:"resource_group"`
	Location      string                   `yaml:"location"`
	CreditMonitor AzureCreditMonitorConfig `yaml:"credit_monitor"`
}

type AzureCreditMonitorConfig struct {
	Enabled              bool    `json:"enabled" yaml:"enabled"`
	Interval             int     `json:"interval" yaml:"interval"`                         // check interval in seconds, default 3600
	InitialCredit        float64 `json:"initialCredit" yaml:"initial_credit"`             // e.g. 100 (USD); <=0 means unset
	StartDate            string  `json:"startDate" yaml:"start_date"`                     // YYYY-MM-DD (optional)
	ExpireDate           string  `json:"expireDate" yaml:"expire_date"`                   // YYYY-MM-DD (optional)
	MinRemainingCredit   float64 `json:"minRemainingCredit" yaml:"min_remaining_credit"`  // trigger when remaining <= threshold
	DaysBeforeExpire     int     `json:"daysBeforeExpire" yaml:"days_before_expire"`      // trigger when days left <= threshold
	MaxMonthlyCost       float64 `json:"maxMonthlyCost" yaml:"max_monthly_cost"`          // trigger when monthly cost >= threshold
	TriggerAction        string  `json:"triggerAction" yaml:"trigger_action"`             // "alert" | "deallocate" | "cleanup_orphans" | "delete_all"
	ConfirmAutoDeleteAll bool    `json:"confirmAutoDeleteAll" yaml:"confirm_delete_all"`  // explicit safety opt-in for delete_all
}

func (c *AzureCreditMonitorConfig) Normalize() {
	if c.Interval <= 0 {
		c.Interval = 3600
	} else if c.Interval < 300 {
		c.Interval = 300
	}
	c.StartDate = strings.TrimSpace(c.StartDate)
	c.ExpireDate = strings.TrimSpace(c.ExpireDate)
	switch strings.ToLower(strings.TrimSpace(c.TriggerAction)) {
	case "deallocate", "cleanup_orphans", "delete_all":
		c.TriggerAction = strings.ToLower(strings.TrimSpace(c.TriggerAction))
	default:
		c.TriggerAction = "alert"
	}
	if c.TriggerAction != "delete_all" {
		c.ConfirmAutoDeleteAll = false
	}
}

type GCPConfig struct {
	Name        string
	Group       string
	ProjectID   string
	ClientEmail string
	KeyFile     string
}

type OCIConfig struct {
	Name          string
	Group         string
	User          string
	Fingerprint   string
	Tenancy       string
	CompartmentID string
	Region        string
	KeyFile       string
	DTMonitor     DataTransferConfig
}

type DataTransferConfig struct {
	Enabled    bool    `json:"enabled"`
	Interval   int     `json:"interval"`   // detection interval in seconds, default 300
	Threshold  float64 `json:"threshold"`  // threshold in GB, default 9000
	AutoStop   bool    `json:"autoStop"`   // auto-stop instances when threshold exceeded
	StopMethod string  `json:"stopMethod"` // "soft" or "hard"
}

type DefaultConfig struct {
	ResourceGroup string `yaml:"resource_group"`
	Location      string `yaml:"location"`
}

type CloudflareConfig struct {
	Name     string
	Remark   string
	APIToken string
	ZoneID   string
	Domains  []string
}

type DNSAccountConfig struct {
	Name            string
	Provider        string // "cloudflare" | "alidns" | "tencent" | "dnspod"
	Edition         string // "" | "cn" | "intl"
	Remark          string
	Domains         []string
	APIToken        string
	ZoneID          string
	AccessKeyID     string
	AccessKeySecret string
	SecretID        string
	SecretKey       string
	TokenID         string
	Token           string
}

type DNSBinding struct {
	Name       string
	Cloudflare string
	DNSAccount string
	Provider   string
	Account    string
	VM         string
	Domain     string
	Type       string
	TTL        int
	Proxied    bool
}

func (b DNSBinding) TargetAccountName() string {
	return valueOrDefault(strings.TrimSpace(b.DNSAccount), strings.TrimSpace(b.Cloudflare))
}

func (b DNSBinding) Matches(provider, account, vmID string) bool {
	if strings.TrimSpace(b.Provider) == "" || strings.TrimSpace(b.Account) == "" || strings.TrimSpace(b.VM) == "" {
		return false
	}
	return strings.EqualFold(b.Provider, provider) && b.Account == account && b.VM == vmID
}

func SplitDomainList(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	replacer := strings.NewReplacer(";", ",", "\n", ",", "\r", ",", " ", ",")
	parts := strings.Split(replacer.Replace(raw), ",")
	seen := make(map[string]struct{})
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		d := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(p), "."))
		if d == "" {
			continue
		}
		if _, ok := seen[d]; ok {
			continue
		}
		seen[d] = struct{}{}
		out = append(out, d)
	}
	return out
}

type AuthConfig struct {
	Enabled       bool   `yaml:"enabled"`
	Username      string `yaml:"username"`
	PasswordHash  string `yaml:"password_hash"`
	SessionSecret string `yaml:"session_secret"`
	SessionHours  int    `yaml:"session_hours"`
	CookieSecure  bool   `yaml:"cookie_secure"`
}

// HasValidPasswordHash reports whether PasswordHash contains a real bcrypt hash
// (excluding empty values and example placeholders).
func (a AuthConfig) HasValidPasswordHash() bool {
	hash := strings.TrimSpace(a.PasswordHash)
	if len(hash) < 59 {
		return false
	}
	_, err := bcrypt.Cost([]byte(hash))
	return err == nil
}

// configSearchPaths returns the list of paths to search for the main config file.
func ConfigSearchPaths() []string {
	return []string{
		"config/config.conf",
		"config/config.ini",
		"config/config.yaml",
		"config.conf",
		"config.ini",
		"config.yaml",
	}
}

// dnsConfigPath returns the DNS config file path relative to the main config.
func DNSConfigPath(mainPath string) string {
	if strings.HasPrefix(mainPath, "config/") || strings.HasPrefix(mainPath, "config\\") {
		return "config/dns.conf"
	}
	return "dns.conf"
}

func ProxyConfigPath(mainPath string) string {
	if strings.HasPrefix(mainPath, "config/") || strings.HasPrefix(mainPath, "config\\") {
		return "config/proxy.conf"
	}
	return "proxy.conf"
}

func SSHVaultPath(mainPath string) string {
	dir := ""
	if idx := strings.LastIndexAny(mainPath, "/\\"); idx >= 0 {
		dir = mainPath[:idx+1]
	}
	return dir + "ssh_vault.json"
}

func SSHVaultKeyPath(mainPath string) string {
	dir := ""
	if idx := strings.LastIndexAny(mainPath, "/\\"); idx >= 0 {
		dir = mainPath[:idx+1]
	}
	return dir + ".ssh_vault.key"
}

func LoadConfig() (*Config, error) {
	cfg, _, err := LoadConfigWithPath()
	return cfg, err
}

func LoadConfigWithPath() (*Config, string, error) {
	var data []byte
	var err error
	configPath := ""

	for _, path := range ConfigSearchPaths() {
		data, err = os.ReadFile(path)
		if err == nil {
			configPath = path
			break
		}
	}
	if err != nil {
		if !os.IsNotExist(err) {
			return nil, "", fmt.Errorf("read config: %w", err)
		}
		configPath = "config/config.conf"
		if createErr := createInitialConfigFile(configPath); createErr != nil {
			return nil, "", fmt.Errorf("create initial config %s: %w", configPath, createErr)
		}
		data, err = os.ReadFile(configPath)
		if err != nil {
			return nil, "", fmt.Errorf("read config: %w", err)
		}
	}

	var cfg *Config
	if strings.Contains(string(data), "=begin") {
		cfg, err = parseBlockConfig(string(data))
		if err != nil {
			return nil, "", err
		}
		cfg.SourcePath = configPath
	} else {
		var yamlCfg Config
		if err := yaml.Unmarshal(data, &yamlCfg); err != nil {
			return nil, "", err
		}
		yamlCfg.normalize()
		yamlCfg.SourcePath = configPath
		cfg = &yamlCfg
	}

	// Load DNS config from separate file
	dnsPath := DNSConfigPath(configPath)
	cfg.DNSPath = dnsPath
	if dnsData, dnsErr := os.ReadFile(dnsPath); dnsErr == nil {
		if err := mergeDNSConfig(cfg, string(dnsData)); err != nil {
			return nil, "", fmt.Errorf("parse dns config: %w", err)
		}
	}

	proxyPath := ProxyConfigPath(configPath)
	cfg.ProxyPath = proxyPath
	if proxyErr := LoadProxyConfig(proxyPath, cfg); proxyErr != nil {
		return nil, "", fmt.Errorf("parse proxy config: %w", proxyErr)
	}

	notifyPath := NotifyConfigPath(configPath)
	cfg.NotifyPath = notifyPath
	if notifyErr := LoadNotifyConfig(notifyPath, cfg); notifyErr != nil {
		return nil, "", fmt.Errorf("parse notify config: %w", notifyErr)
	}

	return cfg, configPath, nil
}

// mergeDNSConfig parses cloudflare and dns blocks from dns.conf and merges into cfg.
// If the main config already had cloudflare/dns from the old format, dns.conf takes precedence.
func mergeDNSConfig(cfg *Config, content string) error {
	sections := map[string]map[string]map[string]string{
		"cloudflare":   {},
		"dns_accounts": {},
		"dns":          {},
	}

	currentProvider := ""
	currentName := ""

	for lineNo, rawLine := range strings.Split(content, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}

		lower := strings.ToLower(line)
		if strings.HasSuffix(lower, "=begin") {
			provider := strings.TrimSpace(strings.TrimSuffix(lower, "=begin"))
			if provider == "dns_account" {
				provider = "dns_accounts"
			}
			if provider != "cloudflare" && provider != "dns_accounts" && provider != "dns" {
				return fmt.Errorf("dns.conf line %d: unsupported block %q (only cloudflare, dns_accounts and dns allowed)", lineNo+1, provider)
			}
			currentProvider = provider
			currentName = ""
			continue
		}
		if strings.HasSuffix(lower, "=end") {
			endProvider := strings.TrimSpace(strings.TrimSuffix(lower, "=end"))
			if endProvider == "dns_account" {
				endProvider = "dns_accounts"
			}
			if currentProvider != endProvider {
				return fmt.Errorf("dns.conf line %d: mismatched end block %q", lineNo+1, endProvider)
			}
			currentProvider = ""
			currentName = ""
			continue
		}

		if currentProvider == "" {
			continue // skip lines outside blocks
		}

		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			currentName = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(line, "["), "]"))
			if currentName == "" {
				return fmt.Errorf("dns.conf line %d: empty section name", lineNo+1)
			}
			if _, ok := sections[currentProvider][currentName]; !ok {
				sections[currentProvider][currentName] = map[string]string{}
			}
			continue
		}

		if currentName == "" {
			return fmt.Errorf("dns.conf line %d: setting before section", lineNo+1)
		}

		key, value, ok := strings.Cut(line, "=")
		if !ok {
			return fmt.Errorf("dns.conf line %d: invalid setting", lineNo+1)
		}
		sections[currentProvider][currentName][strings.TrimSpace(key)] = strings.Trim(strings.TrimSpace(value), `"`)
	}

	// Replace cloudflare & dns_accounts from dns.conf
	if len(sections["cloudflare"]) > 0 || len(sections["dns_accounts"]) > 0 {
		cfg.Cloudflare = nil
		cfg.DNSAccounts = nil
		seenNames := make(map[string]struct{})

		for _, name := range sortedSectionNames(sections["cloudflare"]) {
			values := sections["cloudflare"][name]
			domains := SplitDomainList(valueOrDefault(values["domains"], values["domain"]))
			cf := CloudflareConfig{
				Name:     name,
				Remark:   values["remark"],
				APIToken: values["api_token"],
				ZoneID:   values["zone_id"],
				Domains:  domains,
			}
			cfg.Cloudflare = append(cfg.Cloudflare, cf)
			cfg.DNSAccounts = append(cfg.DNSAccounts, DNSAccountConfig{
				Name:     name,
				Provider: "cloudflare",
				Remark:   cf.Remark,
				Domains:  domains,
				APIToken: cf.APIToken,
				ZoneID:   cf.ZoneID,
			})
			seenNames[name] = struct{}{}
		}

		for _, name := range sortedSectionNames(sections["dns_accounts"]) {
			values := sections["dns_accounts"][name]
			prov := strings.ToLower(strings.TrimSpace(values["provider"]))
			if prov == "" {
				prov = "alidns"
			}
			domains := SplitDomainList(valueOrDefault(values["domains"], values["domain"]))
			acc := DNSAccountConfig{
				Name:            name,
				Provider:        prov,
				Edition:         strings.ToLower(strings.TrimSpace(values["edition"])),
				Remark:          values["remark"],
				Domains:         domains,
				APIToken:        values["api_token"],
				ZoneID:          values["zone_id"],
				AccessKeyID:     values["access_key_id"],
				AccessKeySecret: values["access_key_secret"],
				SecretID:        values["secret_id"],
				SecretKey:       values["secret_key"],
				TokenID:         values["token_id"],
				Token:           values["token"],
			}
			if _, exists := seenNames[name]; !exists {
				cfg.DNSAccounts = append(cfg.DNSAccounts, acc)
				seenNames[name] = struct{}{}
				if prov == "cloudflare" {
					cfg.Cloudflare = append(cfg.Cloudflare, CloudflareConfig{
						Name:     acc.Name,
						Remark:   acc.Remark,
						APIToken: acc.APIToken,
						ZoneID:   acc.ZoneID,
						Domains:  acc.Domains,
					})
				}
			}
		}
	}

	// Replace dns bindings from dns.conf
	if len(sections["dns"]) > 0 {
		cfg.DNSBindings = nil
		for _, name := range sortedSectionNames(sections["dns"]) {
			values := sections["dns"][name]
			ttl := intValueOrDefault(values["ttl"], 1)
			cfRef := valueOrDefault(values["cloudflare"], values["cf"])
			dnsAccRef := valueOrDefault(values["dns_account"], cfRef)
			cfg.DNSBindings = append(cfg.DNSBindings, DNSBinding{
				Name:       name,
				Cloudflare: cfRef,
				DNSAccount: dnsAccRef,
				Provider:   strings.ToLower(values["provider"]),
				Account:    values["account"],
				VM:         valueOrDefault(values["vm"], valueOrDefault(values["vm_id"], values["instance"])),
				Domain:     values["domain"],
				Type:       valueOrDefault(strings.ToUpper(values["type"]), "A"),
				TTL:        ttl,
				Proxied:    boolValue(values["proxied"]),
			})
		}
	}

	return nil
}

func createInitialConfigFile(path string) error {
	dir := filepath.Dir(path)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return err
		}
	}
	initial := strings.Join([]string{
		"# Auto-generated initial config. Complete administrator password setup in the Web UI.",
		"auth=begin",
		"[main]",
		"enabled=false",
		"username=admin",
		"password_hash=",
		"session_secret=",
		"session_hours=12",
		"cookie_secure=false",
		"auth=end",
		"",
	}, "\n")
	return os.WriteFile(path, []byte(initial), 0600)
}

func (cfg *Config) normalize() {
	if cfg.Azure.ResourceGroup == "" {
		cfg.Azure.ResourceGroup = cfg.Default.ResourceGroup
	}
	if cfg.Azure.Location == "" {
		cfg.Azure.Location = cfg.Default.Location
	}

	if cfg.Azure.SubId != "" || cfg.Azure.ClientId != "" || cfg.Azure.ClientSecret != "" || cfg.Azure.TenantId != "" {
		if cfg.Azure.Name == "" {
			cfg.Azure.Name = "default"
		}
		if cfg.Azure.Group == "" {
			cfg.Azure.Group = "azure"
		}
		cfg.AzureAccounts = append(cfg.AzureAccounts, cfg.Azure)
	}

	if len(cfg.AzureAccounts) > 0 {
		cfg.Azure = cfg.AzureAccounts[0]
	}
}

func parseBlockConfig(content string) (*Config, error) {
	sections := map[string]map[string]map[string]string{
		"azure":      {},
		"gcp":        {},
		"oci":        {},
		"cloudflare": {},
		"dns":        {},
		"auth":       {},
		"update":     {},
		"ssh":        {},
	}

	currentProvider := ""
	currentName := ""

	for lineNo, rawLine := range strings.Split(content, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}

		lower := strings.ToLower(line)
		if strings.HasSuffix(lower, "=begin") {
			currentProvider = strings.TrimSpace(strings.TrimSuffix(lower, "=begin"))
			currentName = ""
			if _, ok := sections[currentProvider]; !ok {
				return nil, fmt.Errorf("line %d: unsupported provider %q", lineNo+1, currentProvider)
			}
			continue
		}
		if strings.HasSuffix(lower, "=end") {
			endProvider := strings.TrimSpace(strings.TrimSuffix(lower, "=end"))
			if currentProvider != endProvider {
				return nil, fmt.Errorf("line %d: mismatched end block %q", lineNo+1, endProvider)
			}
			currentProvider = ""
			currentName = ""
			continue
		}

		if currentProvider == "" {
			return nil, fmt.Errorf("line %d: setting outside provider block", lineNo+1)
		}

		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			currentName = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(line, "["), "]"))
			if currentName == "" {
				return nil, fmt.Errorf("line %d: empty account name", lineNo+1)
			}
			if _, ok := sections[currentProvider][currentName]; !ok {
				sections[currentProvider][currentName] = map[string]string{}
			}
			continue
		}

		if currentName == "" {
			return nil, fmt.Errorf("line %d: setting before account section", lineNo+1)
		}

		key, value, ok := strings.Cut(line, "=")
		if !ok {
			return nil, fmt.Errorf("line %d: invalid setting", lineNo+1)
		}
		sections[currentProvider][currentName][strings.TrimSpace(key)] = strings.Trim(strings.TrimSpace(value), `"`)
	}

	cfg := &Config{}
	for _, name := range sortedSectionNames(sections["azure"]) {
		values := sections["azure"][name]
		creditCfg := AzureCreditMonitorConfig{
			Enabled:              boolValue(values["az_credit_enabled"]),
			Interval:             intValueOrDefault(values["az_credit_interval"], 3600),
			InitialCredit:        floatValueOrDefault(values["az_credit_initial"], 0),
			StartDate:            values["az_credit_start_date"],
			ExpireDate:           values["az_credit_expire_date"],
			MinRemainingCredit:   floatValueOrDefault(values["az_credit_min_remaining"], 0),
			DaysBeforeExpire:     intValueOrDefault(values["az_credit_days_before_expire"], 0),
			MaxMonthlyCost:       floatValueOrDefault(values["az_credit_max_monthly_cost"], 0),
			TriggerAction:        valueOrDefault(values["az_credit_trigger_action"], "alert"),
			ConfirmAutoDeleteAll: boolValue(values["az_credit_confirm_delete_all"]),
		}
		creditCfg.Normalize()
		account := AzureConfig{
			Name:          name,
			Group:         valueOrDefault(values["group"], "azure"),
			SubId:         values["subscription_id"],
			ClientId:      valueOrDefault(values["client_id"], values["appId"]),
			ClientSecret:  valueOrDefault(values["client_secret"], values["password"]),
			TenantId:      valueOrDefault(values["tenant_id"], values["tenant"]),
			ResourceGroup: values["resource_group"],
			Location:      values["location"],
			CreditMonitor: creditCfg,
		}
		cfg.AzureAccounts = append(cfg.AzureAccounts, account)
	}
	for _, name := range sortedSectionNames(sections["gcp"]) {
		values := sections["gcp"][name]
		cfg.GCPAccounts = append(cfg.GCPAccounts, GCPConfig{
			Name:        name,
			Group:       valueOrDefault(values["group"], "gcp"),
			ProjectID:   values["project_id"],
			ClientEmail: values["client_email"],
			KeyFile:     values["key_file"],
		})
	}
	for _, name := range sortedSectionNames(sections["oci"]) {
		values := sections["oci"][name]
		cfg.OCIAccounts = append(cfg.OCIAccounts, OCIConfig{
			Name:          name,
			Group:         valueOrDefault(values["group"], "oci"),
			User:          values["user"],
			Fingerprint:   values["fingerprint"],
			Tenancy:       values["tenancy"],
			CompartmentID: valueOrDefault(values["compartment_id"], values["tenancy"]),
			Region:        values["region"],
			KeyFile:       values["key_file"],
			DTMonitor: DataTransferConfig{
				Enabled:    boolValue(values["dt_monitor_enabled"]),
				Interval:   intValueOrDefault(values["dt_monitor_interval"], 300),
				Threshold:  floatValueOrDefault(values["dt_monitor_threshold"], 9000),
				AutoStop:   boolValue(values["dt_monitor_auto_stop"]),
				StopMethod: valueOrDefault(values["dt_monitor_stop_method"], "soft"),
			},
		})
	}
	for _, name := range sortedSectionNames(sections["cloudflare"]) {
		values := sections["cloudflare"][name]
		domains := SplitDomainList(valueOrDefault(values["domains"], values["domain"]))
		cf := CloudflareConfig{
			Name:     name,
			Remark:   values["remark"],
			APIToken: values["api_token"],
			ZoneID:   values["zone_id"],
			Domains:  domains,
		}
		cfg.Cloudflare = append(cfg.Cloudflare, cf)
		cfg.DNSAccounts = append(cfg.DNSAccounts, DNSAccountConfig{
			Name:     name,
			Provider: "cloudflare",
			Remark:   cf.Remark,
			Domains:  domains,
			APIToken: cf.APIToken,
			ZoneID:   cf.ZoneID,
		})
	}
	for _, name := range sortedSectionNames(sections["dns"]) {
		values := sections["dns"][name]
		ttl := intValueOrDefault(values["ttl"], 1)
		cfRef := valueOrDefault(values["cloudflare"], values["cf"])
		cfg.DNSBindings = append(cfg.DNSBindings, DNSBinding{
			Name:       name,
			Cloudflare: cfRef,
			DNSAccount: valueOrDefault(values["dns_account"], cfRef),
			Provider:   strings.ToLower(values["provider"]),
			Account:    values["account"],
			VM:         valueOrDefault(values["vm"], valueOrDefault(values["vm_id"], values["instance"])),
			Domain:     values["domain"],
			Type:       valueOrDefault(strings.ToUpper(values["type"]), "A"),
			TTL:        ttl,
			Proxied:    boolValue(values["proxied"]),
		})
	}
	if values, ok := sections["auth"]["main"]; ok {
		cfg.Auth = AuthConfig{
			Enabled:       boolValue(values["enabled"]),
			Username:      values["username"],
			PasswordHash:  values["password_hash"],
			SessionSecret: values["session_secret"],
			SessionHours:  intValueOrDefault(values["session_hours"], 12),
			CookieSecure:  boolValue(values["cookie_secure"]),
		}
	}
	if values, ok := sections["update"]["main"]; ok {
		cfg.Update = UpdateConfig{
			DownloadProxy: values["download_proxy"],
		}
	}
	if values, ok := sections["ssh"]["main"]; ok {
		cfg.SSH = SSHConfig{
			AllowCustomTargets:  boolValue(values["allow_custom_targets"]),
			AllowPrivateTargets: boolValue(values["allow_private_targets"]),
		}
		if !cfg.SSH.AllowCustomTargets {
			cfg.SSH.AllowPrivateTargets = false
		}
	}

	cfg.normalize()
	return cfg, nil
}

func intValueOrDefault(value string, fallback int) int {
	if value == "" {
		return fallback
	}
	parsed, err := strconv.Atoi(value)
	if err != nil {
		return fallback
	}
	return parsed
}

func floatValueOrDefault(value string, fallback float64) float64 {
	if value == "" {
		return fallback
	}
	parsed, err := strconv.ParseFloat(value, 64)
	if err != nil {
		return fallback
	}
	return parsed
}

func boolValue(value string) bool {
	parsed, _ := strconv.ParseBool(strings.ToLower(strings.TrimSpace(value)))
	return parsed
}

func valueOrDefault(value, fallback string) string {
	if value != "" {
		return value
	}
	return fallback
}

func sortedSectionNames(section map[string]map[string]string) []string {
	names := make([]string, 0, len(section))
	for name := range section {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func HasUnsafeConfigValue(value string) bool {
	return strings.ContainsAny(value, "\r\n=[]")
}

func hasUnsafeConfigValue(value string) bool {
	return HasUnsafeConfigValue(value)
}

func HasUnsafeConfigLineValue(value string) bool {
	return strings.ContainsAny(value, "\r\n\x00")
}
