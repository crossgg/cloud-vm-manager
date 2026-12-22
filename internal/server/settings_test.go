package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/crossgg/cloud-vm-manager/internal/auth"
	"github.com/crossgg/cloud-vm-manager/internal/config"
	"github.com/gin-gonic/gin"
	"golang.org/x/crypto/bcrypt"
)

func TestPasswordChangeRotatesSessionSecret(t *testing.T) {
	gin.SetMode(gin.TestMode)
	dir := t.TempDir()
	oldWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(oldWD) })

	oldSecret := strings.Repeat("a", 32)
	oldHash := hashPassword(t, "old-password")
	cfgContent := strings.Join([]string{
		"auth=begin",
		"[main]",
		"enabled=true",
		"username=admin",
		"password_hash=" + oldHash,
		"session_secret=" + oldSecret,
		"session_hours=12",
		"cookie_secure=false",
		"auth=end",
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(dir, "config.conf"), []byte(cfgContent), 0600); err != nil {
		t.Fatal(err)
	}

	cfg, path, err := config.LoadConfigWithPath()
	if err != nil {
		t.Fatal(err)
	}
	authSvc, err := auth.NewAuthService(cfg.Auth)
	if err != nil {
		t.Fatal(err)
	}
	if err := InitRuntime(cfg, path, authSvc); err != nil {
		t.Fatal(err)
	}

	router := gin.New()
	authSvc.Register(router)
	router.Use(authSvc.Middleware())
	router.POST("/api/settings/auth", updateAuthSettings)

	token, err := authSvc.NewSessionToken("admin")
	if err != nil {
		t.Fatal(err)
	}
	body := []byte(`{"enabled":true,"username":"admin","current_password":"old-password","password":"new-password","session_hours":12,"cookie_secure":false}`)
	req := httptest.NewRequest(http.MethodPost, "http://app.example.com/api/settings/auth", bytes.NewReader(body))
	req.Header.Set("Origin", "http://app.example.com")
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: token})
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	updated, err := os.ReadFile(filepath.Join(dir, "config.conf"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(updated), "session_secret="+oldSecret) {
		t.Fatalf("expected password change to rotate session_secret")
	}
}

func hashPassword(t *testing.T, password string) string {
	t.Helper()
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	return string(hash)
}

func TestAuthSettingsRequireCurrentPassword(t *testing.T) {
	gin.SetMode(gin.TestMode)
	dir := t.TempDir()
	oldWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(oldWD) })

	oldHash := hashPassword(t, "old-password")
	cfgContent := strings.Join([]string{
		"auth=begin",
		"[main]",
		"enabled=true",
		"username=admin",
		"password_hash=" + oldHash,
		"session_secret=" + strings.Repeat("a", 32),
		"session_hours=12",
		"cookie_secure=false",
		"auth=end",
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(dir, "config.conf"), []byte(cfgContent), 0600); err != nil {
		t.Fatal(err)
	}

	cfg, path, err := config.LoadConfigWithPath()
	if err != nil {
		t.Fatal(err)
	}
	authSvc, err := auth.NewAuthService(cfg.Auth)
	if err != nil {
		t.Fatal(err)
	}
	if err := InitRuntime(cfg, path, authSvc); err != nil {
		t.Fatal(err)
	}

	router := SetupRouter(authSvc)
	token, err := authSvc.NewSessionToken("admin")
	if err != nil {
		t.Fatal(err)
	}

	// Attempt to disable auth without current_password -> 403
	req := httptest.NewRequest(http.MethodPost, "http://app.example.com/api/settings/auth", bytes.NewBufferString(`{"enabled":false,"username":"admin","session_hours":12}`))
	req.Header.Set("Origin", "http://app.example.com")
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: token})
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when disabling auth without current password, got %d: %s", w.Code, w.Body.String())
	}

	// Attempt to disable auth with correct current_password -> 200
	req2 := httptest.NewRequest(http.MethodPost, "http://app.example.com/api/settings/auth", bytes.NewBufferString(`{"enabled":false,"username":"admin","current_password":"old-password","session_hours":12}`))
	req2.Header.Set("Origin", "http://app.example.com")
	req2.Header.Set("Content-Type", "application/json")
	req2.AddCookie(&http.Cookie{Name: auth.SessionCookieName, Value: token})
	w2 := httptest.NewRecorder()
	router.ServeHTTP(w2, req2)
	if w2.Code != http.StatusOK {
		t.Fatalf("expected 200 when disabling auth with valid current password, got %d: %s", w2.Code, w2.Body.String())
	}
}

func TestAccountDetailMasksSecretAndValidatesKeyPath(t *testing.T) {
	gin.SetMode(gin.TestMode)
	dir := t.TempDir()
	oldWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(oldWD) })

	if err := os.MkdirAll(filepath.Join(dir, "config", "keys"), 0700); err != nil {
		t.Fatal(err)
	}
	cfgContent := strings.Join([]string{
		"auth=begin",
		"[main]",
		"enabled=false",
		"username=admin",
		"password_hash=" + hashPassword(t, "test-pass"),
		"auth=end",
		"",
		"azure=begin",
		"[az1]",
		"subscription_id=sub-1",
		"tenant_id=ten-1",
		"client_id=cid-1",
		"client_secret=super=secret=value",
		"resource_group=rg-1",
		"location=eastasia",
		"azure=end",
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(dir, "config", "config.conf"), []byte(cfgContent), 0600); err != nil {
		t.Fatal(err)
	}

	cfg, path, err := config.LoadConfigWithPath()
	if err != nil {
		t.Fatal(err)
	}
	authSvc, err := auth.NewAuthService(cfg.Auth)
	if err != nil {
		t.Fatal(err)
	}
	if err := InitRuntime(cfg, path, authSvc); err != nil {
		t.Fatal(err)
	}
	router := SetupRouter(authSvc)

	// 1. Verify getAccountDetail masks client_secret
	req := httptest.NewRequest(http.MethodGet, "http://app.example.com/api/accounts/azure/az1", nil)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", w.Code)
	}
	if w.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("missing X-Content-Type-Options: nosniff header")
	}
	var detail struct {
		HasClientSecret bool              `json:"has_client_secret"`
		Fields          map[string]string `json:"fields"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	if !detail.HasClientSecret || detail.Fields["client_secret"] != accountSecretMask {
		t.Fatalf("expected masked client_secret, got %+v", detail)
	}

	// 2. Saving with masked secret preserves existing secret (even with '=')
	saveBody := `{"provider":"azure","account":"az1","originalAccount":"az1","fields":{"subscription_id":"sub-1","tenant_id":"ten-1","client_id":"cid-1","client_secret":"********","resource_group":"rg-2","location":"eastasia"}}`
	reqSave := httptest.NewRequest(http.MethodPost, "http://app.example.com/api/accounts", bytes.NewBufferString(saveBody))
	reqSave.Header.Set("Content-Type", "application/json")
	wSave := httptest.NewRecorder()
	router.ServeHTTP(wSave, reqSave)
	if wSave.Code != http.StatusOK {
		t.Fatalf("expected 200 on saveAccount, got %d: %s", wSave.Code, wSave.Body.String())
	}
	savedConf, _ := os.ReadFile(filepath.Join(dir, "config", "config.conf"))
	if !strings.Contains(string(savedConf), "client_secret=super=secret=value") {
		t.Fatalf("expected original client_secret preserved, got:\n%s", string(savedConf))
	}

	// 3. Reject newline injection in account field
	injBody := `{"provider":"azure","account":"az1","fields":{"location":"eastasia\n[hacked]"}}`
	reqInj := httptest.NewRequest(http.MethodPost, "http://app.example.com/api/accounts", bytes.NewBufferString(injBody))
	reqInj.Header.Set("Content-Type", "application/json")
	wInj := httptest.NewRecorder()
	router.ServeHTTP(wInj, reqInj)
	if wInj.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for newline config injection, got %d", wInj.Code)
	}

	// 4. Reject key_file outside config/keys
	keyOutBody := `{"provider":"gcp","account":"gcp1","fields":{"project_id":"p1","client_email":"a@b.c","key_file":"/etc/passwd"}}`
	reqKeyOut := httptest.NewRequest(http.MethodPost, "http://app.example.com/api/accounts", bytes.NewBufferString(keyOutBody))
	reqKeyOut.Header.Set("Content-Type", "application/json")
	wKeyOut := httptest.NewRecorder()
	router.ServeHTTP(wKeyOut, reqKeyOut)
	if wKeyOut.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for key_file outside config/keys, got %d: %s", wKeyOut.Code, wKeyOut.Body.String())
	}

	// 5. Accept key_file inside config/keys
	keyInBody := `{"provider":"gcp","account":"gcp1","fields":{"project_id":"p1","client_email":"a@b.c","key_file":"config/keys/gcp1.pem"}}`
	reqKeyIn := httptest.NewRequest(http.MethodPost, "http://app.example.com/api/accounts", bytes.NewBufferString(keyInBody))
	reqKeyIn.Header.Set("Content-Type", "application/json")
	wKeyIn := httptest.NewRecorder()
	router.ServeHTTP(wKeyIn, reqKeyIn)
	if wKeyIn.Code != http.StatusOK {
		t.Fatalf("expected 200 for key_file inside config/keys, got %d: %s", wKeyIn.Code, wKeyIn.Body.String())
	}

	// 6. Verify OCI / GCP detail endpoints mask middle of sensitive fields and preserve on edit
	ociBody := `{"provider":"oci","account":"oci1","fields":{"user":"ocid1.user.oc1..aaaa11112222zzzz","fingerprint":"aa:bb:cc:dd:ee:ff:00:11","tenancy":"ocid1.tenancy.oc1..bbbb33334444yyyy","compartment_id":"ocid1.compartment.oc1..cccc5555xxxx","region":"ap-tokyo-1","key_file":"config/keys/oci1.pem"}}`
	reqOci := httptest.NewRequest(http.MethodPost, "http://app.example.com/api/accounts", bytes.NewBufferString(ociBody))
	reqOci.Header.Set("Content-Type", "application/json")
	wOci := httptest.NewRecorder()
	router.ServeHTTP(wOci, reqOci)
	if wOci.Code != http.StatusOK {
		t.Fatalf("expected 200 saving oci1, got %d: %s", wOci.Code, wOci.Body.String())
	}

	reqOciGet := httptest.NewRequest(http.MethodGet, "http://app.example.com/api/accounts/oci/oci1", nil)
	wOciGet := httptest.NewRecorder()
	router.ServeHTTP(wOciGet, reqOciGet)
	if wOciGet.Code != http.StatusOK {
		t.Fatalf("expected 200 getting oci1, got %d", wOciGet.Code)
	}
	var ociDetail struct {
		Fields map[string]string `json:"fields"`
	}
	if err := json.Unmarshal(wOciGet.Body.Bytes(), &ociDetail); err != nil {
		t.Fatal(err)
	}
	if ociDetail.Fields["region"] != "ap-tokyo-1" {
		t.Fatalf("expected plaintext region, got %q", ociDetail.Fields["region"])
	}
	for _, k := range []string{"user", "fingerprint", "tenancy", "compartment_id", "key_file"} {
		if !strings.Contains(ociDetail.Fields[k], "****") {
			t.Fatalf("expected masked field %s, got %q", k, ociDetail.Fields[k])
		}
	}

	// Edit only region while submitting masked values back -> originals must be preserved
	ociEditPayload, _ := json.Marshal(map[string]interface{}{
		"provider":        "oci",
		"account":         "oci1",
		"originalAccount": "oci1",
		"fields": map[string]string{
			"user":           ociDetail.Fields["user"],
			"fingerprint":    ociDetail.Fields["fingerprint"],
			"tenancy":        ociDetail.Fields["tenancy"],
			"compartment_id": ociDetail.Fields["compartment_id"],
			"region":         "ap-osaka-1",
			"key_file":       ociDetail.Fields["key_file"],
		},
	})
	reqOciEdit := httptest.NewRequest(http.MethodPost, "http://app.example.com/api/accounts", bytes.NewReader(ociEditPayload))
	reqOciEdit.Header.Set("Content-Type", "application/json")
	wOciEdit := httptest.NewRecorder()
	router.ServeHTTP(wOciEdit, reqOciEdit)
	if wOciEdit.Code != http.StatusOK {
		t.Fatalf("expected 200 editing oci1 with masked values, got %d: %s", wOciEdit.Code, wOciEdit.Body.String())
	}
	updatedConf, _ := os.ReadFile(filepath.Join(dir, "config", "config.conf"))
	if !strings.Contains(string(updatedConf), "user=ocid1.user.oc1..aaaa11112222zzzz") ||
		!strings.Contains(string(updatedConf), "key_file=config/keys/oci1.pem") ||
		!strings.Contains(string(updatedConf), "region=ap-osaka-1") {
		t.Fatalf("expected original OCI credentials preserved and region updated, got:\n%s", string(updatedConf))
	}

	// 7. Reject backslash traversal on /public/
	reqTrav := httptest.NewRequest(http.MethodGet, `http://app.example.com/public/..\config\config.conf`, nil)
	wTrav := httptest.NewRecorder()
	router.ServeHTTP(wTrav, reqTrav)
	if wTrav.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for backslash traversal, got %d", wTrav.Code)
	}
}

func TestColdStartSetupFlowAndDisableAuth(t *testing.T) {
	gin.SetMode(gin.TestMode)
	dir := t.TempDir()
	oldWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(oldWD) })

	// Placeholder bcrypt hash must be treated as unconfigured.
	placeholder := config.AuthConfig{PasswordHash: "$2a$12$replace-with-bcrypt-password-hash"}
	if placeholder.HasValidPasswordHash() {
		t.Fatalf("expected example placeholder hash not to count as valid password")
	}

	// 1. Cold start with no config file auto-creates config/config.conf and requires setup.
	cfg, path, err := config.LoadConfigWithPath()
	if err != nil {
		t.Fatalf("cold-start LoadConfigWithPath failed: %v", err)
	}
	if path != "config/config.conf" {
		t.Fatalf("expected auto-created config/config.conf, got %q", path)
	}
	if _, statErr := os.Stat(filepath.Join(dir, "config", "config.conf")); statErr != nil {
		t.Fatalf("expected config/config.conf created on disk: %v", statErr)
	}

	authSvc, err := auth.NewAuthService(cfg.Auth)
	if err != nil {
		t.Fatalf("NewAuthService: %v", err)
	}
	if !authSvc.SetupRequired() {
		t.Fatalf("expected SetupRequired()=true on fresh cold-start config")
	}
	if err := InitRuntime(cfg, path, authSvc); err != nil {
		t.Fatalf("InitRuntime: %v", err)
	}
	router := SetupRouter(authSvc)

	// 2. Protected APIs are blocked (401) and /api/auth advertises setup_required=true.
	wAuth := httptest.NewRecorder()
	router.ServeHTTP(wAuth, httptest.NewRequest(http.MethodGet, "http://app.example.com/api/auth", nil))
	if wAuth.Code != http.StatusOK || !strings.Contains(wAuth.Body.String(), `"setup_required":true`) {
		t.Fatalf("unexpected /api/auth response %d: %s", wAuth.Code, wAuth.Body.String())
	}

	wOverview := httptest.NewRecorder()
	router.ServeHTTP(wOverview, httptest.NewRequest(http.MethodGet, "http://app.example.com/api/overview", nil))
	if wOverview.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 before initial setup, got %d: %s", wOverview.Code, wOverview.Body.String())
	}

	// 3. Reject passwords shorter than 4 non-whitespace chars or mismatched confirm_password.
	postSetup := func(payload string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "http://app.example.com/api/setup", bytes.NewBufferString(payload))
		req.Header.Set("Origin", "http://app.example.com")
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		return w
	}

	if w := postSetup(`{"username":"myadmin","password":" a b c ","confirm_password":" a b c "}`); w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for <4 non-whitespace chars, got %d: %s", w.Code, w.Body.String())
	}
	if w := postSetup(`{"username":"myadmin","password":"abcd","confirm_password":"abce"}`); w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for password mismatch, got %d: %s", w.Code, w.Body.String())
	}

	// 4. Valid setup succeeds, enables auth, sets session cookie, and locks out future /api/setup calls.
	wSetup := postSetup(`{"username":"myadmin","password":"pass","confirm_password":"pass"}`)
	if wSetup.Code != http.StatusOK {
		t.Fatalf("expected 200 for valid setup, got %d: %s", wSetup.Code, wSetup.Body.String())
	}
	var sessionCookie *http.Cookie
	for _, ck := range wSetup.Result().Cookies() {
		if ck.Name == auth.SessionCookieName {
			sessionCookie = ck
		}
	}
	if sessionCookie == nil || sessionCookie.Value == "" {
		t.Fatalf("expected session cookie after setup")
	}
	if authSvc.SetupRequired() || !authSvc.Enabled() {
		t.Fatalf("expected SetupRequired=false and Enabled=true after setup")
	}

	// Repeat setup must be rejected with 409.
	if wDup := postSetup(`{"username":"hacker","password":"hacked","confirm_password":"hacked"}`); wDup.Code != http.StatusConflict {
		t.Fatalf("expected 409 on duplicate setup, got %d: %s", wDup.Code, wDup.Body.String())
	}

	// Authenticated request now succeeds.
	reqOv := httptest.NewRequest(http.MethodGet, "http://app.example.com/api/overview", nil)
	reqOv.AddCookie(sessionCookie)
	wOv2 := httptest.NewRecorder()
	router.ServeHTTP(wOv2, reqOv)
	if wOv2.Code != http.StatusOK {
		t.Fatalf("expected 200 for /api/overview after setup, got %d: %s", wOv2.Code, wOv2.Body.String())
	}

	// 5. Disable auth in settings -> persists password_hash so restart does NOT trigger setup again.
	disableReq := httptest.NewRequest(http.MethodPost, "http://app.example.com/api/settings/auth",
		bytes.NewBufferString(`{"enabled":false,"username":"myadmin","current_password":"pass","session_hours":12}`))
	disableReq.Header.Set("Origin", "http://app.example.com")
	disableReq.Header.Set("Content-Type", "application/json")
	disableReq.AddCookie(sessionCookie)
	wDis := httptest.NewRecorder()
	router.ServeHTTP(wDis, disableReq)
	if wDis.Code != http.StatusOK {
		t.Fatalf("expected 200 disabling auth, got %d: %s", wDis.Code, wDis.Body.String())
	}

	// Simulate restart by reloading config from disk.
	reloadedCfg, _, err := config.LoadConfigWithPath()
	if err != nil {
		t.Fatalf("reload config after disable: %v", err)
	}
	restartedAuth, err := auth.NewAuthService(reloadedCfg.Auth)
	if err != nil {
		t.Fatalf("restarted NewAuthService: %v", err)
	}
	if restartedAuth.SetupRequired() {
		t.Fatalf("expected SetupRequired=false after admin intentionally disabled auth")
	}
	if restartedAuth.Enabled() {
		t.Fatalf("expected Enabled=false after admin disabled auth")
	}
	if !reloadedCfg.Auth.HasValidPasswordHash() {
		t.Fatalf("expected valid password_hash preserved so auth can be re-enabled later")
	}
}
